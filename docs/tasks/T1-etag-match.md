# Task T1: match `If-None-Match` against an ETag

**For:** you (hands-on Go practice). **Size:** about 20–40 lines of code plus
the tests below. **Blocks nothing:** the backend agent will not write this
function and will call it once it exists. Until then it can stub it.

## Why it exists
Every data endpoint sends an `ETag`, such as `"d42-b1f3c9a"` (see
`docs/specs/stats-cache.md`). A browser that already has the body sends it
back in an `If-None-Match` header. If it still matches, the API answers
`304 Not Modified` with no body, skipping the database and the JSON encoder.
Your function decides "does it still match?".

## What to write
Create `backend/internal/httpcache/etag.go`:

```go
// Package httpcache holds the HTTP caching helpers (ETags, conditional requests).
package httpcache

// Matches reports whether an If-None-Match header value matches etag,
// using the weak comparison of RFC 9110 section 8.8.3.2 / 13.1.2.
func Matches(ifNoneMatch, etag string) bool {
	// your code
}
```

- `etag` is our own tag, always a quoted string such as `"d42-dev"`.
- `ifNoneMatch` is whatever the client sent, and may be messy.

## Rules
1. An empty or all-whitespace header never matches.
2. `*` (alone, maybe surrounded by spaces) matches any ETag.
3. The header can be a **comma-separated list**, with or without spaces:
   `"a", "b",W/"c"`. It matches if **any** entry matches.
4. **Weak comparison:** ignore a leading `W/` on either side, then compare
   the quoted values exactly, quotes included and case-sensitive.
   `W/"d42-dev"` matches `"d42-dev"`.
5. **Malformed entries are skipped**, not errors: a missing quote, a bare
   word, an empty entry from `,,`. Any other valid entry can still match.
6. *(Stretch)* An entity-tag may legally contain a comma inside its quotes:
   `"a,b"`. A naive `strings.Split(h, ",")` breaks this. Make the stretch
   test pass by scanning the string instead of splitting it.

## Tests (copy into `backend/internal/httpcache/etag_test.go`)
```go
package httpcache

import "testing"

func TestMatches(t *testing.T) {
	const etag = `"d42-dev"`
	tests := []struct {
		name   string
		header string
		want   bool
	}{
		{"empty", "", false},
		{"whitespace", "   ", false},
		{"exact", `"d42-dev"`, true},
		{"different", `"d41-dev"`, false},
		{"case matters", `"D42-DEV"`, false},
		{"star", "*", true},
		{"star with spaces", "  *  ", true},
		{"weak on the client side", `W/"d42-dev"`, true},
		{"list, match last", `"x", "y", "d42-dev"`, true},
		{"list without spaces", `"x","d42-dev"`, true},
		{"list, no match", `"x", "y"`, false},
		{"missing quotes", `d42-dev`, false},
		{"half quoted", `"d42-dev`, false},
		{"junk then match", `garbage, ,, "d42-dev"`, true},
		{"lowercase w is not weak", `w/"d42-dev"`, false},
		{"quotes are part of the tag", `"\"d42-dev\""`, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Matches(tc.header, etag); got != tc.want {
				t.Errorf("Matches(%q, %q) = %v, want %v", tc.header, etag, got, tc.want)
			}
		})
	}
}

func TestMatchesWeakServerTag(t *testing.T) {
	if !Matches(`"d42-dev"`, `W/"d42-dev"`) {
		t.Error("a weak server tag must match its strong form (weak comparison)")
	}
}

// Stretch (rule 6). Remove the t.Skip when you take it on.
func TestMatchesCommaInsideTag(t *testing.T) {
	t.Skip("stretch goal")
	if !Matches(`"x", "a,b"`, `"a,b"`) {
		t.Error(`"a,b" is one entity-tag, not two`)
	}
	if Matches(`"a,b"`, `"a"`) {
		t.Error(`"a,b" must not match "a"`)
	}
}
```

## Run
```sh
cd backend
go test ./internal/httpcache/ -run TestMatches -v
```

## Go idioms you'll meet
- **Table-driven tests with `t.Run`:** one subtest per row. A failure names
  the row, and `go test -run 'TestMatches/star'` runs a single case.
- **`strings` helpers:** `TrimSpace`, `TrimPrefix`, `HasPrefix`, `Cut`. Note
  that `strings.Cut` returns `(before, after, found)`: the comma-ok pattern
  again, as with map lookups.
- **Bytes vs runes:** a header is ASCII, so indexing `s[i]` byte by byte is
  fine for the scanner version.
- **No error return:** malformed input just means "no match". Deciding when
  a function should return an `error` and when it shouldn't is itself a Go
  design skill. Here a bad header is the client's problem, not ours.

## Done when
- The tests pass, and `gofmt` and `golangci-lint` are clean (CI runs both).
- Optional: the stretch test passes too.
- Then tell me, and I'll review it like a PR and wire it into the ETag
  middleware.
