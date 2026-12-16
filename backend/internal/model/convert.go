package model

import (
	"math"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
)

// Helpers that turn database values into response values. They live here so
// every service converts the same way.

// Text turns a nullable database text into a nullable JSON string.
// pgtype.Text is {String string; Valid bool}: Valid=false means SQL NULL.
func Text(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	return &t.String
}

// Int4 turns a nullable database integer into a nullable JSON number.
func Int4(i pgtype.Int4) *int32 {
	if !i.Valid {
		return nil
	}
	return &i.Int32
}

// Strings returns s, or an empty slice if s is nil, so JSON gets [] not null.
func Strings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// Coord rounds a coordinate to 6 decimals (about 0.1 m).
func Coord(v float64) float64 { return math.Round(v*1e6) / 1e6 }

// Km rounds a distance to 1 decimal.
func Km(v float64) float64 { return math.Round(v*10) / 10 }

// SummaryFields are the columns every airport-summary query selects.
type SummaryFields struct {
	Ident        string
	IATA         pgtype.Text
	Name         string
	Type         string
	Municipality pgtype.Text
	CountryCode  string
	Lat, Lon     float64
}

// Summary builds an AirportSummary from database columns.
func (f SummaryFields) Summary() AirportSummary {
	return AirportSummary{
		Ident:        f.Ident,
		IATA:         Text(f.IATA),
		Name:         f.Name,
		Type:         f.Type,
		Municipality: Text(f.Municipality),
		CountryCode:  f.CountryCode,
		Location:     Location{Lat: Coord(f.Lat), Lon: Coord(f.Lon)},
	}
}

// OptText is the query parameter for an optional text filter: "" means
// "no filter" and becomes SQL NULL.
func OptText(s string) pgtype.Text { return pgtype.Text{String: s, Valid: s != ""} }

// OptBool is the query parameter for an optional boolean filter.
func OptBool(b *bool) pgtype.Bool {
	if b == nil {
		return pgtype.Bool{}
	}
	return pgtype.Bool{Bool: *b, Valid: true}
}

// ContainsPattern builds an ILIKE pattern matching q anywhere, with LIKE's
// wildcards (% and _) and its escape character (\) taken literally.
func ContainsPattern(q string) string {
	return "%" + likeEscaper.Replace(q) + "%"
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// Paginate turns the limit+1 rows of a keyset query into a page: at most
// limit items, plus a cursor built from the last item when the extra row
// shows that more exist. Generic over the row type R and item type T.
func Paginate[R, T any](rows []R, limit int, item func(R) T, key func(R) string) Page[T] {
	page := Page[T]{Items: make([]T, 0, min(len(rows), limit))}
	for i, r := range rows {
		if i == limit {
			next := key(rows[limit-1])
			page.NextCursor = &next
			break
		}
		page.Items = append(page.Items, item(r))
	}
	return page
}
