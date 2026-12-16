package importer

import (
	"bufio"
	"encoding/csv"
	"errors"
	"io"
	"strings"
)

// recordReader streams CSV records from an io.Reader and keeps the raw text
// of each record, so a rejected row can be stored verbatim in raw_row.
//
// It reads one physical line at a time and hands that line to encoding/csv.
// Nothing is loaded into memory beyond the current record.
type recordReader struct {
	in *bufio.Reader

	// multiLine joins physical lines while a quoted field is still open
	// (RFC 4180 allows newlines inside quotes). Only safe for files that
	// quote strictly, like OurAirports. OpenFlights writes \" inside
	// fields, which would break the quote count, but it never spans lines.
	multiLine bool
	// lazyQuotes is passed to csv.Reader.LazyQuotes (OpenFlights).
	lazyQuotes bool

	line  int // physical line number of the last line read (1-based)
	start int // line number where the current record started

	// Reused for every record: csv.NewReader keeps a *bufio.Reader as is
	// when it's big enough, so parsing a line allocates almost nothing.
	sr strings.Reader
	br *bufio.Reader
}

func newRecordReader(r io.Reader, multiLine, lazyQuotes bool) *recordReader {
	rr := &recordReader{
		in:         bufio.NewReaderSize(r, 64*1024),
		multiLine:  multiLine,
		lazyQuotes: lazyQuotes,
	}
	rr.br = bufio.NewReader(&rr.sr)
	return rr
}

// next returns the next record and its raw text.
//   - io.EOF at the end of the input.
//   - A *RowError (invalid_row) when the line isn't valid CSV; raw is set
//     and reading can continue.
//   - Any other error is a read failure and is fatal.
func (r *recordReader) next() (raw string, fields []string, err error) {
	for {
		raw, err = r.readRecordText()
		if err != nil {
			return "", nil, err
		}
		if strings.TrimSpace(raw) == "" {
			continue // blank lines are skipped, as encoding/csv does
		}
		fields, perr := r.parse(raw)
		if perr != nil {
			return raw, nil, reject(KindInvalidRow, "line %d: %v", r.start, perr)
		}
		return raw, fields, nil
	}
}

// readRecordText reads one logical record (one or more physical lines)
// without the trailing newline. It returns io.EOF only when nothing is left.
func (r *recordReader) readRecordText() (string, error) {
	text, err := r.readLine()
	if err != nil {
		return "", err
	}
	r.start = r.line
	if r.line == 1 {
		text = strings.TrimPrefix(text, "\uFEFF") // UTF-8 byte order mark
	}
	for r.multiLine && strings.Count(text, `"`)%2 == 1 {
		more, err := r.readLine()
		if errors.Is(err, io.EOF) {
			break // unterminated quote: let csv report it
		}
		if err != nil {
			return "", err
		}
		text += "\n" + more
	}
	return sanitize(text), nil
}

// readLine reads one physical line without its line ending.
func (r *recordReader) readLine() (string, error) {
	s, err := r.in.ReadString('\n')
	// A last line without '\n' comes back together with io.EOF: keep it.
	// io.EOF with no data, or any other error, ends reading.
	lastLine := errors.Is(err, io.EOF) && s != ""
	if err != nil && !lastLine {
		return "", err
	}
	r.line++
	return strings.TrimRight(s, "\r\n"), nil
}

func (r *recordReader) parse(text string) ([]string, error) {
	r.sr.Reset(text)
	r.br.Reset(&r.sr)
	cr := csv.NewReader(r.br)
	cr.FieldsPerRecord = -1 // column counts are checked by the caller
	cr.LazyQuotes = r.lazyQuotes
	rec, err := cr.Read()
	if errors.Is(err, io.EOF) {
		return nil, errors.New("empty record")
	}
	return rec, err
}

// sanitize makes text safe for a PostgreSQL text column: invalid UTF-8 is
// replaced with U+FFFD and NUL bytes are dropped (Postgres rejects both).
func sanitize(s string) string {
	s = strings.ToValidUTF8(s, "�")
	return strings.ReplaceAll(s, "\x00", "")
}
