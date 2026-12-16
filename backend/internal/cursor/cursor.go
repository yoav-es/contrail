// Package cursor encodes and decodes the opaque pagination cursors.
//
// A cursor is the sort key of the last row on a page. The next page asks
// the database for rows strictly after that key (keyset pagination), so
// rows are never skipped or repeated, however deep you page.
//
// Wire format: base64url( JSON{"k": kind, "v": key} + 8-byte checksum ).
// The kind stops a cursor from one list being replayed on another, and the
// checksum catches edits. It is not a security boundary (anyone could
// recompute it); it just turns a tampered cursor into a clean 400 instead
// of a silently wrong page. Clients must treat the string as opaque.
package cursor

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
)

// ErrInvalid is returned (wrapped) for a malformed, tampered or foreign
// cursor. The HTTP layer maps it to 400.
var ErrInvalid = errors.New("invalid cursor")

const sumLen = 8

type envelope[T any] struct {
	Kind string `json:"k"`
	Key  T      `json:"v"`
}

// Encode returns the cursor for key. kind names the list and sort mode,
// e.g. "airports.search".
func Encode[T any](kind string, key T) string {
	payload, err := json.Marshal(envelope[T]{Kind: kind, Key: key})
	if err != nil {
		// Keys are plain structs of numbers and strings; this cannot fail.
		panic(fmt.Sprintf("cursor: marshal %s: %v", kind, err))
	}
	return base64.RawURLEncoding.EncodeToString(append(payload, checksum(payload)...))
}

// Decode parses a cursor made by Encode with the same kind.
func Decode[T any](kind, s string) (T, error) {
	var zero T
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(raw) <= sumLen {
		return zero, fmt.Errorf("%w: not a cursor", ErrInvalid)
	}
	payload, sum := raw[:len(raw)-sumLen], raw[len(raw)-sumLen:]
	if !bytes.Equal(sum, checksum(payload)) {
		return zero, fmt.Errorf("%w: checksum mismatch", ErrInvalid)
	}

	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	var env envelope[T]
	if err := dec.Decode(&env); err != nil {
		return zero, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if env.Kind != kind {
		return zero, fmt.Errorf("%w: cursor is for %q, not %q", ErrInvalid, env.Kind, kind)
	}
	return env.Key, nil
}

func checksum(payload []byte) []byte {
	h := sha256.Sum256(payload)
	return h[:sumLen]
}
