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
		{"star in a list is not a wildcard", `"x", *`, false},
		{"weak on the client side", `W/"d42-dev"`, true},
		{"list, match last", `"x", "y", "d42-dev"`, true},
		{"list without spaces", `"x","d42-dev"`, true},
		{"list with tabs", "\"x\",\t\"d42-dev\"", true},
		{"list, no match", `"x", "y"`, false},
		{"trailing comma", `"d42-dev",`, true},
		{"missing quotes", `d42-dev`, false},
		{"half quoted", `"d42-dev`, false},
		{"junk then match", `garbage, ,, "d42-dev"`, true},
		{"junk after a tag, then match", `"x"junk, "d42-dev"`, true},
		{"junk glued to the tag", `"d42-dev"junk`, false},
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
	if !Matches(`W/"d42-dev"`, `W/"d42-dev"`) {
		t.Error("weak matches weak")
	}
}

func TestMatchesCommaInsideTag(t *testing.T) {
	if !Matches(`"x", "a,b"`, `"a,b"`) {
		t.Error(`"a,b" is one entity-tag, not two`)
	}
	if Matches(`"a,b"`, `"a"`) {
		t.Error(`"a,b" must not match "a"`)
	}
}

func TestMatchesBadServerTag(t *testing.T) {
	// Our own tags are always quoted; anything else never matches (but "*" does).
	if Matches(`"d42"`, `d42`) || !Matches("*", `d42`) {
		t.Error("an unquoted server tag never matches a list entry")
	}
}
