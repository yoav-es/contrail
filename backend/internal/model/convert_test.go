package model

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestRounding(t *testing.T) {
	tests := []struct {
		f    func(float64) float64
		in   float64
		want float64
	}{
		{Coord, 32.011399999999995, 32.0114},
		{Coord, -0.4619414, -0.461941},
		{Coord, 34.8867, 34.8867},
		{Km, 3593.0611, 3593.1},
		{Km, 253.94, 253.9},
		{Km, 0, 0},
	}
	for _, tt := range tests {
		if got := tt.f(tt.in); got != tt.want {
			t.Errorf("round(%v) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestContainsPattern(t *testing.T) {
	tests := map[string]string{
		"london":  "%london%",
		"50%":     `%50\%%`,
		"a_b":     `%a\_b%`,
		`back\sl`: `%back\\sl%`,
	}
	for in, want := range tests {
		if got := ContainsPattern(in); got != want {
			t.Errorf("ContainsPattern(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNullsAndEmptyListsInJSON(t *testing.T) {
	s := SummaryFields{Ident: "LLHZ", IATA: pgtype.Text{}, Municipality: pgtype.Text{String: "Herzliya", Valid: true}}.Summary()
	b, _ := json.Marshal(s)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if v, ok := m["iata"]; !ok || v != nil {
		t.Errorf("iata should be present and null: %s", b)
	}
	if m["municipality"] != "Herzliya" {
		t.Errorf("municipality: %s", b)
	}

	b, _ = json.Marshal(Route{Equipment: Strings(nil)})
	_ = json.Unmarshal(b, &m)
	if eq, ok := m["equipment"].([]any); !ok || len(eq) != 0 {
		t.Errorf("equipment should be []: %s", b)
	}
}

func TestPaginate(t *testing.T) {
	item := func(r int) int { return r }
	key := func(r int) string { return strconv.Itoa(r) }
	tests := []struct {
		name      string
		rows      []int
		limit     int
		wantItems int
		wantNext  string // "" means nil
	}{
		{"empty", nil, 3, 0, ""},
		{"fewer than limit", []int{1, 2}, 3, 2, ""},
		{"exactly limit", []int{1, 2, 3}, 3, 3, ""},
		{"one extra row", []int{1, 2, 3, 4}, 3, 3, "3"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := Paginate(tt.rows, tt.limit, item, key)
			if p.Items == nil || len(p.Items) != tt.wantItems {
				t.Errorf("items = %v", p.Items)
			}
			got := ""
			if p.NextCursor != nil {
				got = *p.NextCursor
			}
			if got != tt.wantNext {
				t.Errorf("next = %q, want %q", got, tt.wantNext)
			}
		})
	}
}
