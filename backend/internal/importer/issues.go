package importer

import "fmt"

// Issue kinds written to import_issues.kind.
const (
	KindInvalidRow            = "invalid_row"
	KindUnknownCountry        = "unknown_country"
	KindInvalidLocation       = "invalid_location"
	KindDuplicateIATA         = "duplicate_iata"
	KindDuplicateAircraftIATA = "duplicate_aircraft_iata"
	KindUnmappedCountry       = "unmapped_country"
	KindUnmatchedAirline      = "unmatched_airline"
	KindUnmatchedAirport      = "unmatched_airport"
	KindSameAirport           = "same_airport"
	KindDuplicateRoute        = "duplicate_route"
)

// Issue is one row of import_issues before it gets a run id.
type Issue struct {
	Source string // which file the row came from
	Kind   string
	Detail string
	Raw    string // the raw input line; "" is stored as NULL
}

// RowError means "this row is rejected", as opposed to an error that should
// stop the whole import (an unreadable file, a database failure).
//
// Row parsers return it like any other error; the caller tells the two apart
// with errors.As and logs a RowError as an issue instead of aborting.
type RowError struct {
	Kind   string
	Detail string
}

func (e *RowError) Error() string { return e.Kind + ": " + e.Detail }

// reject builds a *RowError with a formatted detail.
func reject(kind, format string, args ...any) *RowError {
	return &RowError{Kind: kind, Detail: fmt.Sprintf(format, args...)}
}

// FileError wraps a fatal error with the source file it concerns.
// Unwrap lets errors.Is / errors.As see through it, e.g.
// errors.Is(err, fs.ErrNotExist) for a missing file.
type FileError struct {
	Source string
	Err    error
}

func (e *FileError) Error() string { return e.Source + ": " + e.Err.Error() }
func (e *FileError) Unwrap() error { return e.Err }
