// Package httpcache holds the HTTP caching helpers (ETags, conditional requests).
package httpcache

import "strings"

// Matches reports whether an If-None-Match header value matches etag,
// using the weak comparison of RFC 9110 section 8.8.3.2 / 13.1.2.
//
// TODO(T1): placeholder; the owner implements the full rules from docs/tasks/T1-etag-match.md.
func Matches(ifNoneMatch, etag string) bool {
	h := strings.TrimSpace(ifNoneMatch)
	return h != "" && (h == "*" || h == etag)
}
