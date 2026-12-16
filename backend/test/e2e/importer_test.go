package e2e

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// The six sources, by the relative path the spec uses as import_runs.source.
var importSources = []string{
	"ourairports/countries.csv",
	"ourairports/airports.csv",
	"openflights/airlines.dat",
	"openflights/routes.dat",
	"openflights/planes.dat",
	"openflights/countries.dat",
}

const rulesCase = "testdata/importer/rules"

// TestImporter runs the importer binary against hand-crafted files
// (testdata/importer/<case>/) and checks the database it leaves behind,
// following docs/specs/importer.md. One PostGIS is shared; each subtest
// starts from an empty, migrated schema.
func TestImporter(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test; needs Docker (skipped with -short)")
	}
	requireBinary(t, "importer")
	pool, dsn := startDB(t)
	env := []string{"DATABASE_URL=" + dsn}
	run := func(t *testing.T, dir string) runResult {
		t.Helper()
		return runImporter(t, env, "-offline", "-data-dir", dir)
	}
	mustRun := func(t *testing.T, dir string) runResult {
		t.Helper()
		res := run(t, dir)
		if res.code != 0 {
			t.Fatalf("spec: exit 0 on success; importer failed\n%s", res)
		}
		return res
	}

	t.Run("rules", func(t *testing.T) {
		resetDB(t, pool)
		res := mustRun(t, copyDir(t, rulesCase))
		testImporterRules(t, pool, res)
	})

	t.Run("second run with unchanged files is skipped", func(t *testing.T) {
		resetDB(t, pool)
		dir := copyDir(t, rulesCase)
		mustRun(t, dir)
		before := snapshot(t, pool)
		lastID := maxRunID(t, pool)

		res := run(t, dir)
		if res.code != 0 {
			t.Fatalf("spec: a skipped run exits 0\n%s", res)
		}
		if after := snapshot(t, pool); after != before {
			t.Errorf("spec: a skipped run changes no data (route/aircraft ids included)\n before %v\n after  %v", before, after)
		}
		runs := runsAfter(t, pool, lastID)
		checkRunSet(t, runs, "skipped", "spec: insert one import_runs row per source with status='skipped'")
	})

	t.Run("changed files fully replace the data", func(t *testing.T) {
		resetDB(t, pool)
		dir := copyDir(t, rulesCase)
		mustRun(t, dir)
		lastID := maxRunID(t, pool)

		// Keep only the first two routes; drop airline 8, add airline 14.
		routes := readLines(t, filepath.Join(dir, "openflights", "routes.dat"))
		writeLines(t, filepath.Join(dir, "openflights", "routes.dat"), routes[:2])
		var airlines []string
		for _, l := range readLines(t, filepath.Join(dir, "openflights", "airlines.dat")) {
			if !strings.Contains(l, "Dummy Ghost Air") {
				airlines = append(airlines, l)
			}
		}
		airlines = append(airlines, `14,"Dummy New Air",\N,"DN","DNA",\N,"Israel","Y"`)
		writeLines(t, filepath.Join(dir, "openflights", "airlines.dat"), airlines)

		res := mustRun(t, dir)
		checkRunSet(t, runsAfter(t, pool, lastID), "succeeded", "spec: a run on changed files loads everything again")

		if n := count(t, pool, "SELECT count(*) FROM routes"); n != 2 {
			t.Errorf("spec: changed files fully replace the data; routes = %d, want 2", n)
		}
		if n := count(t, pool, "SELECT count(*) FROM airlines WHERE id = 8"); n != 0 {
			t.Error("spec: fully replace: airline 8 was removed from the file but is still loaded")
		}
		if n := count(t, pool, "SELECT count(*) FROM airlines WHERE id = 14 AND iata = 'DN' AND country_code = 'IL'"); n != 1 {
			t.Error("spec: fully replace: new airline 14 (DN, Israel) not loaded")
		}
		if n := count(t, pool, "SELECT count(*) FROM airlines"); n != 12 {
			t.Errorf("airlines = %d, want 12 (11 kept + 1 new)", n)
		}
		if n := count(t, pool, "SELECT count(*) FROM airports"); n != 13 {
			t.Errorf("airports = %d, want 13 (unchanged file, reloaded)", n)
		}
		// Issues of the new run only: airlines 6 and 7 are still unmapped.
		kinds := issueKinds(t, pool, lastID)
		if kinds["unmapped_country"] != 2 {
			t.Errorf("second run: unmapped_country issues = %d, want 2 (airlines 6, 7)", kinds["unmapped_country"])
		}
		if kinds["duplicate_route"] != 0 || kinds["unmatched_airline"] != 0 {
			t.Errorf("second run: route issues %v, want none (only two good routes left)", kinds)
		}
		checkSummaryLine(t, res, "openflights/routes.dat", 2, 0)
	})

	t.Run("missing file with -offline fails and keeps the data", func(t *testing.T) {
		resetDB(t, pool)
		dir := copyDir(t, rulesCase)
		mustRun(t, dir)
		before := snapshot(t, pool)
		lastID := maxRunID(t, pool)

		planes := filepath.Join(dir, "openflights", "planes.dat")
		saved, err := os.ReadFile(planes)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(planes); err != nil {
			t.Fatal(err)
		}
		res := run(t, dir)
		if res.code == 0 {
			t.Errorf("spec: with -offline \"a missing file is an error\" (non-zero exit); got exit 0\n%s", res)
		}
		if after := snapshot(t, pool); after != before {
			t.Errorf("spec: a failed run rolls back completely; data changed\n before %v\n after  %v", before, after)
		}
		for _, r := range runsAfter(t, pool, lastID) {
			if r.status != "failed" {
				t.Errorf("spec: import_runs rows written for a failed attempt end as failed; %s is %q", r.source, r.status)
			}
		}

		// Restore the file: checksums equal the last succeeded run again.
		if err := os.WriteFile(planes, saved, 0o644); err != nil {
			t.Fatal(err)
		}
		lastID = maxRunID(t, pool)
		res = run(t, dir)
		if res.code != 0 {
			t.Fatalf("rerun after restoring the file: exit %d\n%s", res.code, res)
		}
		checkRunSet(t, runsAfter(t, pool, lastID), "skipped",
			"spec: skipped when every checksum equals the latest succeeded run (a failed run in between doesn't count)")
	})

	t.Run("database error rolls back and marks runs failed", func(t *testing.T) {
		resetDB(t, pool)
		dir := copyDir(t, rulesCase)
		mustRun(t, dir)
		before := snapshot(t, pool)
		lastID := maxRunID(t, pool)

		// Change a file harmlessly so the run is not skipped...
		path := filepath.Join(dir, "ourairports", "countries.csv")
		lines := readLines(t, path)
		for i, l := range lines {
			if strings.Contains(l, `"FR","France","EU"`) {
				lines[i] = strings.Replace(l, `"France"`, `"France (changed)"`, 1)
			}
		}
		writeLines(t, path, lines)

		// ...and make the database itself fail inside the data transaction:
		// a trigger that rejects every insert into routes. Black-box: the
		// test changes only the database, never the importer.
		ctx := context.Background()
		if _, err := pool.Exec(ctx, `
			CREATE FUNCTION e2e_reject_routes() RETURNS trigger LANGUAGE plpgsql AS
			$$ BEGIN RAISE EXCEPTION 'e2e: inserts into routes are blocked'; END $$;
			CREATE TRIGGER e2e_reject_routes BEFORE INSERT ON routes
			FOR EACH ROW EXECUTE FUNCTION e2e_reject_routes();`); err != nil {
			t.Fatalf("install failing trigger: %v", err)
		}
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `
				DROP TRIGGER IF EXISTS e2e_reject_routes ON routes;
				DROP FUNCTION IF EXISTS e2e_reject_routes();`)
		})

		res := run(t, dir)
		if res.code == 0 {
			t.Errorf("spec: non-zero exit on a database error; got exit 0\n%s", res)
		}
		if after := snapshot(t, pool); after != before {
			t.Errorf("spec: if anything fails, roll back completely; data changed\n before %v\n after  %v", before, after)
		}
		runs := runsAfter(t, pool, lastID)
		if len(runs) == 0 {
			t.Error("spec: the import_runs rows written for that attempt end as failed (written outside the data transaction); found none")
		}
		for _, r := range runs {
			if r.status != "failed" {
				t.Errorf("spec: import_runs rows of a failed attempt end as failed; %s is %q", r.source, r.status)
			}
		}
	})

	t.Run("missing DATABASE_URL fails", func(t *testing.T) {
		res := runImporter(t, []string{"DATABASE_URL="}, "-offline", "-data-dir", copyDir(t, rulesCase))
		if res.code == 0 {
			t.Errorf("spec: DATABASE_URL is required; exit 0 without it\n%s", res)
		}
	})
}

func testImporterRules(t *testing.T, pool *pgxpool.Pool, res runResult) {
	ctx := context.Background()
	kinds := issueKinds(t, pool, 0)

	t.Run("countries: every row becomes a country", func(t *testing.T) {
		got := queryStrings(t, pool, "SELECT code || ' ' || name || ' ' || continent FROM countries ORDER BY code")
		want := []string{"DE Germany EU", "FR France EU", "GB United Kingdom EU", "IL Israel AS", "US United States NA"}
		if !equalStrings(got, want) {
			t.Errorf("countries\n got  %v\n want %v", got, want)
		}
	})

	t.Run("airports: type filter", func(t *testing.T) {
		got := queryStrings(t, pool, "SELECT id::text FROM airports ORDER BY id")
		want := []string{"100", "101", "102", "103", "104", "120", "121", "130", "131", "132", "140", "141", "150"}
		if !equalStrings(got, want) {
			t.Errorf("spec: keep large/medium/small/seaplane; drop others silently; reject unknown country and bad coordinates\n got  %v\n want %v", got, want)
		}
	})

	t.Run("airports: field mapping", func(t *testing.T) {
		type ap struct {
			iata, icao, municipality, region *string
			scheduled                        bool
			lat, lon                         float64
			srid                             int
		}
		get := func(id int) ap {
			var a ap
			err := pool.QueryRow(ctx, `
				SELECT iata, icao, municipality, region_code, scheduled_service,
				       ST_Y(location::geometry), ST_X(location::geometry), ST_SRID(location::geometry)
				FROM airports WHERE id = $1`, id).
				Scan(&a.iata, &a.icao, &a.municipality, &a.region, &a.scheduled, &a.lat, &a.lon, &a.srid)
			if err != nil {
				t.Fatalf("airport %d: %v", id, err)
			}
			return a
		}
		tlv := get(100)
		if str(tlv.iata) != "TLV" || str(tlv.icao) != "LLBG" || str(tlv.municipality) != "Tel Aviv" ||
			str(tlv.region) != "IL-M" || !tlv.scheduled {
			t.Errorf("airport 100: iata=%s icao=%s municipality=%s region=%s scheduled=%v; want TLV LLBG \"Tel Aviv\" IL-M true",
				str(tlv.iata), str(tlv.icao), str(tlv.municipality), str(tlv.region), tlv.scheduled)
		}
		if math.Abs(tlv.lat-32.0114) > 1e-9 || math.Abs(tlv.lon-34.8867) > 1e-9 || tlv.srid != 4326 {
			t.Errorf("spec: location = point(longitude_deg, latitude_deg), SRID 4326; got lat=%v lon=%v srid=%d", tlv.lat, tlv.lon, tlv.srid)
		}
		if llhz := get(104); llhz.iata != nil || llhz.scheduled {
			t.Errorf("airport 104 (LLHZ): empty iata_code -> NULL, scheduled_service \"no\" -> false; got iata=%s scheduled=%v",
				str(llhz.iata), llhz.scheduled)
		}
		if a := get(140); a.scheduled {
			t.Error("airport 140: scheduled_service \"\" -> false (anything but yes)")
		}
		a := get(150)
		if str(a.iata) != "XDD" || str(a.icao) != "EGXD" {
			t.Errorf("spec: iata/icao from iata_code/icao_code, uppercased (not gps_code); airport 150 iata=%s icao=%s, want XDD EGXD",
				str(a.iata), str(a.icao))
		}
		if a.municipality != nil || a.region != nil {
			t.Errorf("spec: empty municipality / iso_region -> NULL; airport 150 municipality=%s region=%s", str(a.municipality), str(a.region))
		}
	})

	t.Run("airports: unknown country and invalid location", func(t *testing.T) {
		if kinds["unknown_country"] != 1 {
			t.Errorf("spec: iso_country not in countries -> reject, issue unknown_country; got %d issues, want 1 (airport 108)", kinds["unknown_country"])
		}
		if kinds["invalid_location"] != 3 {
			t.Errorf("spec: missing or out-of-range coordinate -> reject, issue invalid_location; got %d, want 3 (lat 95, lon missing, lon 200)",
				kinds["invalid_location"])
		}
	})

	t.Run("airports: duplicate IATA winner", func(t *testing.T) {
		want := map[int]string{
			100: "TLV",    // the TLV heliport (dropped type) does not compete
			120: "<null>", // large but unscheduled loses to...
			121: "AAA",    // ...scheduled small (rule 1: scheduled_service)
			130: "<null>",
			131: "BBB", // rule 2: medium > small > seaplane
			132: "<null>",
			140: "CCC", // rule 3: lowest id (listed after 141 in the file)
			141: "<null>",
		}
		for id, w := range want {
			var iata *string
			if err := pool.QueryRow(ctx, "SELECT iata FROM airports WHERE id = $1", id).Scan(&iata); err != nil {
				t.Fatalf("airport %d: %v", id, err)
			}
			if str(iata) != w {
				t.Errorf("airport %d: iata %s, want %s (spec: winner by scheduled_service, then type rank, then lowest id; others keep the row with iata NULL)",
					id, str(iata), w)
			}
		}
		if kinds["duplicate_iata"] != 4 {
			t.Errorf("spec: each loser logs duplicate_iata; got %d, want 4 (120, 130, 132, 141)", kinds["duplicate_iata"])
		}
	})

	t.Run("aircraft types", func(t *testing.T) {
		got := queryStrings(t, pool, `SELECT name || '|' || coalesce(iata, '<null>') || '|' || coalesce(icao, '<null>') FROM aircraft_types ORDER BY name`)
		want := []string{
			"Airbus A320|320|A320",
			"Airbus A320 Duplicate|<null>|A32D",
			"Boeing 787-9|789|B789",
			"Dummy Glider|<null>|<null>",
			"Dummy Prop|<null>|DPRP",
		}
		if !equalStrings(got, want) {
			t.Errorf("spec: \\N or empty -> NULL; a duplicate iata keeps the first row, later ones get NULL\n got  %v\n want %v", got, want)
		}
		if kinds["duplicate_aircraft_iata"] != 1 {
			t.Errorf("spec: issue duplicate_aircraft_iata; got %d, want 1", kinds["duplicate_aircraft_iata"])
		}
	})

	t.Run("airlines", func(t *testing.T) {
		const n = "<null>"
		// id: name|alias|iata|icao|callsign|country_code|active
		want := map[int]string{
			1:  "El Al Israel Airlines|" + n + "|LY|ELY|ELAL|IL|true",
			2:  "British Airways|" + n + "|BA|BAW|SPEEDBIRD|GB|true",
			3:  "Lufthansa|Lufthansa German|LH|DLH|LUFTHANSA|DE|true", // trimmed + uppercased codes
			4:  "Dummy Placeholder Air|" + n + "|" + n + "|" + n + "|" + n + "|IL|false",
			5:  "Dummy Bad Codes Air|" + n + "|" + n + "|" + n + "|" + n + "|IL|true", // iata 3 chars, icao 2 chars
			6:  "Dummy Atlantis Airways|" + n + "|AW|ATL|ATLANTIS|" + n + "|true",     // name maps to AT, not in countries
			7:  "Dummy Nowhere Air|" + n + "|NW|NWH|" + n + "|" + n + "|true",         // maps to \N
			8:  "Dummy Ghost Air|" + n + "|GH|GHO|" + n + "|" + n + "|false",          // not in countries.dat
			9:  "Dummy Case Air|" + n + "|CA|CSA|" + n + "|IL|true",                   // "  israel " case-insensitive, trimmed
			10: "Dummy Shared Code One|" + n + "|SC|SCO|" + n + "|IL|true",
			11: "Dummy Shared Code Two|" + n + "|SC|SCT|" + n + "|DE|true",
			12: "Dummy Unique ICAO Air|" + n + "|" + n + "|UIQ|" + n + "|DE|true",
		}
		got := map[int]string{}
		rows, err := pool.Query(ctx, `
			SELECT id, name || '|' || coalesce(alias, '<null>') || '|' || coalesce(iata, '<null>') || '|' ||
			       coalesce(icao, '<null>') || '|' || coalesce(callsign, '<null>') || '|' ||
			       coalesce(country_code, '<null>') || '|' || active::text
			FROM airlines`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var id int
			var s string
			if err := rows.Scan(&id, &s); err != nil {
				t.Fatal(err)
			}
			got[id] = s
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if _, ok := got[-1]; ok {
			t.Error("spec: skip airline rows with id <= 0; id -1 was loaded")
		}
		if _, ok := got[0]; ok {
			t.Error("spec: skip airline rows with id <= 0; id 0 was loaded")
		}
		for id, w := range want {
			if got[id] != w {
				t.Errorf("airline %d\n got  %q\n want %q\n(spec: placeholders \\N, empty, -, N/A -> NULL; iata 2 / icao 3 chars after trim+upper; country via countries.dat; active Y -> true)",
					id, got[id], w)
			}
		}
		if len(got) != len(want) {
			t.Errorf("airlines loaded: %d, want %d", len(got), len(want))
		}
		if kinds["unmapped_country"] != 3 {
			t.Errorf("spec: unmappable country -> NULL + issue unmapped_country, airline still loaded; got %d issues, want 3 (6, 7, 8)",
				kinds["unmapped_country"])
		}
	})

	t.Run("routes", func(t *testing.T) {
		want := []string{
			"1 EGLL-LLBG codeshare=true stops=0 [789 320]", // equipment split on whitespace (two spaces)
			"1 LLBG-DE-0131 codeshare=false stops=0 [320]", // BBB -> the dedupe winner 131
			"1 LLBG-EGLL codeshare=false stops=0 [789]",    // airport ids in the file are ignored; first of a duplicate kept
			"1 LLBG-FR-0140 codeshare=false stops=0 [320]",
			"1 LLBG-GB-0150 codeshare=false stops=0 [320]", // xdd stored as XDD
			"1 LLBG-KJFK codeshare=false stops=0 [789]",    // airline id 1 beats code BA
			"1 LLBG-US-0121 codeshare=false stops=0 [320]",
			"1 LLHZ-LLBG codeshare=false stops=0 []", // 4-char code matched on icao
			"10 EGLL-EDDF codeshare=false stops=0 [320]",
			"12 EDDF-EGLL codeshare=false stops=0 [320]", // code UIQ on icao
			"2 EGLL-KJFK codeshare=false stops=0 []",     // empty equipment
			"2 KJFK-EGLL codeshare=false stops=0 [320]",  // airline id \N, code BA on iata
			"3 EDDF-KJFK codeshare=false stops=0 [320]",  // unknown airline id 999 -> code LH
			"3 EDDF-LLBG codeshare=false stops=1 [320]",  // code DLH on icao
		}
		rows, err := pool.Query(ctx, `
			SELECT r.airline_id, s.ident, d.ident, r.codeshare, r.stops, r.equipment,
			       r.distance_km, ST_Distance(s.location, d.location) / 1000.0
			FROM routes r
			JOIN airports s ON s.id = r.src_airport_id
			JOIN airports d ON d.id = r.dst_airport_id`)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for rows.Next() {
			var (
				airline       int64
				src, dst      string
				codeshare     bool
				stops         int16
				equipment     []string
				km, postgisKm float64
			)
			if err := rows.Scan(&airline, &src, &dst, &codeshare, &stops, &equipment, &km, &postgisKm); err != nil {
				t.Fatal(err)
			}
			if equipment == nil {
				equipment = []string{}
			}
			got = append(got, strconv.FormatInt(airline, 10)+" "+src+"-"+dst+
				" codeshare="+strconv.FormatBool(codeshare)+" stops="+strconv.Itoa(int(stops))+
				" ["+strings.Join(equipment, " ")+"]")
			if math.Abs(km-postgisKm) > 1e-6 {
				t.Errorf("%s-%s: distance_km %v, PostGIS ST_Distance/1000 = %v (spec: computed in PostGIS)", src, dst, km, postgisKm)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		sort.Strings(got)
		sort.Strings(want)
		if !equalStrings(got, want) {
			t.Errorf("routes\n got  %q\n want %q", got, want)
		}
	})

	t.Run("routes: issues", func(t *testing.T) {
		for kind, want := range map[string]int{
			"unmatched_airline": 2, // SC matches two airlines; ZZ matches none
			"unmatched_airport": 2, // XXX, QQQQ
			"same_airport":      1, // LLBG -> TLV
			"duplicate_route":   1, // second LY TLV-LHR
		} {
			if kinds[kind] != want {
				t.Errorf("spec: issue %s: got %d, want %d", kind, kinds[kind], want)
			}
		}
		details := queryStrings(t, pool, "SELECT detail FROM import_issues WHERE kind = 'unmatched_airport' ORDER BY detail")
		for _, code := range []string{"XXX", "QQQQ"} {
			found := false
			for _, d := range details {
				found = found || strings.Contains(d, code)
			}
			if !found {
				t.Errorf("spec: unmatched_airport with the code in detail; no detail mentions %s: %q", code, details)
			}
		}
	})

	t.Run("invalid_row", func(t *testing.T) {
		if kinds["invalid_row"] != 5 {
			t.Errorf("spec: unparseable rows -> invalid_row; got %d, want 5 (airlines: bad id, short row; routes: stops -1, stops x, short row)",
				kinds["invalid_row"])
		}
		raws := queryStrings(t, pool, "SELECT coalesce(raw_row, '<null>') FROM import_issues WHERE kind = 'invalid_row'")
		for _, want := range []string{"Dummy Bad Id Air", "Dummy Short Row Air", ",-1,320", ",x,320"} {
			found := false
			for _, r := range raws {
				found = found || strings.Contains(r, want)
			}
			if !found {
				t.Errorf("spec: the raw line goes in raw_row; no raw_row contains %q: %q", want, raws)
			}
		}
		found := false
		for _, r := range raws {
			found = found || strings.TrimSpace(r) == "LY,1,TLV"
		}
		if !found {
			t.Errorf("spec: the raw line goes in raw_row; want one raw_row equal to %q: %q", "LY,1,TLV", raws)
		}
	})

	t.Run("no other issue kinds", func(t *testing.T) {
		known := map[string]bool{
			"unknown_country": true, "invalid_location": true, "duplicate_iata": true,
			"duplicate_aircraft_iata": true, "unmapped_country": true, "unmatched_airline": true,
			"unmatched_airport": true, "same_airport": true, "duplicate_route": true, "invalid_row": true,
		}
		for k, n := range kinds {
			if !known[k] {
				t.Errorf("unexpected issue kind %q (%d); dropped airport types and id <= 0 airlines are not issues", k, n)
			}
		}
	})

	wantCounts := map[string][2]int{ // loaded, rejected
		"ourairports/countries.csv": {5, 0},
		"ourairports/airports.csv":  {13, 4},
		"openflights/airlines.dat":  {12, 2},
		"openflights/planes.dat":    {5, 0},
		"openflights/routes.dat":    {14, 9},
	}

	t.Run("import_runs", func(t *testing.T) {
		runs := runsAfter(t, pool, 0)
		checkRunSet(t, runs, "succeeded", "spec: one import_runs row per source file per run")
		for _, r := range runs {
			if r.checksum == "" {
				t.Errorf("%s: empty checksum", r.source)
			}
			w, ok := wantCounts[r.source]
			if !ok {
				continue // openflights/countries.dat: lookup only; counts unspecified
			}
			if r.loaded != w[0] || r.rejected != w[1] {
				t.Errorf("%s: rows_loaded=%d rows_rejected=%d, want %d/%d", r.source, r.loaded, r.rejected, w[0], w[1])
			}
		}
	})

	t.Run("stdout summary", func(t *testing.T) {
		for _, src := range importSources {
			if w, ok := wantCounts[src]; ok {
				checkSummaryLine(t, res, src, w[0], w[1])
			} else {
				checkSummaryLine(t, res, src, -1, -1)
			}
		}
	})

	t.Run("stderr is JSON logs", func(t *testing.T) {
		for _, line := range strings.Split(res.stderr, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			if !json.Valid([]byte(line)) {
				t.Errorf("spec: log through log/slog (JSON) to stderr; non-JSON line: %q", line)
			}
		}
	})

	t.Run("elevation_ft", func(t *testing.T) {
		t.Skip("spec ambiguous: importer.md does not say how elevation_ft (or name/ident) is mapped")
	})
}

// --- helpers ---

func resetDB(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	_, err := pool.Exec(context.Background(),
		`TRUNCATE import_issues, import_runs, routes, aircraft_types, airlines, airports, countries RESTART IDENTITY CASCADE`)
	if err != nil {
		t.Fatalf("reset db: %v", err)
	}
}

// snapshot fingerprints every data table (all columns, ids included).
func snapshot(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var out []string
	for _, table := range []string{"countries", "airports", "airlines", "aircraft_types", "routes"} {
		var s string
		err := pool.QueryRow(context.Background(),
			"SELECT count(*)::text || ':' || coalesce(md5(string_agg(x::text, '|' ORDER BY x::text)), '') FROM "+table+" x").Scan(&s)
		if err != nil {
			t.Fatalf("snapshot %s: %v", table, err)
		}
		out = append(out, table+"="+s)
	}
	return strings.Join(out, " ")
}

type importRun struct {
	source, status, checksum string
	loaded, rejected         int
}

func maxRunID(t *testing.T, pool *pgxpool.Pool) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(context.Background(), "SELECT coalesce(max(id), 0) FROM import_runs").Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func runsAfter(t *testing.T, pool *pgxpool.Pool, id int64) []importRun {
	t.Helper()
	rows, err := pool.Query(context.Background(),
		"SELECT source, status, checksum, rows_loaded, rows_rejected FROM import_runs WHERE id > $1 ORDER BY id", id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []importRun
	for rows.Next() {
		var r importRun
		if err := rows.Scan(&r.source, &r.status, &r.checksum, &r.loaded, &r.rejected); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// checkRunSet requires exactly one run per source, all with status.
func checkRunSet(t *testing.T, runs []importRun, status, rule string) {
	t.Helper()
	var got []string
	for _, r := range runs {
		got = append(got, r.source)
		if r.status != status {
			t.Errorf("%s: import_runs status %q, want %q (%s)", r.source, r.status, status, rule)
		}
	}
	sort.Strings(got)
	want := append([]string(nil), importSources...)
	sort.Strings(want)
	if !equalStrings(got, want) {
		t.Errorf("%s; source equals the relative path (forward slashes)\n got  %v\n want %v", rule, got, want)
	}
}

// issueKinds counts import_issues by kind for runs with id > afterRun.
func issueKinds(t *testing.T, pool *pgxpool.Pool, afterRun int64) map[string]int {
	t.Helper()
	rows, err := pool.Query(context.Background(),
		"SELECT kind, count(*) FROM import_issues WHERE run_id > $1 GROUP BY kind", afterRun)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			t.Fatal(err)
		}
		out[k] = n
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// checkSummaryLine requires "importer: <src> loaded=N rejected=M" on stdout;
// negative counts mean any value.
func checkSummaryLine(t *testing.T, res runResult, src string, loaded, rejected int) {
	t.Helper()
	re := regexp.MustCompile(`(?m)^importer: ` + regexp.QuoteMeta(src) + ` loaded=(\d+) rejected=(\d+)\r?$`)
	m := re.FindStringSubmatch(res.stdout)
	if m == nil {
		t.Errorf("spec: one stdout summary line per source, \"importer: %s loaded=N rejected=N\"; not found in:\n%s", src, res.stdout)
		return
	}
	l, _ := strconv.Atoi(m[1])
	r, _ := strconv.Atoi(m[2])
	if loaded >= 0 && (l != loaded || r != rejected) {
		t.Errorf("summary %s: loaded=%d rejected=%d, want %d/%d", src, l, r, loaded, rejected)
	}
}

func count(t *testing.T, pool *pgxpool.Pool, sql string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), sql).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func queryStrings(t *testing.T, pool *pgxpool.Pool, sql string) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), sql)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(data), "\n"), "\n")
}

func writeLines(t *testing.T, path string, lines []string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}
