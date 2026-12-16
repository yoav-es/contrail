package importer

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Cleaned rows, ready to load. A nil pointer field means SQL NULL.

type country struct {
	Code, Name, Continent string
}

type airport struct {
	ID               int64
	Ident            string
	IATA, ICAO       *string
	Name             string
	Type             string
	Municipality     *string
	CountryCode      string
	RegionCode       *string
	ElevationFt      *int32
	ScheduledService bool
	Lat, Lon         float64
	raw              string // kept for the duplicate_iata issue
}

type aircraftType struct {
	Name       string
	IATA, ICAO *string
}

type airline struct {
	ID                    int64
	Name                  string
	Alias, IATA, ICAO     *string
	Callsign, CountryCode *string
	Active                bool
}

type route struct {
	AirlineID, SrcID, DstID int64
	Codeshare               bool
	Stops                   int16
	Equipment               []string
}

// collector gathers issues and per-source counts while parsing.
type collector struct {
	issues   []Issue
	loaded   map[string]int
	rejected map[string]int
}

func newCollector() *collector {
	return &collector{loaded: map[string]int{}, rejected: map[string]int{}}
}

// rejectRow logs a rejected row: it counts as rejected for its source.
func (c *collector) rejectRow(source, raw string, e *RowError) {
	c.issues = append(c.issues, Issue{Source: source, Kind: e.Kind, Detail: e.Detail, Raw: raw})
	c.rejected[source]++
}

// note logs an issue for a row that is still loaded (e.g. a dropped IATA).
func (c *collector) note(source, raw, kind, detail string) {
	c.issues = append(c.issues, Issue{Source: source, Kind: kind, Detail: detail, Raw: raw})
}

// eachRecord streams records from r and calls fn for each one.
//   - A *RowError from the reader or from fn rejects that row and continues.
//   - Any other error stops the loop and is returned.
//
// errors.As is how the two are told apart: it walks the wrap chain looking
// for a *RowError and, if found, stores it in re.
func (c *collector) eachRecord(source string, rr *recordReader, fn func(raw string, f []string) error) error {
	for {
		raw, fields, err := rr.next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err == nil {
			err = fn(raw, fields)
		}
		var re *RowError
		switch {
		case err == nil:
		case errors.As(err, &re):
			c.rejectRow(source, raw, re)
		default:
			return &FileError{Source: source, Err: err}
		}
	}
}

// ---- OurAirports ---------------------------------------------------------

// header maps OurAirports column names to positions.
type header map[string]int

func readHeader(rr *recordReader, required ...string) (header, error) {
	_, fields, err := rr.next()
	if errors.Is(err, io.EOF) {
		return nil, errors.New("empty file: no header row")
	}
	if err != nil {
		return nil, fmt.Errorf("header: %w", err)
	}
	h := header{}
	for i, name := range fields {
		h[strings.TrimSpace(name)] = i
	}
	for _, name := range required {
		if _, ok := h[name]; !ok {
			return nil, fmt.Errorf("header: missing column %q", name)
		}
	}
	return h, nil
}

func (h header) checkLen(f []string) error {
	if len(f) != len(h) {
		return reject(KindInvalidRow, "expected %d columns, got %d", len(h), len(f))
	}
	return nil
}

var continents = map[string]bool{"AF": true, "AN": true, "AS": true, "EU": true, "NA": true, "OC": true, "SA": true}

func parseCountries(r io.Reader, c *collector) ([]country, error) {
	rr := newRecordReader(r, true, false)
	h, err := readHeader(rr, "code", "name", "continent")
	if err != nil {
		return nil, &FileError{Source: PathCountries, Err: err}
	}
	var out []country
	seen := map[string]bool{}
	err = c.eachRecord(PathCountries, rr, func(_ string, f []string) error {
		if err := h.checkLen(f); err != nil {
			return err
		}
		row := country{
			Code:      strings.ToUpper(strings.TrimSpace(f[h["code"]])),
			Name:      strings.TrimSpace(f[h["name"]]),
			Continent: strings.ToUpper(strings.TrimSpace(f[h["continent"]])),
		}
		switch {
		case utf8.RuneCountInString(row.Code) != 2:
			return reject(KindInvalidRow, "country code %q is not 2 characters", row.Code)
		case row.Name == "":
			return reject(KindInvalidRow, "country %s has no name", row.Code)
		case !continents[row.Continent]:
			return reject(KindInvalidRow, "country %s: unknown continent %q", row.Code, row.Continent)
		case seen[row.Code]:
			return reject(KindInvalidRow, "duplicate country code %s", row.Code)
		}
		seen[row.Code] = true
		out = append(out, row)
		return nil
	})
	c.loaded[PathCountries] = len(out)
	return out, err
}

// typeRank orders airport types for the duplicate-IATA tie-break
// (lower wins). Types not in the map are dropped.
var typeRank = map[string]int{"large_airport": 0, "medium_airport": 1, "small_airport": 2, "seaplane_base": 3}

// parseAirports cleans airports.csv. countries is the set of loaded codes.
// Duplicate IATA codes are resolved afterwards by dedupeAirportIATA.
func parseAirports(r io.Reader, countries map[string]bool, c *collector) ([]airport, error) {
	rr := newRecordReader(r, true, false)
	h, err := readHeader(rr, "id", "ident", "type", "name", "latitude_deg", "longitude_deg",
		"elevation_ft", "iso_country", "iso_region", "municipality", "scheduled_service",
		"icao_code", "iata_code")
	if err != nil {
		return nil, &FileError{Source: PathAirports, Err: err}
	}
	var out []airport
	seenID := map[int64]bool{}
	seenIdent := map[string]bool{}
	err = c.eachRecord(PathAirports, rr, func(raw string, f []string) error {
		if err := h.checkLen(f); err != nil {
			return err
		}
		col := func(name string) string { return strings.TrimSpace(f[h[name]]) }

		typ := col("type")
		if _, keep := typeRank[typ]; !keep {
			return nil // heliport, closed, balloonport: silently dropped
		}
		a, err := cleanAirport(col, countries)
		if err != nil {
			return err
		}
		if seenID[a.ID] {
			return reject(KindInvalidRow, "duplicate airport id %d", a.ID)
		}
		if seenIdent[a.Ident] {
			return reject(KindInvalidRow, "duplicate airport ident %s", a.Ident)
		}
		seenID[a.ID], seenIdent[a.Ident] = true, true
		a.raw = raw
		out = append(out, a)
		return nil
	})
	c.loaded[PathAirports] = len(out)
	return out, err
}

// cleanAirport applies the per-row airport rules. col reads a trimmed column.
func cleanAirport(col func(string) string, countries map[string]bool) (airport, error) {
	id, err := strconv.ParseInt(col("id"), 10, 64)
	if err != nil {
		return airport{}, reject(KindInvalidRow, "id %q is not an integer", col("id"))
	}
	a := airport{
		ID:               id,
		Ident:            col("ident"),
		Name:             col("name"),
		Type:             col("type"),
		IATA:             code(col("iata_code"), 3),
		ICAO:             code(col("icao_code"), 4),
		Municipality:     nullIfEmpty(col("municipality")),
		RegionCode:       nullIfEmpty(col("iso_region")),
		CountryCode:      strings.ToUpper(col("iso_country")),
		ScheduledService: col("scheduled_service") == "yes",
	}
	if a.Ident == "" {
		return airport{}, reject(KindInvalidRow, "airport %d has no ident", id)
	}
	if !countries[a.CountryCode] {
		return airport{}, reject(KindUnknownCountry, "airport %s: unknown country %q", a.Ident, a.CountryCode)
	}
	if a.Lat, a.Lon, err = location(col("latitude_deg"), col("longitude_deg")); err != nil {
		return airport{}, err
	}
	if e := col("elevation_ft"); e != "" {
		v, err := strconv.ParseInt(e, 10, 32)
		if err != nil {
			return airport{}, reject(KindInvalidRow, "airport %s: elevation %q is not an integer", a.Ident, e)
		}
		v32 := int32(v)
		a.ElevationFt = &v32
	}
	return a, nil
}

// location parses a latitude/longitude pair.
// Missing or out of range -> invalid_location; not a number -> invalid_row.
func location(latS, lonS string) (lat, lon float64, err error) {
	if latS == "" || lonS == "" {
		return 0, 0, reject(KindInvalidLocation, "missing coordinate (lat %q, lon %q)", latS, lonS)
	}
	lat, err1 := strconv.ParseFloat(latS, 64)
	lon, err2 := strconv.ParseFloat(lonS, 64)
	if err1 != nil || err2 != nil {
		return 0, 0, reject(KindInvalidRow, "coordinates (%q, %q) are not numbers", latS, lonS)
	}
	// The negated comparisons also catch NaN.
	if !(lat >= -90 && lat <= 90) || !(lon >= -180 && lon <= 180) {
		return 0, 0, reject(KindInvalidLocation, "coordinates out of range (lat %v, lon %v)", lat, lon)
	}
	return lat, lon, nil
}

// dedupeAirportIATA leaves each IATA code on one airport. The winner has
// scheduled service, then the better type, then the lowest id. The losers
// keep their row with IATA = NULL and get a duplicate_iata issue.
func dedupeAirportIATA(airports []airport, c *collector) {
	winner := map[string]int{} // IATA -> index of current winner
	for i := range airports {
		a := &airports[i]
		if a.IATA == nil {
			continue
		}
		w, ok := winner[*a.IATA]
		if !ok {
			winner[*a.IATA] = i
			continue
		}
		if betterIATAClaim(a, &airports[w]) {
			winner[*a.IATA] = i
		}
	}
	for i := range airports {
		a := &airports[i]
		if a.IATA == nil {
			continue
		}
		if w := winner[*a.IATA]; w != i {
			c.note(PathAirports, a.raw, KindDuplicateIATA,
				fmt.Sprintf("airport %s: IATA %s kept by airport %s", a.Ident, *a.IATA, airports[w].Ident))
			a.IATA = nil
		}
	}
}

func betterIATAClaim(a, b *airport) bool {
	if a.ScheduledService != b.ScheduledService {
		return a.ScheduledService
	}
	if ra, rb := typeRank[a.Type], typeRank[b.Type]; ra != rb {
		return ra < rb
	}
	return a.ID < b.ID
}

// ---- OpenFlights ---------------------------------------------------------

// ofNull is the OpenFlights null marker.
const ofNull = `\N`

func openFlightsReader(r io.Reader) *recordReader { return newRecordReader(r, false, true) }

func checkCols(f []string, n int) error {
	if len(f) != n {
		return reject(KindInvalidRow, "expected %d columns, got %d", n, len(f))
	}
	return nil
}

// parseCountryMap reads countries.dat into a lower-cased name -> ISO code map.
// Rows without an ISO code still count as loaded but add no mapping.
func parseCountryMap(r io.Reader, c *collector) (map[string]string, error) {
	m := map[string]string{}
	err := c.eachRecord(PathCountryMap, openFlightsReader(r), func(_ string, f []string) error {
		if err := checkCols(f, 3); err != nil {
			return err
		}
		c.loaded[PathCountryMap]++
		name := countryKey(f[0])
		iso := strings.ToUpper(strings.TrimSpace(f[1]))
		if name == "" || iso == "" || iso == ofNull {
			return nil
		}
		if _, dup := m[name]; !dup {
			m[name] = iso
		}
		return nil
	})
	return m, err
}

func countryKey(name string) string { return strings.ToLower(strings.TrimSpace(name)) }

func parsePlanes(r io.Reader, c *collector) ([]aircraftType, error) {
	var out []aircraftType
	seen := map[string]bool{}
	err := c.eachRecord(PathPlanes, openFlightsReader(r), func(raw string, f []string) error {
		if err := checkCols(f, 3); err != nil {
			return err
		}
		p := aircraftType{
			IATA: code(ofValue(f[1]), 3),
			ICAO: code(ofValue(f[2]), 4),
		}
		name := ofValue(f[0])
		if name == "" {
			return reject(KindInvalidRow, "aircraft type has no name")
		}
		p.Name = name
		if p.IATA != nil {
			if seen[*p.IATA] {
				c.note(PathPlanes, raw, KindDuplicateAircraftIATA,
					fmt.Sprintf("aircraft %q: IATA %s already used by an earlier row", p.Name, *p.IATA))
				p.IATA = nil
			} else {
				seen[*p.IATA] = true
			}
		}
		out = append(out, p)
		return nil
	})
	c.loaded[PathPlanes] = len(out)
	return out, err
}

// parseAirlines cleans airlines.dat. countryMap is from countries.dat and
// countries is the set of loaded ISO codes.
func parseAirlines(r io.Reader, countryMap map[string]string, countries map[string]bool, c *collector) ([]airline, error) {
	var out []airline
	seen := map[int64]bool{}
	err := c.eachRecord(PathAirlines, openFlightsReader(r), func(raw string, f []string) error {
		if err := checkCols(f, 8); err != nil {
			return err
		}
		id, err := strconv.ParseInt(strings.TrimSpace(f[0]), 10, 64)
		if err != nil {
			return reject(KindInvalidRow, "airline id %q is not an integer", f[0])
		}
		if id <= 0 {
			return nil // OpenFlights' "Unknown" placeholder: skipped, not an issue
		}
		if seen[id] {
			return reject(KindInvalidRow, "duplicate airline id %d", id)
		}
		name := ofValue(f[1])
		if name == "" {
			return reject(KindInvalidRow, "airline %d has no name", id)
		}
		a := airline{
			ID:       id,
			Name:     name,
			Alias:    airlineText(f[2]),
			IATA:     airlineCode(f[3], 2),
			ICAO:     airlineCode(f[4], 3),
			Callsign: airlineText(f[5]),
			Active:   strings.TrimSpace(f[7]) == "Y",
		}
		countryName := ofValue(f[6])
		if iso, ok := countryMap[countryKey(countryName)]; ok && countries[iso] {
			a.CountryCode = &iso
		} else {
			c.note(PathAirlines, raw, KindUnmappedCountry,
				fmt.Sprintf("airline %d: country %q not mapped to a known ISO code", id, countryName))
		}
		seen[id] = true
		out = append(out, a)
		return nil
	})
	c.loaded[PathAirlines] = len(out)
	return out, err
}

// routeIndex holds the lookups needed to match routes.
type routeIndex struct {
	airlineByID   map[int64]bool
	airlineByIATA map[string][]int64
	airlineByICAO map[string][]int64
	airportByIATA map[string][]int64
	airportByICAO map[string][]int64
}

func newRouteIndex(airlines []airline, airports []airport) *routeIndex {
	ix := &routeIndex{
		airlineByID:   map[int64]bool{},
		airlineByIATA: map[string][]int64{},
		airlineByICAO: map[string][]int64{},
		airportByIATA: map[string][]int64{},
		airportByICAO: map[string][]int64{},
	}
	for _, a := range airlines {
		ix.airlineByID[a.ID] = true
		if a.IATA != nil {
			ix.airlineByIATA[*a.IATA] = append(ix.airlineByIATA[*a.IATA], a.ID)
		}
		if a.ICAO != nil {
			ix.airlineByICAO[*a.ICAO] = append(ix.airlineByICAO[*a.ICAO], a.ID)
		}
	}
	for _, a := range airports {
		if a.IATA != nil {
			ix.airportByIATA[*a.IATA] = append(ix.airportByIATA[*a.IATA], a.ID)
		}
		if a.ICAO != nil {
			ix.airportByICAO[*a.ICAO] = append(ix.airportByICAO[*a.ICAO], a.ID)
		}
	}
	return ix
}

// one returns the only element of ids.
func one(ids []int64) (int64, bool) {
	if len(ids) != 1 {
		return 0, false
	}
	return ids[0], true
}

func (ix *routeIndex) airline(code, idText string) (int64, bool) {
	if idText != ofNull {
		if id, err := strconv.ParseInt(idText, 10, 64); err == nil && ix.airlineByID[id] {
			return id, true
		}
	}
	code = strings.ToUpper(code)
	switch utf8.RuneCountInString(code) {
	case 2:
		return one(ix.airlineByIATA[code])
	case 3:
		return one(ix.airlineByICAO[code])
	}
	return 0, false
}

func (ix *routeIndex) airport(code string) (int64, bool) {
	code = strings.ToUpper(code)
	switch utf8.RuneCountInString(code) {
	case 3:
		return one(ix.airportByIATA[code])
	case 4:
		return one(ix.airportByICAO[code])
	}
	return 0, false
}

func parseRoutes(r io.Reader, ix *routeIndex, c *collector) ([]route, error) {
	var out []route
	type key struct{ airline, src, dst int64 }
	seen := map[key]bool{}
	err := c.eachRecord(PathRoutes, openFlightsReader(r), func(_ string, f []string) error {
		if err := checkCols(f, 9); err != nil {
			return err
		}
		for i := range f {
			f[i] = strings.TrimSpace(f[i])
		}
		airlineCode, airlineID, srcCode, dstCode := f[0], f[1], f[2], f[4]
		stops, err := strconv.ParseInt(f[7], 10, 16)
		if err != nil || stops < 0 {
			return reject(KindInvalidRow, "stops %q is not an integer >= 0", f[7])
		}
		if airlineID != ofNull {
			if _, err := strconv.ParseInt(airlineID, 10, 64); err != nil {
				return reject(KindInvalidRow, "airline id %q is not an integer", airlineID)
			}
		}

		al, ok := ix.airline(airlineCode, airlineID)
		if !ok {
			return reject(KindUnmatchedAirline, "airline code %s (id %s) not matched", airlineCode, airlineID)
		}
		src, srcOK := ix.airport(srcCode)
		dst, dstOK := ix.airport(dstCode)
		switch {
		case !srcOK && !dstOK:
			return reject(KindUnmatchedAirport, "source %s and destination %s not matched", srcCode, dstCode)
		case !srcOK:
			return reject(KindUnmatchedAirport, "source %s not matched", srcCode)
		case !dstOK:
			return reject(KindUnmatchedAirport, "destination %s not matched", dstCode)
		case src == dst:
			return reject(KindSameAirport, "%s and %s are the same airport", srcCode, dstCode)
		}
		k := key{al, src, dst}
		if seen[k] {
			return reject(KindDuplicateRoute, "route %s-%s for airline %d already loaded", srcCode, dstCode, al)
		}
		seen[k] = true

		equipment := []string{}
		if f[8] != ofNull {
			equipment = strings.Fields(f[8])
		}
		out = append(out, route{
			AirlineID: al, SrcID: src, DstID: dst,
			Codeshare: f[6] == "Y",
			Stops:     int16(stops),
			Equipment: equipment,
		})
		return nil
	})
	c.loaded[PathRoutes] = len(out)
	return out, err
}

// ---- small value helpers -------------------------------------------------

// ofValue trims an OpenFlights field; the \N marker becomes "".
func ofValue(s string) string {
	s = strings.TrimSpace(s)
	if s == ofNull {
		return ""
	}
	return s
}

// airlineText applies the airline placeholder rule: \N, "", "-" and "N/A"
// become NULL.
func airlineText(s string) *string {
	switch s = strings.TrimSpace(s); s {
	case ofNull, "", "-", "N/A":
		return nil
	}
	return &s
}

// airlineCode is airlineText plus uppercasing and an exact length check.
func airlineCode(s string, n int) *string {
	v := airlineText(s)
	if v == nil {
		return nil
	}
	up := strings.ToUpper(*v)
	if utf8.RuneCountInString(up) != n {
		return nil
	}
	return &up
}

// code uppercases a code column. Empty -> NULL. A value longer than the
// char(n) column can't be stored, so it becomes NULL too.
func code(s string, n int) *string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if s == "" || utf8.RuneCountInString(s) > n {
		return nil
	}
	return &s
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
