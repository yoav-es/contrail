package cursor

import (
	"encoding/base64"
	"errors"
	"math"
	"testing"
)

type key struct {
	Rank  int32   `json:"r"`
	Score float64 `json:"s"`
	Name  string  `json:"n"`
	ID    int64   `json:"id"`
}

func TestRoundTrip(t *testing.T) {
	tests := []struct {
		name string
		key  key
	}{
		{"zero", key{}},
		{"typical", key{Rank: 1, Name: "Ben Gurion International Airport", ID: 1}},
		{"unicode and quotes", key{Name: `Sun d'Or "Ärö" 東京`, ID: 42}},
		// Similarity scores are float4 widened to float8; JSON must keep
		// them bit-exact or keyset comparison would skip or repeat rows.
		{"float exact", key{Score: -float64(float32(0.2857143)), ID: 7}},
		{"tiny float", key{Score: math.SmallestNonzeroFloat64, ID: 1}},
		{"max id", key{ID: math.MaxInt64}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := Encode("test.kind", tt.key)
			got, err := Decode[key]("test.kind", s)
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			if got != tt.key {
				t.Errorf("got %+v, want %+v", got, tt.key)
			}
		})
	}
}

func TestDecodeRejects(t *testing.T) {
	valid := Encode("a.kind", key{Name: "x", ID: 3})
	raw, _ := base64.RawURLEncoding.DecodeString(valid)

	flipped := append([]byte(nil), raw...)
	flipped[5] ^= 0x01 // change one byte of the JSON, keep the old checksum

	tests := []struct {
		name string
		kind string
		s    string
	}{
		{"empty", "a.kind", ""},
		{"not base64", "a.kind", "!!!not-base64!!!"},
		{"padded std base64", "a.kind", base64.StdEncoding.EncodeToString(raw)},
		{"too short", "a.kind", base64.RawURLEncoding.EncodeToString([]byte("abc"))},
		{"plain json", "a.kind", base64.RawURLEncoding.EncodeToString([]byte(`{"k":"a.kind","v":{"id":1}}`))},
		{"tampered payload", "a.kind", base64.RawURLEncoding.EncodeToString(flipped)},
		{"truncated", "a.kind", valid[:len(valid)-2]},
		{"other kind", "b.kind", valid},
		{"wrong key shape", "a.kind", Encode("a.kind", map[string]any{"zzz": 1})},
		{"wrong field type", "a.kind", Encode("a.kind", map[string]any{"id": "three"})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Decode[key](tt.kind, tt.s)
			if !errors.Is(err, ErrInvalid) {
				t.Errorf("err = %v, want ErrInvalid", err)
			}
		})
	}
}
