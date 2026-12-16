package poller

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/yoav-es/contrail/backend/internal/live"
)

// Poll statuses in poll_runs.
const (
	StatusOK          = "ok"
	StatusRateLimited = "rate_limited"
	StatusError       = "error"
)

// writeResult is what one successful write stored.
type writeResult struct {
	pollRunID        int64
	positions        int64 // rows inserted into positions (= aircraft_count)
	aircraft         int64 // aircraft rows inserted or moved forward
	invalid, noPart  int   // states dropped
	staged           int
	creditsRemaining *int
}

// stagingColumns are the columns of the temporary staging table, in COPY
// order.
var stagingColumns = []string{
	"icao24", "callsign", "origin_country", "observed_at", "lat", "lon",
	"baro_altitude_m", "velocity_ms", "heading_deg", "vertical_rate_ms", "on_ground",
}

// prepare drops what can't be stored and returns COPY rows. covered says
// whether a partition exists for a time.
func prepare(snap live.Snapshot, covered func(time.Time) bool) (rows [][]any, invalid, noPart int) {
	rows = make([][]any, 0, len(snap.States))
	for _, s := range snap.States {
		if !s.Valid() {
			invalid++
			continue
		}
		at := s.ObservedAt
		if at.IsZero() {
			at = snap.ObservedAt
		}
		if !covered(at) {
			noPart++
			continue
		}
		rows = append(rows, []any{
			s.ICAO24, s.Callsign, s.OriginCountry, at.UTC(), s.Lat, s.Lon,
			finite(s.BaroAltitudeM), finite(s.VelocityMS), heading(s.HeadingDeg), finite(s.VerticalRateMS), s.OnGround,
		})
	}
	return rows, invalid, noPart
}

// finite maps nil, NaN and ±Inf to NULL.
func finite(p *float64) any {
	if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) {
		return nil
	}
	return *p
}

// heading normalises to [0, 360) as stored in a real (float32) column:
// 359.99999999 would round up to 360 there and fail the CHECK.
func heading(p *float64) any {
	v, ok := finite(p).(float64)
	if !ok {
		return nil
	}
	v = math.Mod(v, 360)
	if v < 0 {
		v += 360
	}
	if float32(v) >= 360 {
		v = 0
	}
	return v
}

// writeSnapshot stores a successful poll in one transaction (spec §3):
// the poll_runs row, positions, the aircraft upsert and the notification.
// Either all of it is committed or none of it.
func writeSnapshot(ctx context.Context, db DB, source string, started, finished time.Time, snap live.Snapshot) (writeResult, error) {
	res := writeResult{creditsRemaining: snap.CreditsRemaining}
	tx, err := db.Begin(ctx)
	if err != nil {
		return res, fmt.Errorf("begin: %w", err)
	}
	// Rollback after a successful Commit is a no-op, so deferring it covers
	// every early return. WithoutCancel: if ctx was cancelled (shutdown),
	// the rollback itself must still be sent.
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	// Which days have a partition? States for other days are dropped
	// here: an INSERT into positions with no partition for a row would
	// fail the whole transaction. Retention only drops old days, never
	// today's, so the check can't go stale before the INSERT in practice.
	names, err := listPartitions(ctx, tx)
	if err != nil {
		return res, err
	}
	days := map[time.Time]bool{}
	for _, n := range names {
		if d, ok := partitionDay(n); ok {
			days[d] = true
		}
	}
	rows, invalid, noPart := prepare(snap, func(t time.Time) bool { return days[dayOf(t)] })
	res.invalid, res.noPart, res.staged = invalid, noPart, len(rows)

	if err := tx.QueryRow(ctx, `
		INSERT INTO poll_runs (source, started_at, finished_at, status, aircraft_count, credits_remaining)
		VALUES ($1, $2, $3, 'ok', 0, $4)
		RETURNING id`, source, started, finished, snap.CreditsRemaining).Scan(&res.pollRunID); err != nil {
		return res, fmt.Errorf("insert poll run: %w", err)
	}

	// COPY is PostgreSQL's bulk-load protocol: rows stream in one round
	// trip, far faster than thousands of INSERTs. It can't skip
	// duplicates, so it fills a temporary staging table first, and a
	// plain INSERT ... SELECT moves the rows on with ON CONFLICT DO
	// NOTHING. ON COMMIT DROP removes the table with the transaction.
	if _, err := tx.Exec(ctx, `
		CREATE TEMP TABLE positions_staging (
			icao24 text, callsign text, origin_country text, observed_at timestamptz,
			lat float8, lon float8, baro_altitude_m float8, velocity_ms float8,
			heading_deg float8, vertical_rate_ms float8, on_ground bool
		) ON COMMIT DROP`); err != nil {
		return res, fmt.Errorf("create staging table: %w", err)
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"positions_staging"}, stagingColumns, pgx.CopyFromRows(rows)); err != nil {
		return res, fmt.Errorf("copy states: %w", err)
	}

	tag, err := tx.Exec(ctx, `
		INSERT INTO positions (source, icao24, observed_at, poll_run_id, location,
		                       baro_altitude_m, velocity_ms, heading_deg, vertical_rate_ms, on_ground, callsign)
		SELECT $1, icao24, observed_at, $2, ST_SetSRID(ST_MakePoint(lon, lat), 4326)::geography,
		       baro_altitude_m, velocity_ms, heading_deg, vertical_rate_ms, on_ground, nullif(callsign, '')
		FROM positions_staging
		ON CONFLICT DO NOTHING`, source, res.pollRunID)
	if err != nil {
		return res, fmt.Errorf("insert positions: %w", err)
	}
	res.positions = tag.RowsAffected()

	// One row per aircraft: DISTINCT ON keeps its newest state (ON
	// CONFLICT DO UPDATE may not touch the same row twice in one
	// statement). The WHERE makes the update one-way in time: an older
	// report never overwrites a newer one. first_seen is never updated.
	tag, err = tx.Exec(ctx, `
		INSERT INTO aircraft (source, icao24, callsign, origin_country, first_seen, last_seen, location,
		                      baro_altitude_m, velocity_ms, heading_deg, vertical_rate_ms, on_ground)
		SELECT DISTINCT ON (icao24)
		       $1, icao24, nullif(callsign, ''), nullif(origin_country, ''), observed_at, observed_at,
		       ST_SetSRID(ST_MakePoint(lon, lat), 4326)::geography,
		       baro_altitude_m, velocity_ms, heading_deg, vertical_rate_ms, on_ground
		FROM positions_staging
		ORDER BY icao24, observed_at DESC
		ON CONFLICT (source, icao24) DO UPDATE SET
		       callsign = EXCLUDED.callsign, origin_country = EXCLUDED.origin_country,
		       last_seen = EXCLUDED.last_seen, location = EXCLUDED.location,
		       baro_altitude_m = EXCLUDED.baro_altitude_m, velocity_ms = EXCLUDED.velocity_ms,
		       heading_deg = EXCLUDED.heading_deg, vertical_rate_ms = EXCLUDED.vertical_rate_ms,
		       on_ground = EXCLUDED.on_ground
		WHERE aircraft.last_seen < EXCLUDED.last_seen`, source)
	if err != nil {
		return res, fmt.Errorf("upsert aircraft: %w", err)
	}
	res.aircraft = tag.RowsAffected()

	// aircraft_count is what this run actually stored in positions.
	if _, err := tx.Exec(ctx, "UPDATE poll_runs SET aircraft_count = $1 WHERE id = $2", res.positions, res.pollRunID); err != nil {
		return res, fmt.Errorf("update poll run: %w", err)
	}
	// NOTIFY is transactional: listeners (M7's SSE stream) hear it only
	// when, and if, the transaction commits.
	if _, err := tx.Exec(ctx, "SELECT pg_notify('positions', $1)", strconv.FormatInt(res.pollRunID, 10)); err != nil {
		return res, fmt.Errorf("notify: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return res, fmt.Errorf("commit: %w", err)
	}
	return res, nil
}

// maxErrorLen bounds poll_runs.error: a short message, not a dump.
const maxErrorLen = 300

// writeFailure records a failed poll. Nothing else is written.
func writeFailure(ctx context.Context, db DB, source, status string, started, finished time.Time, cause error) error {
	msg := cause.Error()
	if len(msg) > maxErrorLen {
		msg = strings.ToValidUTF8(msg[:maxErrorLen], "") // don't cut a character in half
	}
	_, err := db.Exec(ctx, `
		INSERT INTO poll_runs (source, started_at, finished_at, status, aircraft_count, error)
		VALUES ($1, $2, $3, $4, 0, $5)`, source, started, finished, status, msg)
	if err != nil {
		return fmt.Errorf("insert failed poll run: %w", err)
	}
	return nil
}
