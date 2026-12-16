package httpapi

import (
	"errors"
	"net/url"
	"strings"
	"testing"
)

func query(t *testing.T, raw string) url.Values {
	t.Helper()
	v, err := url.ParseQuery(raw)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// wantParamErr checks that err is a *paramError for the named parameter.
func wantParamErr(t *testing.T, err error, name string) {
	t.Helper()
	var pe *paramError
	if !errors.As(err, &pe) || pe.name != name {
		t.Errorf("err = %v, want a paramError for %q", err, name)
	}
}

func TestParseLimit(t *testing.T) {
	tests := []struct {
		raw     string
		want    int
		wantErr bool
	}{
		{"", 50, false},
		{"limit=1", 1, false},
		{"limit=200", 200, false},
		{"limit=0", 0, true},
		{"limit=201", 0, true},
		{"limit=-3", 0, true},
		{"limit=abc", 0, true},
		{"limit=", 0, true},
		{"limit=1.5", 0, true},
		{"limit=7&limit=9", 7, false}, // first value wins
	}
	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			got, err := parseLimit(query(t, tt.raw), 50, 200)
			if tt.wantErr {
				wantParamErr(t, err, "limit")
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("got %d, %v; want %d", got, err, tt.want)
			}
		})
	}
}

func TestParseQuery(t *testing.T) {
	tests := []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{"", "", false},
		{"q=tlv", "tlv", false},
		{"q=%20%20ben%20gurion%20", "ben gurion", false},
		{"q=" + strings.Repeat("x", 100), strings.Repeat("x", 100), false},
		{"q=" + strings.Repeat("é", 100), strings.Repeat("é", 100), false}, // runes, not bytes
		{"q=" + strings.Repeat("x", 101), "", true},
		{"q=", "", true},
		{"q=%20%20", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			got, err := parseQuery(query(t, tt.raw))
			if tt.wantErr {
				wantParamErr(t, err, "q")
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("got %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestParseCountry(t *testing.T) {
	for raw, wantErr := range map[string]bool{
		"": false, "country=IL": false, "country=GB": false,
		"country=il": true, "country=isr": true, "country=I": true, "country=": true, "country=I1": true,
	} {
		t.Run(raw, func(t *testing.T) {
			_, err := parseCountry(query(t, raw))
			if wantErr {
				wantParamErr(t, err, "country")
			} else if err != nil {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestParseTypes(t *testing.T) {
	tests := []struct {
		raw     string
		want    int
		wantErr bool
	}{
		{"", 0, false},
		{"type=large_airport", 1, false},
		{"type=large_airport&type=seaplane_base", 2, false},
		{"type=heliport", 0, true},
		{"type=large_airport&type=closed", 0, true},
		{"type=", 0, true},
		{"type=LARGE_AIRPORT", 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			got, err := parseTypes(query(t, tt.raw))
			if tt.wantErr {
				wantParamErr(t, err, "type")
				return
			}
			if err != nil || len(got) != tt.want {
				t.Errorf("got %v, %v; want %d types", got, err, tt.want)
			}
		})
	}
}

func TestParseBool(t *testing.T) {
	tests := []struct {
		raw     string
		want    *bool
		wantErr bool
	}{
		{"", nil, false},
		{"active=true", ptr(true), false},
		{"active=false", ptr(false), false},
		{"active=1", nil, true},
		{"active=TRUE", nil, true},
		{"active=yes", nil, true},
		{"active=", nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			got, err := parseBool(query(t, tt.raw), "active")
			if tt.wantErr {
				wantParamErr(t, err, "active")
				return
			}
			if err != nil || (got == nil) != (tt.want == nil) || (got != nil && *got != *tt.want) {
				t.Errorf("got %v, %v; want %v", got, err, tt.want)
			}
		})
	}
}

func TestParseFloat(t *testing.T) {
	tests := []struct {
		name     string
		raw      string
		required bool
		loExcl   bool
		want     float64
		wantErr  bool
	}{
		{"absent optional gives default", "", false, true, 100, false},
		{"absent required", "", true, false, 0, true},
		{"in range", "x=32.5", true, false, 32.5, false},
		{"lower bound inclusive", "x=-90", true, false, -90, false},
		{"upper bound inclusive", "x=90", true, false, 90, false},
		{"below", "x=-90.0001", true, false, 0, true},
		{"above", "x=91", true, false, 0, true},
		{"exclusive lower bound", "x=-90", false, true, 0, true},
		{"not a number", "x=abc", true, false, 0, true},
		{"NaN", "x=NaN", true, false, 0, true},
		{"Inf", "x=Inf", true, false, 0, true},
		{"empty", "x=", true, false, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseFloat(query(t, tt.raw), "x", tt.required, 100, -90, 90, tt.loExcl)
			if tt.wantErr {
				wantParamErr(t, err, "x")
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("got %v, %v; want %v", got, err, tt.want)
			}
		})
	}
}

func TestParseDirection(t *testing.T) {
	tests := []struct {
		raw         string
		wantInbound bool
		wantErr     bool
	}{
		{"", false, false},
		{"direction=out", false, false},
		{"direction=in", true, false},
		{"direction=sideways", false, true},
		{"direction=IN", false, true},
		{"direction=", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			got, err := parseDirection(query(t, tt.raw))
			if tt.wantErr {
				wantParamErr(t, err, "direction")
				return
			}
			if err != nil || got != tt.wantInbound {
				t.Errorf("got %v, %v", got, err)
			}
		})
	}
}

func TestParseAirlineID(t *testing.T) {
	tests := []struct {
		in      string
		want    int64
		wantErr bool
	}{
		{"1", 1, false},
		{"9223372036854775807", 9223372036854775807, false},
		{"0", 0, true},
		{"-1", 0, true},
		{"abc", 0, true},
		{"1.0", 0, true},
		{"9223372036854775808", 0, true}, // overflows int64
		{"", 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := parseAirlineID(tt.in)
			if tt.wantErr {
				wantParamErr(t, err, "id")
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("got %d, %v; want %d", got, err, tt.want)
			}
		})
	}
}

func TestValidAirportCode(t *testing.T) {
	for code, want := range map[string]bool{
		"TLV": true, "tlv": true, "LLBG": true, "US-0001": true, "ABCDEFGHIJ": true,
		"AB": false, "ABCDEFGHIJK": false, "a b": false, "TL_V": false, "": false, "ÄBC": false,
	} {
		if got := validAirportCode(code); got != want {
			t.Errorf("validAirportCode(%q) = %v, want %v", code, got, want)
		}
	}
}

func ptr[T any](v T) *T { return &v }
