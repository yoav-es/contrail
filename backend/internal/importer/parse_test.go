package importer

import (
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

func ptr[T any](v T) *T { return &v }

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

// kinds returns the issue kinds in order, for compact assertions.
func kinds(c *collector) []string {
	out := []string{}
	for _, is := range c.issues {
		out = append(out, is.Kind)
	}
	return out
}

func TestRecordReader(t *testing.T) {
	tests := []struct {
		name      string
		in        string
		multiLine bool
		lazy      bool
		wantRaw   []string
		wantRows  [][]string
		wantErrs  int // rows that come back as *RowError
	}{
		{
			name:     "lf crlf and missing final newline",
			in:       "a,b\r\nc,d\ne,f",
			wantRaw:  []string{"a,b", "c,d", "e,f"},
			wantRows: [][]string{{"a", "b"}, {"c", "d"}, {"e", "f"}},
		},
		{
			name:     "blank lines skipped",
			in:       "a\n\n  \nb\n",
			wantRaw:  []string{"a", "b"},
			wantRows: [][]string{{"a"}, {"b"}},
		},
		{
			name:     "bom stripped",
			in:       "\uFEFFa,b\n",
			wantRaw:  []string{"a,b"},
			wantRows: [][]string{{"a", "b"}},
		},
		{
			name:      "quoted newline joins lines",
			in:        "1,\"x\ny\",2\n3,z,4\n",
			multiLine: true,
			wantRaw:   []string{"1,\"x\ny\",2", "3,z,4"},
			wantRows:  [][]string{{"1", "x\ny", "2"}, {"3", "z", "4"}},
		},
		{
			name:     "openflights null marker kept as text",
			in:       `1,\N,"x"` + "\n",
			lazy:     true,
			wantRaw:  []string{`1,\N,"x"`},
			wantRows: [][]string{{"1", `\N`, "x"}},
		},
		{
			name:     "lazy quotes accept backslash quote",
			in:       `1,"a \"b\" c",2` + "\n",
			lazy:     true,
			wantRaw:  []string{`1,"a \"b\" c",2`},
			wantRows: [][]string{{"1", `a \"b\" c`, "2"}},
		},
		{
			name:     "strict bad quote is a row error, reading continues",
			in:       "a,\"b\"x\nc,d\n",
			wantRaw:  []string{"a,\"b\"x", "c,d"},
			wantRows: [][]string{nil, {"c", "d"}},
			wantErrs: 1,
		},
		{
			name:     "invalid utf8 and nul sanitized",
			in:       "a\xff,b\x00c\n",
			wantRaw:  []string{"a�,bc"},
			wantRows: [][]string{{"a�", "bc"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rr := newRecordReader(strings.NewReader(tt.in), tt.multiLine, tt.lazy)
			var raws []string
			var rows [][]string
			errs := 0
			for {
				raw, f, err := rr.next()
				if errors.Is(err, io.EOF) {
					break
				}
				var re *RowError
				if errors.As(err, &re) {
					errs++
				} else if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				raws = append(raws, raw)
				rows = append(rows, f)
			}
			if !reflect.DeepEqual(raws, tt.wantRaw) {
				t.Errorf("raw = %q, want %q", raws, tt.wantRaw)
			}
			if !reflect.DeepEqual(rows, tt.wantRows) {
				t.Errorf("rows = %q, want %q", rows, tt.wantRows)
			}
			if errs != tt.wantErrs {
				t.Errorf("row errors = %d, want %d", errs, tt.wantErrs)
			}
		})
	}
}

func TestValueHelpers(t *testing.T) {
	tests := []struct {
		name string
		got  *string
		want *string
	}{
		{"airlineText null marker", airlineText(`\N`), nil},
		{"airlineText empty", airlineText(""), nil},
		{"airlineText dash", airlineText("-"), nil},
		{"airlineText N/A", airlineText("N/A"), nil},
		{"airlineText trimmed", airlineText(" ELAL "), ptr("ELAL")},
		{"airlineCode upper", airlineCode("ly", 2), ptr("LY")},
		{"airlineCode trimmed", airlineCode(" ely ", 3), ptr("ELY")},
		{"airlineCode wrong length", airlineCode("ABC", 2), nil},
		{"airlineCode placeholder", airlineCode("N/A", 3), nil},
		{"code empty", code("", 3), nil},
		{"code upper", code("tlv", 3), ptr("TLV")},
		{"code too long", code("ABCD", 3), nil},
		{"nullIfEmpty empty", nullIfEmpty(""), nil},
		{"nullIfEmpty value", nullIfEmpty("x"), ptr("x")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if deref(tt.got) != deref(tt.want) {
				t.Errorf("got %s, want %s", deref(tt.got), deref(tt.want))
			}
		})
	}
}

func TestLocation(t *testing.T) {
	tests := []struct {
		lat, lon string
		wantKind string // "" = valid
	}{
		{"32.01", "34.88", ""},
		{"-90", "180", ""},
		{"", "34.88", KindInvalidLocation},
		{"32.01", "", KindInvalidLocation},
		{"90.1", "0", KindInvalidLocation},
		{"0", "-180.5", KindInvalidLocation},
		{"NaN", "0", KindInvalidLocation},
		{"+Inf", "0", KindInvalidLocation},
		{"abc", "0", KindInvalidRow},
	}
	for _, tt := range tests {
		t.Run(tt.lat+","+tt.lon, func(t *testing.T) {
			_, _, err := location(tt.lat, tt.lon)
			got := ""
			var re *RowError
			if errors.As(err, &re) {
				got = re.Kind
			}
			if got != tt.wantKind {
				t.Errorf("kind = %q, want %q (err %v)", got, tt.wantKind, err)
			}
		})
	}
}

const airportsHeader = `"id","ident","type","name","latitude_deg","longitude_deg","elevation_ft","continent","iso_country","iso_region","municipality","scheduled_service","icao_code","iata_code","gps_code","local_code","home_link","wikipedia_link","keywords"` + "\n"

func TestParseAirports(t *testing.T) {
	countries := map[string]bool{"IL": true}
	tests := []struct {
		name       string
		row        string
		wantLoaded int
		wantKinds  []string
	}{
		{"kept", `1,"LLBG","large_airport","Ben Gurion",32.0,34.8,135,"AS","IL","IL-M","Tel Aviv","yes","LLBG","TLV",,,,,`, 1, []string{}},
		{"heliport dropped silently", `2,"XH","heliport","H",32.0,34.8,1,"AS","IL","IL-M",,"no",,,,,,,`, 0, []string{}},
		{"closed dropped silently", `3,"XC","closed","C",32.0,34.8,1,"AS","IL","IL-M",,"no",,,,,,,`, 0, []string{}},
		{"seaplane kept", `4,"XS","seaplane_base","S",32.0,34.8,,"AS","IL","IL-M",,"no",,,,,,,`, 1, []string{}},
		{"unknown country", `5,"XU","small_airport","U",32.0,34.8,1,"AS","ZZ","ZZ-1",,"no",,,,,,,`, 0, []string{KindUnknownCountry}},
		{"bad latitude", `6,"XL","small_airport","L",91,34.8,1,"AS","IL","IL-M",,"no",,,,,,,`, 0, []string{KindInvalidLocation}},
		{"missing longitude", `7,"XM","small_airport","M",32,,1,"AS","IL","IL-M",,"no",,,,,,,`, 0, []string{KindInvalidLocation}},
		{"bad id", `x,"XI","small_airport","I",32,34,1,"AS","IL","IL-M",,"no",,,,,,,`, 0, []string{KindInvalidRow}},
		{"bad elevation", `8,"XE","small_airport","E",32,34,high,"AS","IL","IL-M",,"no",,,,,,,`, 0, []string{KindInvalidRow}},
		{"wrong column count", `9,"XW","small_airport"`, 0, []string{KindInvalidRow}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newCollector()
			got, err := parseAirports(strings.NewReader(airportsHeader+tt.row+"\n"), countries, c)
			if err != nil {
				t.Fatalf("parseAirports: %v", err)
			}
			if len(got) != tt.wantLoaded {
				t.Errorf("loaded %d, want %d", len(got), tt.wantLoaded)
			}
			if !reflect.DeepEqual(kinds(c), tt.wantKinds) {
				t.Errorf("issues %v, want %v", kinds(c), tt.wantKinds)
			}
			if c.rejected[PathAirports] != len(tt.wantKinds) {
				t.Errorf("rejected %d, want %d", c.rejected[PathAirports], len(tt.wantKinds))
			}
		})
	}
}

func TestParseAirportsFields(t *testing.T) {
	row := `1,"LLBG","large_airport","Ben Gurion",32.5,34.8,135,"AS","il","",,"no","llbg","tlv",,,,,` + "\n"
	c := newCollector()
	got, err := parseAirports(strings.NewReader(airportsHeader+row), map[string]bool{"IL": true}, c)
	if err != nil || len(got) != 1 {
		t.Fatalf("got %v, %v", got, err)
	}
	a := got[0]
	if deref(a.IATA) != "TLV" || deref(a.ICAO) != "LLBG" || a.CountryCode != "IL" {
		t.Errorf("codes not uppercased: %s %s %s", deref(a.IATA), deref(a.ICAO), a.CountryCode)
	}
	if a.Municipality != nil || a.RegionCode != nil {
		t.Errorf("empty municipality/region should be NULL")
	}
	if a.ScheduledService || a.Lat != 32.5 || a.Lon != 34.8 || *a.ElevationFt != 135 {
		t.Errorf("fields: %+v", a)
	}
}

func TestParseAirportsMissingColumn(t *testing.T) {
	_, err := parseAirports(strings.NewReader(`"id","ident"`+"\n"), nil, newCollector())
	var fe *FileError
	if !errors.As(err, &fe) || fe.Source != PathAirports {
		t.Fatalf("want *FileError for %s, got %v", PathAirports, err)
	}
}

func TestDedupeAirportIATA(t *testing.T) {
	mk := func(id int64, typ string, sched bool) airport {
		return airport{ID: id, Ident: "A" + string(rune('0'+id)), Type: typ, ScheduledService: sched, IATA: ptr("AAA")}
	}
	tests := []struct {
		name     string
		airports []airport
		winner   int64
	}{
		{"scheduled beats type", []airport{mk(1, "large_airport", false), mk(2, "small_airport", true)}, 2},
		{"type rank breaks tie", []airport{mk(1, "seaplane_base", true), mk(2, "medium_airport", true)}, 2},
		{"large beats medium", []airport{mk(3, "medium_airport", false), mk(4, "large_airport", false)}, 4},
		{"lowest id last", []airport{mk(9, "small_airport", false), mk(5, "small_airport", false), mk(7, "small_airport", false)}, 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newCollector()
			dedupeAirportIATA(tt.airports, c)
			for _, a := range tt.airports {
				if (a.IATA != nil) != (a.ID == tt.winner) {
					t.Errorf("airport %d iata=%s, winner should be %d", a.ID, deref(a.IATA), tt.winner)
				}
			}
			if n := len(tt.airports) - 1; len(c.issues) != n || c.rejected[PathAirports] != 0 {
				t.Errorf("issues %v (rejected %d), want %d duplicate_iata and 0 rejected", kinds(c), c.rejected[PathAirports], n)
			}
		})
	}
}

func TestParsePlanes(t *testing.T) {
	in := `"Boeing 787-9","789","B789"
"Copy","789","B78X"
\N,"738","B738"
"Embraer",\N,""
"Too","few"
`
	c := newCollector()
	got, err := parsePlanes(strings.NewReader(in), c)
	if err != nil {
		t.Fatal(err)
	}
	want := []aircraftType{
		{Name: "Boeing 787-9", IATA: ptr("789"), ICAO: ptr("B789")},
		{Name: "Copy", IATA: nil, ICAO: ptr("B78X")},
		{Name: "Embraer"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if k := kinds(c); !reflect.DeepEqual(k, []string{KindDuplicateAircraftIATA, KindInvalidRow, KindInvalidRow}) {
		t.Errorf("issues %v", k)
	}
	if c.rejected[PathPlanes] != 2 || c.loaded[PathPlanes] != 3 {
		t.Errorf("loaded %d rejected %d", c.loaded[PathPlanes], c.rejected[PathPlanes])
	}
}

func TestParseAirlines(t *testing.T) {
	countryMap := map[string]string{"israel": "IL", "atlantis": "AT"}
	countries := map[string]bool{"IL": true}
	tests := []struct {
		name      string
		row       string
		want      *airline // nil = not loaded
		wantKinds []string
	}{
		{"normal", `1,"El Al",\N,"LY","ELY","ELAL","Israel","Y"`,
			&airline{ID: 1, Name: "El Al", IATA: ptr("LY"), ICAO: ptr("ELY"), Callsign: ptr("ELAL"), CountryCode: ptr("IL"), Active: true}, []string{}},
		{"placeholders and case-insensitive country", `2,"X Air","-","n/a","N/A",""," ISRAEL ","N"`,
			&airline{ID: 2, Name: "X Air", Alias: nil, IATA: nil, ICAO: nil, Callsign: nil, CountryCode: ptr("IL")}, []string{}},
		{"lowercase codes uppercased, lowercase y inactive", `3,"Y Air",\N,"ab","abc",\N,"Israel","y"`,
			&airline{ID: 3, Name: "Y Air", IATA: ptr("AB"), ICAO: ptr("ABC"), CountryCode: ptr("IL")}, []string{}},
		{"wrong code lengths become null", `4,"Z Air",\N,"ABC","AB",\N,"Israel","Y"`,
			&airline{ID: 4, Name: "Z Air", CountryCode: ptr("IL"), Active: true}, []string{}},
		{"mapped but unknown iso", `5,"A Air",\N,\N,\N,\N,"Atlantis","Y"`,
			&airline{ID: 5, Name: "A Air", Active: true}, []string{KindUnmappedCountry}},
		{"unknown country name", `6,"B Air",\N,\N,\N,\N,"Narnia","Y"`,
			&airline{ID: 6, Name: "B Air", Active: true}, []string{KindUnmappedCountry}},
		{"placeholder id skipped silently", `-1,"Unknown",\N,"-","N/A",\N,\N,"Y"`, nil, []string{}},
		{"zero id skipped silently", `0,"Zero",\N,"-","N/A",\N,\N,"Y"`, nil, []string{}},
		{"bad id", `x,"Bad",\N,"-","N/A",\N,\N,"Y"`, nil, []string{KindInvalidRow}},
		{"wrong column count", `7,"Short"`, nil, []string{KindInvalidRow}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newCollector()
			got, err := parseAirlines(strings.NewReader(tt.row+"\n"), countryMap, countries, c)
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case tt.want == nil && len(got) != 0:
				t.Errorf("want no airline, got %+v", got)
			case tt.want != nil && (len(got) != 1 || !reflect.DeepEqual(got[0], *tt.want)):
				t.Errorf("got %+v, want %+v", got, *tt.want)
			}
			if !reflect.DeepEqual(kinds(c), tt.wantKinds) {
				t.Errorf("issues %v, want %v", kinds(c), tt.wantKinds)
			}
		})
	}
}

func TestParseRoutes(t *testing.T) {
	airlines := []airline{
		{ID: 1, IATA: ptr("LY"), ICAO: ptr("ELY")},
		{ID: 4, IATA: ptr("DD"), ICAO: ptr("DU1")},
		{ID: 5, IATA: ptr("DD"), ICAO: ptr("DU2")},
	}
	airports := []airport{
		{ID: 10, IATA: ptr("TLV"), ICAO: ptr("LLBG")},
		{ID: 20, IATA: ptr("LHR"), ICAO: ptr("EGLL")},
		{ID: 30, ICAO: ptr("LLOV")},
	}
	tests := []struct {
		name     string
		rows     string
		want     []route
		wantKind []string
	}{
		{"match by id", "LY,1,TLV,1,LHR,2,,0,789 320",
			[]route{{1, 10, 20, false, 0, []string{"789", "320"}}}, []string{}},
		{"id not found falls back to iata code", "LY,999,TLV,1,LHR,2,Y,1,789",
			[]route{{1, 10, 20, true, 1, []string{"789"}}}, []string{}},
		{"icao airline and icao airport, null equipment", `DU2,\N,LLBG,1,LLOV,9,,0,\N`,
			[]route{{5, 10, 30, false, 0, []string{}}}, []string{}},
		{"empty equipment", "LY,1,TLV,1,LHR,2,,0,",
			[]route{{1, 10, 20, false, 0, []string{}}}, []string{}},
		{"ambiguous airline code", `DD,\N,TLV,1,LHR,2,,0,320`, nil, []string{KindUnmatchedAirline}},
		{"unknown airline", `ZZZ,\N,TLV,1,LHR,2,,0,320`, nil, []string{KindUnmatchedAirline}},
		{"unknown airport", "LY,1,TLV,1,XXX,2,,0,320", nil, []string{KindUnmatchedAirport}},
		{"5-char airport code", "LY,1,TLV,1,ABCDE,2,,0,320", nil, []string{KindUnmatchedAirport}},
		{"same airport via iata and icao", "LY,1,TLV,1,LLBG,1,,0,320", nil, []string{KindSameAirport}},
		{"duplicate route", "LY,1,TLV,1,LHR,2,,0,320\nELY,\\N,LLBG,1,EGLL,2,Y,0,789",
			[]route{{1, 10, 20, false, 0, []string{"320"}}}, []string{KindDuplicateRoute}},
		{"bad stops", "LY,1,TLV,1,LHR,2,,x,320", nil, []string{KindInvalidRow}},
		{"negative stops", "LY,1,TLV,1,LHR,2,,-1,320", nil, []string{KindInvalidRow}},
		{"bad airline id", "LY,abc,TLV,1,LHR,2,,0,320", nil, []string{KindInvalidRow}},
		{"wrong column count", "LY,1,TLV", nil, []string{KindInvalidRow}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newCollector()
			got, err := parseRoutes(strings.NewReader(tt.rows+"\n"), newRouteIndex(airlines, airports), c)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
			if !reflect.DeepEqual(kinds(c), tt.wantKind) {
				t.Errorf("issues %v, want %v", kinds(c), tt.wantKind)
			}
			if c.rejected[PathRoutes] != len(tt.wantKind) {
				t.Errorf("rejected %d, want %d", c.rejected[PathRoutes], len(tt.wantKind))
			}
		})
	}
}

func TestParseCountryMap(t *testing.T) {
	in := "\"Israel\",\"IL\",\"IS\"\n\" United Kingdom \",\"gb\",\"UK\"\n\"Nowhere\",\\N,\\N\n\"bad\"\n"
	c := newCollector()
	m, err := parseCountryMap(strings.NewReader(in), c)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"israel": "IL", "united kingdom": "GB"}
	if !reflect.DeepEqual(m, want) {
		t.Errorf("map %v, want %v", m, want)
	}
	if c.loaded[PathCountryMap] != 3 || c.rejected[PathCountryMap] != 1 {
		t.Errorf("loaded %d rejected %d", c.loaded[PathCountryMap], c.rejected[PathCountryMap])
	}
}

func TestParseCountries(t *testing.T) {
	in := `"id","code","name","continent","wikipedia_link","keywords"
1,"IL","Israel","AS","",""
2,"NA","Namibia","AF","",""
3,"XX","Bad","ZZ","",""
4,"IL","Israel again","AS","",""
5,"ABC","Long","EU","",""
`
	c := newCollector()
	got, err := parseCountries(strings.NewReader(in), c)
	if err != nil {
		t.Fatal(err)
	}
	want := []country{{"IL", "Israel", "AS"}, {"NA", "Namibia", "AF"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if c.rejected[PathCountries] != 3 {
		t.Errorf("rejected %d, want 3", c.rejected[PathCountries])
	}
}

func TestFileErrorUnwrap(t *testing.T) {
	err := &FileError{Source: PathRoutes, Err: io.ErrUnexpectedEOF}
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Error("errors.Is should see through FileError")
	}
	if !strings.Contains(err.Error(), PathRoutes) {
		t.Errorf("message %q lacks source", err.Error())
	}
}
