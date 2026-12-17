package live

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/yoav-es/contrail/backend/internal/clock"
	"github.com/yoav-es/contrail/backend/internal/model"
	"github.com/yoav-es/contrail/backend/internal/store"
)

// Status thresholds (spec §7), in seconds since the last success.
const (
	LiveMaxStaleness    = 180
	DelayedMaxStaleness = 900
)

// Store is the subset of *store.Queries the service uses.
type Store interface {
	GetLatestPollRun(ctx context.Context) (store.GetLatestPollRunRow, error)
	GetLatestSuccessfulPollRun(ctx context.Context) (store.GetLatestSuccessfulPollRunRow, error)
	CountPollRunsSince(ctx context.Context, since pgtype.Timestamptz) (store.CountPollRunsSinceRow, error)
	ListLiveAircraftInBox(ctx context.Context, arg store.ListLiveAircraftInBoxParams) ([]store.ListLiveAircraftInBoxRow, error)
	ListLiveAircraftExact(ctx context.Context, arg store.ListLiveAircraftExactParams) ([]store.ListLiveAircraftExactRow, error)

	// M7: the stream hub's picture, tracks and the poll history (track.go).
	GetLatestOkPoll(ctx context.Context) (store.GetLatestOkPollRow, error)
	ListRecentAircraft(ctx context.Context, arg store.ListRecentAircraftParams) ([]store.ListRecentAircraftRow, error)
	GetLatestAircraftRow(ctx context.Context, icao24 string) (store.GetLatestAircraftRowRow, error)
	GetLatestPositionSource(ctx context.Context, arg store.GetLatestPositionSourceParams) (string, error)
	ListTrackPoints(ctx context.Context, arg store.ListTrackPointsParams) ([]store.ListTrackPointsRow, error)
	ListPollHistory(ctx context.Context, arg store.ListPollHistoryParams) ([]store.ListPollHistoryRow, error)
}

// Service answers /live/status, /live/aircraft, the track and the history,
// and reads the stream hub's picture. Nothing is cached here: the data
// changes with every poll (the hub in live/stream keeps the one copy).
type Service struct {
	db    Store
	clock clock.Clock
}

// NewService returns a Service; clk nil means the real clock.
func NewService(db Store, clk clock.Clock) *Service {
	if clk == nil {
		clk = clock.Real{}
	}
	return &Service{db: db, clock: clk}
}

// Status summarises poll_runs (spec §7).
func (s *Service) Status(ctx context.Context) (model.LiveStatus, error) {
	now := s.clock.Now()
	out := model.LiveStatus{State: "no_data"}

	latest, err := s.db.GetLatestPollRun(ctx)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return out, nil // no poll yet: nulls and zeros
	case err != nil:
		return out, fmt.Errorf("latest poll: %w", err)
	}
	out.Source = &latest.Source
	out.Simulated = Simulated(latest.Source)
	out.LastPollAt = utc(latest.FinishedAt)

	out.State = "down" // until a success says otherwise
	ok, err := s.db.GetLatestSuccessfulPollRun(ctx)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return out, fmt.Errorf("latest success: %w", err)
	default:
		out.LastSuccessAt = utc(ok.FinishedAt)
		out.Aircraft = int64(ok.AircraftCount)
		st := max(0, int64(math.Floor(now.Sub(ok.FinishedAt.Time).Seconds())))
		out.StalenessS = &st
		switch {
		case st <= LiveMaxStaleness:
			out.State = "live"
		case st <= DelayedMaxStaleness:
			out.State = "delayed"
		}
	}

	counts, err := s.db.CountPollRunsSince(ctx, pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true})
	if err != nil {
		return out, fmt.Errorf("count polls: %w", err)
	}
	out.PollsLastHour, out.FailuresLastHour = counts.Polls, counts.Failures
	return out, nil
}

func utc(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	u := t.Time.UTC()
	return &u
}

// AircraftParams are the validated /live/aircraft parameters.
type AircraftParams struct {
	BBox   BBox // World when absent
	MaxAge time.Duration
	Limit  int
}

// indexMargin widens the index box beyond the requested one, in degrees,
// so great-circle edges can never cut off a point inside it.
const indexMargin = 0.05

// useIndex reports whether a geography box can stand in for b: at most a
// hemisphere wide and clear of the poles, where great-circle edges and
// lines of latitude part ways.
func useIndex(b BBox) bool {
	return b.MaxLon-b.MinLon <= 180 && b.MinLat >= -85 && b.MaxLat <= 85
}

// Aircraft lists the current state of aircraft in a box (spec §8).
func (s *Service) Aircraft(ctx context.Context, p AircraftParams) (model.LiveAircraftList, error) {
	now := s.clock.Now()
	since := pgtype.Timestamptz{Time: now.Add(-p.MaxAge), Valid: true}
	b := p.BBox
	rowLimit := int32(p.Limit + 1) // one extra row tells us about truncation

	var rows []store.ListLiveAircraftExactRow
	var err error
	if useIndex(b) {
		var in []store.ListLiveAircraftInBoxRow
		in, err = s.db.ListLiveAircraftInBox(ctx, store.ListLiveAircraftInBoxParams{
			Since:     since,
			IdxMinLon: math.Max(-180, b.MinLon-indexMargin),
			IdxMinLat: math.Max(-90, b.MinLat-indexMargin),
			IdxMaxLon: math.Min(180, b.MaxLon+indexMargin),
			IdxMaxLat: math.Min(90, b.MaxLat+indexMargin),
			MinLon:    b.MinLon, MaxLon: b.MaxLon, MinLat: b.MinLat, MaxLat: b.MaxLat,
			RowLimit: rowLimit,
		})
		rows = make([]store.ListLiveAircraftExactRow, len(in))
		for i, r := range in {
			// Struct types with identical fields convert directly.
			rows[i] = store.ListLiveAircraftExactRow(r)
		}
	} else {
		rows, err = s.db.ListLiveAircraftExact(ctx, store.ListLiveAircraftExactParams{
			Since:  since,
			MinLon: b.MinLon, MaxLon: b.MaxLon, MinLat: b.MinLat, MaxLat: b.MaxLat,
			RowLimit: rowLimit,
		})
	}
	if err != nil {
		return model.LiveAircraftList{}, fmt.Errorf("live aircraft: %w", err)
	}

	out := model.LiveAircraftList{AsOf: now.UTC(), Items: make([]model.LiveAircraft, 0, min(len(rows), p.Limit))}
	if len(rows) > p.Limit {
		out.Truncated = true
		rows = rows[:p.Limit]
	}
	for _, r := range rows {
		out.Items = append(out.Items, toLiveAircraft(r, now))
	}
	return out, nil
}

// toLiveAircraft converts a current-state row; age_s is relative to now.
func toLiveAircraft(r store.ListLiveAircraftExactRow, now time.Time) model.LiveAircraft {
	return model.LiveAircraft{
		ICAO24:         r.Icao24,
		Source:         r.Source,
		Callsign:       nonEmpty(r.Callsign),
		OriginCountry:  nonEmpty(r.OriginCountry),
		Location:       model.Location{Lat: model.Coord(r.Lat), Lon: model.Coord(r.Lon)},
		AltitudeM:      round1(r.BaroAltitudeM),
		VelocityMS:     round1(r.VelocityMs),
		HeadingDeg:     heading1(r.HeadingDeg),
		VerticalRateMS: round1(r.VerticalRateMs),
		OnGround:       r.OnGround,
		LastSeen:       r.LastSeen.Time.UTC(),
		AgeS:           wholeSeconds(now.Sub(r.LastSeen.Time)),
	}
}

// wholeSeconds floors d to seconds, never below 0.
func wholeSeconds(d time.Duration) int64 { return max(0, int64(math.Floor(d.Seconds()))) }

// heading1 is round1 for a heading: 359.96 rounds to 360.0, which is 0.
func heading1(f pgtype.Float4) *float64 {
	h := round1(f)
	if h != nil && *h >= 360 {
		*h = 0
	}
	return h
}

// nonEmpty maps NULL and "" to a JSON null.
func nonEmpty(t pgtype.Text) *string {
	if !t.Valid || t.String == "" {
		return nil
	}
	return &t.String
}

// round1 rounds a nullable real to 1 decimal. Rounding also hides the
// float32 noise of a real column (float64(float32(0.1)) is 0.10000000149).
func round1(f pgtype.Float4) *float64 {
	if !f.Valid {
		return nil
	}
	v := math.Round(float64(f.Float32)*10) / 10
	return &v
}
