package importer

import (
	"context"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// Integration tests: a real migrated PostGIS (testdb.Start) and the small
// hand-written files in testdata/base.

const baseDir = "testdata/base"

// wantBase is what testdata/base must produce, per source.
var wantBase = map[string][2]int{ // loaded, rejected
	PathCountries:  {4, 1},
	PathAirports:   {6, 4},
	PathCountryMap: {6, 0},
	PathPlanes:     {4, 1},
	PathAirlines:   {6, 1},
	PathRoutes:     {5, 7},
}

var wantBaseIssues = map[string]int{
	KindInvalidRow:            6, // countries, airports, planes, airlines, routes x2
	KindUnknownCountry:        1,
	KindInvalidLocation:       2,
	KindDuplicateIATA:         1,
	KindDuplicateAircraftIATA: 1,
	KindUnmappedCountry:       1,
	KindUnmatchedAirline:      2,
	KindUnmatchedAirport:      1,
	KindSameAirport:           1,
	KindDuplicateRoute:        1,
}

func runImport(t *testing.T, pool *pgxpool.Pool, dir string) (Report, error) {
	t.Helper()
	return Run(context.Background(), pool, Options{DataDir: dir, Offline: true})
}

func queryInt(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

// runStatuses returns the status of every import_runs row, oldest first.
func runStatuses(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT status FROM import_runs ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func repeat(s string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = s
	}
	return out
}

func TestImportBase(t *testing.T) {
	t.Parallel()
	pool := testdb.Start(t)
	ctx := context.Background()

	rep, err := runImport(t, pool, baseDir)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if rep.Skipped {
		t.Fatal("first run must not be skipped")
	}

	t.Run("report and import_runs counts", func(t *testing.T) {
		for _, s := range rep.Sources {
			if got := [2]int{s.Loaded, s.Rejected}; got != wantBase[s.Source] {
				t.Errorf("report %s: %v, want %v", s.Source, got, wantBase[s.Source])
			}
			var loaded, rejected int
			var status string
			err := pool.QueryRow(ctx, `SELECT rows_loaded, rows_rejected, status FROM import_runs
				WHERE source = $1 AND finished_at IS NOT NULL`, s.Source).Scan(&loaded, &rejected, &status)
			if err != nil {
				t.Fatalf("%s: %v", s.Source, err)
			}
			if [2]int{loaded, rejected} != wantBase[s.Source] || status != "succeeded" {
				t.Errorf("import_runs %s: %d/%d %s", s.Source, loaded, rejected, status)
			}
		}
	})

	t.Run("table row counts", func(t *testing.T) {
		for table, want := range map[string]int{
			"countries": 4, "airports": 6, "aircraft_types": 4, "airlines": 6, "routes": 5,
		} {
			if got := queryInt(t, pool, "SELECT count(*) FROM "+table); got != want {
				t.Errorf("%s: %d rows, want %d", table, got, want)
			}
		}
	})

	t.Run("every issue kind", func(t *testing.T) {
		rows, err := pool.Query(ctx, `SELECT kind, count(*)::int FROM import_issues GROUP BY kind`)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]int{}
		var kind string
		var n int
		if _, err := pgx.ForEachRow(rows, []any{&kind, &n}, func() error { got[kind] = n; return nil }); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, wantBaseIssues) {
			t.Errorf("issues by kind:\n got %v\nwant %v", got, wantBaseIssues)
		}
	})

	t.Run("issues belong to their source's run", func(t *testing.T) {
		n := queryInt(t, pool, `SELECT count(*) FROM import_issues i JOIN import_runs r ON r.id = i.run_id
			WHERE r.source = $1 AND i.kind = $2`, PathRoutes, KindSameAirport)
		if n != 1 {
			t.Errorf("same_airport issues on the routes run: %d, want 1", n)
		}
	})

	t.Run("invalid_row keeps the raw line", func(t *testing.T) {
		var raw string
		err := pool.QueryRow(ctx, `SELECT raw_row FROM import_issues i JOIN import_runs r ON r.id = i.run_id
			WHERE r.source = $1 AND i.kind = 'invalid_row' AND i.detail LIKE 'expected%'`, PathRoutes).Scan(&raw)
		if err != nil {
			t.Fatal(err)
		}
		if raw != "LY,1,TLV" {
			t.Errorf("raw_row = %q, want %q", raw, "LY,1,TLV")
		}
	})

	t.Run("airport fields", func(t *testing.T) {
		var iata, muni *string
		var lon, lat float64
		var sched bool
		err := pool.QueryRow(ctx, `SELECT iata, municipality, ST_X(location::geometry), ST_Y(location::geometry), scheduled_service
			FROM airports WHERE ident = 'LLBG'`).Scan(&iata, &muni, &lon, &lat, &sched)
		if err != nil {
			t.Fatal(err)
		}
		if deref(iata) != "TLV" || deref(muni) != "Tel Aviv" || lon != 34.8867 || lat != 32.0114 || !sched {
			t.Errorf("LLBG: iata %s muni %s lon %v lat %v sched %v", deref(iata), deref(muni), lon, lat, sched)
		}
		// The losing duplicate keeps its row without IATA; an empty municipality is NULL.
		err = pool.QueryRow(ctx, `SELECT iata, municipality FROM airports WHERE ident = 'XDUP'`).Scan(&iata, &muni)
		if err != nil {
			t.Fatal(err)
		}
		if iata != nil || muni != nil {
			t.Errorf("XDUP: iata %s municipality %s, want both NULL", deref(iata), deref(muni))
		}
		// Multi-line quoted field parsed: CDG exists.
		if n := queryInt(t, pool, `SELECT count(*) FROM airports WHERE iata = 'CDG'`); n != 1 {
			t.Errorf("CDG rows %d, want 1", n)
		}
	})

	t.Run("airline fields", func(t *testing.T) {
		tests := []struct {
			id                         int64
			iata, icao, country, alias string
			active                     bool
		}{
			{1, "LY", "ELY", "IL", "<nil>", true},
			{2, "BA", "BAW", "GB", "<nil>", true}, // lowercase code, padded/lowercase country
			{3, "AA", "<nil>", "<nil>", "<nil>", false},
			{5, "DD", "DU2", "FR", "<nil>", false}, // active "n" is false
			{6, "<nil>", "<nil>", "IL", "<nil>", true},
		}
		for _, tt := range tests {
			var iata, icao, country, alias *string
			var active bool
			err := pool.QueryRow(ctx, `SELECT iata, icao, country_code, alias, active FROM airlines WHERE id = $1`, tt.id).
				Scan(&iata, &icao, &country, &alias, &active)
			if err != nil {
				t.Fatalf("airline %d: %v", tt.id, err)
			}
			got := []string{deref(iata), deref(icao), deref(country), deref(alias)}
			if want := []string{tt.iata, tt.icao, tt.country, tt.alias}; !reflect.DeepEqual(got, want) || active != tt.active {
				t.Errorf("airline %d: %v active=%v, want %v active=%v", tt.id, got, active, want, tt.active)
			}
		}
		if n := queryInt(t, pool, `SELECT count(*) FROM airlines WHERE id <= 0`); n != 0 {
			t.Errorf("placeholder airline loaded")
		}
	})

	t.Run("aircraft types", func(t *testing.T) {
		if n := queryInt(t, pool, `SELECT count(*) FROM aircraft_types WHERE iata = '320'`); n != 1 {
			t.Errorf("iata 320 rows %d, want 1", n)
		}
		if n := queryInt(t, pool, `SELECT count(*) FROM aircraft_types WHERE name = 'Airbus A320 Copy' AND iata IS NULL`); n != 1 {
			t.Errorf("duplicate aircraft IATA not cleared")
		}
	})

	t.Run("route fields and distance", func(t *testing.T) {
		type r struct {
			airline   int64
			src, dst  string
			codeshare bool
			stops     int
			equipment []string
		}
		rows, err := pool.Query(ctx, `SELECT r.airline_id, s.ident, d.ident, r.codeshare, r.stops, r.equipment
			FROM routes r JOIN airports s ON s.id = r.src_airport_id JOIN airports d ON d.id = r.dst_airport_id
			ORDER BY r.id`)
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (r, error) {
			var x r
			err := row.Scan(&x.airline, &x.src, &x.dst, &x.codeshare, &x.stops, &x.equipment)
			return x, err
		})
		if err != nil {
			t.Fatal(err)
		}
		want := []r{
			{1, "LLBG", "EGLL", false, 0, []string{"789"}},
			{1, "EGLL", "LLBG", false, 0, []string{"789", "320"}},
			{2, "EGLL", "KJFK", true, 0, []string{}},
			{1, "LLBG", "LLOV", false, 0, []string{"320"}},
			{2, "KJFK", "LFPG", false, 1, []string{"77W", "388"}},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("routes:\n got %+v\nwant %+v", got, want)
		}

		// distance_km equals PostGIS's ST_Distance / 1000 and is about right.
		var dist, expect float64
		err = pool.QueryRow(ctx, `SELECT r.distance_km, ST_Distance(s.location, d.location) / 1000.0
			FROM routes r JOIN airports s ON s.id = r.src_airport_id JOIN airports d ON d.id = r.dst_airport_id
			WHERE s.ident = 'LLBG' AND d.ident = 'EGLL'`).Scan(&dist, &expect)
		if err != nil {
			t.Fatal(err)
		}
		if dist != expect || math.Abs(dist-3590) > 30 {
			t.Errorf("TLV-LHR distance %v km (PostGIS %v), want about 3590", dist, expect)
		}
	})
}

// TestRunLifecycle walks one database through: first import, skipped
// re-run, a failed attempt (rolled back), a parse failure and a full
// replace with changed files.
func TestRunLifecycle(t *testing.T) {
	t.Parallel()
	pool := testdb.Start(t)
	ctx := context.Background()

	if _, err := runImport(t, pool, baseDir); err != nil {
		t.Fatalf("first run: %v", err)
	}
	maxRouteID := queryInt(t, pool, `SELECT max(id) FROM routes`)

	t.Run("unchanged files are skipped", func(t *testing.T) {
		rep, err := runImport(t, pool, baseDir)
		if err != nil {
			t.Fatal(err)
		}
		if !rep.Skipped {
			t.Fatal("second run should be skipped")
		}
		want := append(repeat("succeeded", 6), repeat("skipped", 6)...)
		if got := runStatuses(t, pool); !reflect.DeepEqual(got, want) {
			t.Errorf("statuses %v, want %v", got, want)
		}
		// No data changed: a reload would have given routes new ids.
		if got := queryInt(t, pool, `SELECT max(id) FROM routes`); got != maxRouteID {
			t.Errorf("routes were reloaded (max id %d -> %d)", maxRouteID, got)
		}
		if n := queryInt(t, pool, `SELECT count(*) FROM import_runs WHERE status = 'skipped' AND finished_at IS NULL`); n != 0 {
			t.Errorf("skipped runs without finished_at: %d", n)
		}
	})

	changed := changedCopy(t)

	t.Run("failure inside the transaction rolls back", func(t *testing.T) {
		boom := errors.New("boom")
		_, err := Run(ctx, pool, Options{DataDir: changed, Offline: true,
			beforeCommit: func(context.Context, pgx.Tx) error { return boom }})
		if !errors.Is(err, boom) {
			t.Fatalf("want boom, got %v", err)
		}
		if n := queryInt(t, pool, `SELECT count(*) FROM routes`); n != 5 {
			t.Errorf("routes %d after rollback, want the original 5", n)
		}
		if n := queryInt(t, pool, `SELECT count(*) FROM airports WHERE name = 'Ben Gurion Renamed'`); n != 0 {
			t.Error("changed data leaked out of the rolled-back transaction")
		}
		got := runStatuses(t, pool)
		if tail := got[len(got)-6:]; !reflect.DeepEqual(tail, repeat("failed", 6)) {
			t.Errorf("last statuses %v, want 6 x failed", tail)
		}
		if n := queryInt(t, pool, `SELECT count(*) FROM import_issues i JOIN import_runs r ON r.id = i.run_id
			WHERE r.status = 'failed'`); n != 0 {
			t.Errorf("failed run kept %d issues", n)
		}
	})

	t.Run("parse failure marks runs failed", func(t *testing.T) {
		dir := copyDir(t, changed)
		writeFile(t, dir, PathAirports, "\"id\",\"ident\"\n1,\"X\"\n") // required columns missing
		_, err := runImport(t, pool, dir)
		var fe *FileError
		if !errors.As(err, &fe) || fe.Source != PathAirports {
			t.Fatalf("want *FileError for airports, got %v", err)
		}
		got := runStatuses(t, pool)
		if tail := got[len(got)-6:]; !reflect.DeepEqual(tail, repeat("failed", 6)) {
			t.Errorf("last statuses %v, want 6 x failed", tail)
		}
		if n := queryInt(t, pool, `SELECT count(*) FROM routes`); n != 5 {
			t.Errorf("routes %d, want the original 5", n)
		}
	})

	t.Run("missing file in offline mode", func(t *testing.T) {
		dir := copyDir(t, changed)
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(PathPlanes))); err != nil {
			t.Fatal(err)
		}
		before := len(runStatuses(t, pool))
		_, err := runImport(t, pool, dir)
		if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("want fs.ErrNotExist, got %v", err)
		}
		if after := len(runStatuses(t, pool)); after != before {
			t.Errorf("a missing file wrote %d import_runs rows", after-before)
		}
	})

	t.Run("changed files fully replace the data", func(t *testing.T) {
		rep, err := runImport(t, pool, changed)
		if err != nil {
			t.Fatal(err)
		}
		if rep.Skipped {
			t.Fatal("changed files must not be skipped")
		}
		if n := queryInt(t, pool, `SELECT count(*) FROM routes`); n != 2 {
			t.Errorf("routes %d, want 2", n)
		}
		if n := queryInt(t, pool, `SELECT count(*) FROM airports WHERE name = 'Ben Gurion Renamed'`); n != 1 {
			t.Error("airport rename not applied")
		}
		got := runStatuses(t, pool)
		if tail := got[len(got)-6:]; !reflect.DeepEqual(tail, repeat("succeeded", 6)) {
			t.Errorf("last statuses %v, want 6 x succeeded", tail)
		}
		// Issues of the new run: only airports and others unchanged, routes has none now.
		if n := queryInt(t, pool, `SELECT count(*) FROM import_issues i JOIN import_runs r ON r.id = i.run_id
			WHERE r.id = (SELECT max(id) FROM import_runs WHERE source = $1)`, PathRoutes); n != 0 {
			t.Errorf("routes issues in the new run: %d, want 0", n)
		}
		// And the next run on the same changed files is skipped again.
		rep, err = runImport(t, pool, changed)
		if err != nil || !rep.Skipped {
			t.Errorf("re-run after replace: skipped=%v err=%v", rep.Skipped, err)
		}
	})
}

// changedCopy copies testdata/base to a temp dir, renames an airport and
// keeps only the first two routes.
func changedCopy(t *testing.T) string {
	t.Helper()
	dir := copyDir(t, baseDir)
	path := filepath.Join(dir, filepath.FromSlash(PathAirports))
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, PathAirports, strings.Replace(string(b), "Ben Gurion International Airport", "Ben Gurion Renamed", 1))
	writeFile(t, dir, PathRoutes, "LY,1,TLV,1,LHR,2,,0,789\nLY,1,LHR,2,TLV,1,,0,789 320\n")
	return dir
}

func copyDir(t *testing.T, src string) string {
	t.Helper()
	dst := t.TempDir()
	if err := os.CopyFS(dst, os.DirFS(src)); err != nil {
		t.Fatal(err)
	}
	return dst
}

func writeFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(rel)), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDownloadThenImport(t *testing.T) {
	t.Parallel()
	pool := testdb.Start(t)
	dir := t.TempDir()
	rep, err := Run(context.Background(), pool, Options{DataDir: dir, Sources: serveTestdata(t)})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, s := range rep.Sources {
		if got := [2]int{s.Loaded, s.Rejected}; got != wantBase[s.Source] {
			t.Errorf("%s: %v, want %v", s.Source, got, wantBase[s.Source])
		}
	}
}
