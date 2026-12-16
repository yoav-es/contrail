package importer

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// dataset is everything parsed and cleaned, ready to load.
type dataset struct {
	countries []country
	airports  []airport
	planes    []aircraftType
	airlines  []airline
	routes    []route
}

// load replaces all static data in one transaction.
//
// The transaction also writes the issues and flips this attempt's
// import_runs rows to 'succeeded'. Data, issues and status therefore commit
// together or not at all; after a rollback the caller marks the runs
// 'failed' outside the transaction.
func load(ctx context.Context, pool *pgxpool.Pool, ds *dataset, c *collector, runIDs map[string]int64,
	beforeCommit func(context.Context, pgx.Tx) error) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	// Runs on every return path. After a successful Commit it's a no-op
	// (it returns pgx.ErrTxClosed, which we ignore), so one defer covers
	// every early `return err` below.
	defer func() { _ = tx.Rollback(ctx) }()

	steps := []struct {
		name string
		fn   func(context.Context, pgx.Tx) error
	}{
		{"delete old data", deleteAll},
		{"load countries", ds.loadCountries},
		{"load airports", ds.loadAirports},
		{"load aircraft types", ds.loadPlanes},
		{"load airlines", ds.loadAirlines},
		{"load routes", ds.loadRoutes},
		{"write issues", func(ctx context.Context, tx pgx.Tx) error { return writeIssues(ctx, tx, c, runIDs) }},
		{"finish runs", func(ctx context.Context, tx pgx.Tx) error { return finishRuns(ctx, tx, c, runIDs) }},
	}
	for _, s := range steps {
		if err := s.fn(ctx, tx); err != nil {
			return fmt.Errorf("%s: %w", s.name, err)
		}
	}
	if beforeCommit != nil {
		if err := beforeCommit(ctx, tx); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// deleteAll empties the static tables, children first (foreign keys).
// DELETE, not TRUNCATE: TRUNCATE takes an exclusive lock that would block
// API readers; with DELETE they keep reading the old rows (MVCC) until we
// commit.
func deleteAll(ctx context.Context, tx pgx.Tx) error {
	for _, t := range []string{"routes", "aircraft_types", "airlines", "airports", "countries"} {
		if _, err := tx.Exec(ctx, "DELETE FROM "+t); err != nil {
			return fmt.Errorf("%s: %w", t, err)
		}
	}
	return nil
}

// copyRows streams n rows into table with the COPY protocol, the fastest
// way to bulk-load PostgreSQL. row(i) returns the values of row i.
func copyRows(ctx context.Context, tx pgx.Tx, table string, cols []string, n int, row func(i int) []any) error {
	got, err := tx.CopyFrom(ctx, pgx.Identifier{table}, cols,
		pgx.CopyFromSlice(n, func(i int) ([]any, error) { return row(i), nil }))
	if err != nil {
		return err
	}
	if got != int64(n) {
		return fmt.Errorf("%s: copied %d rows, want %d", table, got, n)
	}
	return nil
}

// execCount runs sql and checks that it affected exactly want rows.
func execCount(ctx context.Context, tx pgx.Tx, want int, sql string) error {
	tag, err := tx.Exec(ctx, sql)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != int64(want) {
		return fmt.Errorf("inserted %d rows, want %d", tag.RowsAffected(), want)
	}
	return nil
}

func (ds *dataset) loadCountries(ctx context.Context, tx pgx.Tx) error {
	return copyRows(ctx, tx, "countries", []string{"code", "name", "continent"}, len(ds.countries),
		func(i int) []any { c := ds.countries[i]; return []any{c.Code, c.Name, c.Continent} })
}

// loadAirports copies into a TEMP staging table with plain lat/lon columns,
// then builds the geography point in SQL. ON COMMIT DROP removes the
// staging table when the transaction ends.
func (ds *dataset) loadAirports(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE stage_airports (
		id bigint, ident text, iata text, icao text, name text, type text,
		municipality text, country_code text, region_code text,
		elevation_ft integer, scheduled_service boolean,
		lat double precision, lon double precision
	) ON COMMIT DROP`); err != nil {
		return err
	}
	cols := []string{"id", "ident", "iata", "icao", "name", "type", "municipality", "country_code",
		"region_code", "elevation_ft", "scheduled_service", "lat", "lon"}
	err := copyRows(ctx, tx, "stage_airports", cols, len(ds.airports), func(i int) []any {
		a := ds.airports[i]
		return []any{a.ID, a.Ident, a.IATA, a.ICAO, a.Name, a.Type, a.Municipality, a.CountryCode,
			a.RegionCode, a.ElevationFt, a.ScheduledService, a.Lat, a.Lon}
	})
	if err != nil {
		return err
	}
	return execCount(ctx, tx, len(ds.airports), `
		INSERT INTO airports (id, ident, iata, icao, name, type, municipality, country_code,
		                      region_code, elevation_ft, scheduled_service, location)
		SELECT id, ident, iata, icao, name, type, municipality, country_code,
		       region_code, elevation_ft, scheduled_service,
		       ST_SetSRID(ST_MakePoint(lon, lat), 4326)::geography   -- lon first
		FROM stage_airports`)
}

func (ds *dataset) loadPlanes(ctx context.Context, tx pgx.Tx) error {
	return copyRows(ctx, tx, "aircraft_types", []string{"name", "iata", "icao"}, len(ds.planes),
		func(i int) []any { p := ds.planes[i]; return []any{p.Name, p.IATA, p.ICAO} })
}

func (ds *dataset) loadAirlines(ctx context.Context, tx pgx.Tx) error {
	cols := []string{"id", "name", "alias", "iata", "icao", "callsign", "country_code", "active"}
	return copyRows(ctx, tx, "airlines", cols, len(ds.airlines), func(i int) []any {
		a := ds.airlines[i]
		return []any{a.ID, a.Name, a.Alias, a.IATA, a.ICAO, a.Callsign, a.CountryCode, a.Active}
	})
}

// loadRoutes stages the matched routes, then inserts them with distance_km
// computed by PostGIS. seq keeps file order, so route ids follow the file.
func (ds *dataset) loadRoutes(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE stage_routes (
		seq integer, airline_id bigint, src_airport_id bigint, dst_airport_id bigint,
		codeshare boolean, stops smallint, equipment text[]
	) ON COMMIT DROP`); err != nil {
		return err
	}
	cols := []string{"seq", "airline_id", "src_airport_id", "dst_airport_id", "codeshare", "stops", "equipment"}
	err := copyRows(ctx, tx, "stage_routes", cols, len(ds.routes), func(i int) []any {
		r := ds.routes[i]
		return []any{int32(i), r.AirlineID, r.SrcID, r.DstID, r.Codeshare, r.Stops, r.Equipment}
	})
	if err != nil {
		return err
	}
	return execCount(ctx, tx, len(ds.routes), `
		INSERT INTO routes (airline_id, src_airport_id, dst_airport_id, codeshare, stops, equipment, distance_km)
		SELECT r.airline_id, r.src_airport_id, r.dst_airport_id, r.codeshare, r.stops, r.equipment,
		       ST_Distance(s.location, d.location) / 1000.0
		FROM stage_routes r
		JOIN airports s ON s.id = r.src_airport_id
		JOIN airports d ON d.id = r.dst_airport_id
		ORDER BY r.seq`)
}

func writeIssues(ctx context.Context, tx pgx.Tx, c *collector, runIDs map[string]int64) error {
	return copyRows(ctx, tx, "import_issues", []string{"run_id", "kind", "detail", "raw_row"}, len(c.issues),
		func(i int) []any {
			is := c.issues[i]
			var raw *string
			if is.Raw != "" {
				raw = &is.Raw
			}
			return []any{runIDs[is.Source], is.Kind, is.Detail, raw}
		})
}

func finishRuns(ctx context.Context, tx pgx.Tx, c *collector, runIDs map[string]int64) error {
	for source, id := range runIDs {
		_, err := tx.Exec(ctx, `UPDATE import_runs
			SET status = 'succeeded', finished_at = now(), rows_loaded = $2, rows_rejected = $3
			WHERE id = $1`, id, c.loaded[source], c.rejected[source])
		if err != nil {
			return err
		}
	}
	return nil
}

// ---- import_runs bookkeeping (outside the data transaction) --------------

// lastSucceeded returns, per source, the checksum of its latest succeeded run.
func lastSucceeded(ctx context.Context, pool *pgxpool.Pool) (map[string]string, error) {
	rows, err := pool.Query(ctx, `
		SELECT DISTINCT ON (source) source, checksum
		FROM import_runs
		WHERE status = 'succeeded'
		ORDER BY source, started_at DESC, id DESC`)
	if err != nil {
		return nil, fmt.Errorf("read previous runs: %w", err)
	}
	out := map[string]string{}
	var source, sum string
	_, err = pgx.ForEachRow(rows, []any{&source, &sum}, func() error {
		out[source] = sum
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read previous runs: %w", err)
	}
	return out, nil
}

// insertRuns writes one import_runs row per source with the given status
// and returns their ids. 'skipped' rows are finished immediately.
func insertRuns(ctx context.Context, pool *pgxpool.Pool, sources []Source, sums map[string]string, status string) (map[string]int64, error) {
	paths := make([]string, len(sources))
	values := make([]string, len(sources))
	for i, s := range sources {
		paths[i], values[i] = s.Path, sums[s.Path]
	}
	rows, err := pool.Query(ctx, `
		INSERT INTO import_runs (source, checksum, status, finished_at)
		SELECT t.source, t.checksum, $3::text, CASE WHEN $3::text = 'skipped' THEN now() END
		FROM unnest($1::text[], $2::text[]) WITH ORDINALITY AS t(source, checksum, n)
		ORDER BY t.n
		RETURNING id, source`, paths, values, status)
	if err != nil {
		return nil, fmt.Errorf("insert import_runs: %w", err)
	}
	ids := map[string]int64{}
	var id int64
	var source string
	_, err = pgx.ForEachRow(rows, []any{&id, &source}, func() error {
		ids[source] = id
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("insert import_runs: %w", err)
	}
	return ids, nil
}

// markFailed ends this attempt's runs as 'failed'.
func markFailed(ctx context.Context, pool *pgxpool.Pool, runIDs map[string]int64) error {
	ids := make([]int64, 0, len(runIDs))
	for _, id := range runIDs {
		ids = append(ids, id)
	}
	_, err := pool.Exec(ctx, `UPDATE import_runs SET status = 'failed', finished_at = now()
		WHERE id = ANY($1) AND status = 'running'`, ids)
	return err
}
