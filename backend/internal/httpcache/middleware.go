package httpcache

import (
	"fmt"
	"net/http"
)

// CacheControl is sent with every ETag: shared caches and browsers may
// reuse a response for 5 minutes, then revalidate with If-None-Match.
const CacheControl = "public, max-age=300"

// ETag builds the tag for a data version and build id: "d42-b1f3c9a".
// The quotes are part of an entity-tag.
func ETag(version int64, build string) string {
	return fmt.Sprintf(`"d%d-%s"`, version, build)
}

// Middleware makes a handler conditional (docs/specs/stats-cache.md):
//   - next always runs, so an invalid request still gets its 400/404.
//     RFC 9110 section 13.1: a server must ignore If-None-Match when the
//     response without it would not be a 2xx;
//   - if If-None-Match matches the current ETag and next answers 200, the
//     client gets 304 with the caching headers and no body: the encoded
//     JSON is thrown away instead of sent;
//   - otherwise a 200 response gets ETag and Cache-Control, and errors
//     (any other status) get neither.
//
// current returns the ETag; ok=false (no data snapshot yet) turns the
// middleware into a pass-through. notModified, if not nil, is called for
// each 304 (for the metric).
func Middleware(current func() (etag string, ok bool), notModified func(r *http.Request)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			etag, ok := current()
			if !ok {
				next.ServeHTTP(w, r)
				return
			}
			ow := &okHeaders{ResponseWriter: w, etag: etag}
			if inm := r.Header.Get("If-None-Match"); inm != "" && Matches(inm, etag) {
				ow.notModified = func() {
					if notModified != nil {
						notModified(r)
					}
				}
			}
			next.ServeHTTP(ow, r)
		})
	}
}

func setHeaders(h http.Header, etag string) {
	h.Set("ETag", etag)
	h.Set("Cache-Control", CacheControl)
}

// okHeaders adds the caching headers just before a 200 status is written.
// Headers must be set before WriteHeader, and only then is the status
// known, so the wrapper hooks WriteHeader (and Write, which implies 200).
//
// When notModified is set (the client's ETag matched), a 200 becomes a 304
// instead: the status is rewritten and the body bytes are discarded.
type okHeaders struct {
	http.ResponseWriter
	etag        string
	written     bool
	discard     bool
	notModified func()
}

func (o *okHeaders) WriteHeader(code int) {
	if o.written {
		return // like net/http: only the first WriteHeader counts
	}
	o.written = true
	if code == http.StatusOK {
		h := o.Header()
		setHeaders(h, o.etag)
		if o.notModified != nil {
			// A 304 has no body, so drop the headers that describe one.
			h.Del("Content-Type")
			h.Del("Content-Length")
			o.discard = true
			o.ResponseWriter.WriteHeader(http.StatusNotModified)
			o.notModified()
			return
		}
	}
	o.ResponseWriter.WriteHeader(code)
}

func (o *okHeaders) Write(b []byte) (int, error) {
	if !o.written {
		o.WriteHeader(http.StatusOK)
	}
	if o.discard {
		return len(b), nil // report success so the handler carries on normally
	}
	return o.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (o *okHeaders) Unwrap() http.ResponseWriter { return o.ResponseWriter }
