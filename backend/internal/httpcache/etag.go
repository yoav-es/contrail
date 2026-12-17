// Package httpcache holds the HTTP caching helpers (ETags, conditional requests).
package httpcache

import "strings"

// Matches reports whether an If-None-Match header value matches etag,
// using the weak comparison of RFC 9110 section 8.8.3.2 / 13.1.2:
//   - an empty header never matches; "*" matches any tag
//   - the header is a comma-separated list; any entry may match
//   - a leading "W/" is ignored on either side, then the quoted values are
//     compared exactly (quotes included, case-sensitive)
//   - malformed entries are skipped, not errors
//
// The list is scanned, not split on commas, because an entity-tag may
// legally contain a comma inside its quotes ("a,b" is one tag).
func Matches(ifNoneMatch, etag string) bool {
	h := strings.TrimSpace(ifNoneMatch)
	if h == "" {
		return false
	}
	if h == "*" {
		return true
	}
	want, ok := opaque(etag)
	if !ok {
		return false
	}
	for h != "" {
		tag, rest, ok := nextTag(h)
		if ok && tag == want {
			return true
		}
		h = rest
	}
	return false
}

// opaque strips a leading "W/" and checks the rest is one quoted string,
// returned with its quotes.
func opaque(tag string) (string, bool) {
	tag = strings.TrimPrefix(tag, "W/")
	if len(tag) < 2 || tag[0] != '"' || tag[len(tag)-1] != '"' || strings.Count(tag, `"`) != 2 {
		return "", false
	}
	return tag, true
}

// nextTag reads one list entry from s: optional spaces, an optional "W/",
// a quoted string, then spaces up to a comma or the end. It returns the
// quoted string (quotes included), what follows the entry's comma, and
// whether the entry was well formed. A malformed entry is skipped up to
// the next comma.
func nextTag(s string) (tag, rest string, ok bool) {
	s = strings.TrimLeft(s, " \t")
	skip := func() (string, string, bool) { // to the next comma, or the end
		if i := strings.IndexByte(s, ','); i >= 0 {
			return "", s[i+1:], false
		}
		return "", "", false
	}
	body := strings.TrimPrefix(s, "W/")
	if body == "" || body[0] != '"' {
		return skip()
	}
	end := strings.IndexByte(body[1:], '"')
	if end < 0 {
		return "", "", false // an unclosed quote runs to the end of the header
	}
	tag = body[:end+2]
	after := strings.TrimLeft(body[end+2:], " \t")
	switch {
	case after == "":
		return tag, "", true
	case after[0] == ',':
		return tag, after[1:], true
	default: // junk after the closing quote: the entry is malformed
		s = after
		return skip()
	}
}
