package live

import (
	"errors"
	"fmt"
	"io"
)

// Helpers shared by the HTTP sources (opensky, adsblol) and the privacy
// list loader (docs/specs/live-sources.md §2-§3).

// MaxResponseBody is the most a source reads from one response: a whole
// world of OpenSky state vectors is a few MiB, so 64 MiB only stops a
// runaway or hostile server.
const MaxResponseBody = 64 << 20

// ErrBodyTooLarge is returned by ReadBody for a body over the limit.
var ErrBodyTooLarge = errors.New("response body larger than 64 MiB")

// ReadBody reads r up to MaxResponseBody. io.LimitReader stops after n
// bytes, so reading one byte past the limit tells "exactly 64 MiB" from
// "more", without ever holding more than the limit plus one byte.
func ReadBody(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, MaxResponseBody+1))
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	if len(b) > MaxResponseBody {
		return nil, ErrBodyTooLarge
	}
	return b, nil
}
