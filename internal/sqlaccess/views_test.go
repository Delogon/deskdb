package sqlaccess

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

func TestUniqueNameCutsAndCountsInBytes(t *testing.T) {
	taken := map[string]bool{}
	long := strings.Repeat("Ä", 40) // 80 bytes
	first := uniqueName(long+" one", taken)
	second := uniqueName(long+" two", taken)
	if len(first) > maxIdent || !utf8.ValidString(first) || first != strings.Repeat("Ä", 31) {
		t.Errorf("first: %q (%d bytes)", first, len(first))
	}
	if len(second) > maxIdent || second != strings.Repeat("Ä", 29)+" (2)" {
		t.Errorf("second: %q (%d bytes)", second, len(second))
	}
	if got := uniqueName("a\x00b", taken); got != "ab" {
		t.Errorf("NUL: %q", got)
	}
	if got := uniqueName("", taken); got != "unnamed" {
		t.Errorf("empty: %q", got)
	}
}

func TestQuotingCannotEndTheLiteralOrName(t *testing.T) {
	if got := sqlbuilder.Literal(`it's'; DROP TABLE x; --\`); got != `'it''s''; DROP TABLE x; --\'` {
		t.Errorf("literal: %s", got)
	}
	if got := sqlbuilder.Literal("a\x00b"); got != "'ab'" {
		t.Errorf("NUL in a literal: %s", got)
	}
	if got := sqlbuilder.Ident(`a"b`); got != `"a""b"` {
		t.Errorf("identifier: %s", got)
	}
	opts := json.RawMessage(`{"options":[{"id":"o1","name":"x' THEN 1 END; --"}]}`)
	if got := optionCase(opts, "t.c"); got != `CASE t.c WHEN 'o1' THEN 'x'' THEN 1 END; --' END` {
		t.Errorf("option case: %s", got)
	}
	if got := optionCase(nil, "t.c"); got != "NULL::text" {
		t.Errorf("no options: %s", got)
	}
}

func TestFingerprintFollowsTheScript(t *testing.T) {
	a := fingerprint([]string{"CREATE VIEW a"})
	if a != fingerprint([]string{"CREATE VIEW a"}) || a == fingerprint([]string{"CREATE VIEW b"}) ||
		fingerprint([]string{"ab", "c"}) == fingerprint([]string{"a", "bc"}) {
		t.Error("the fingerprint does not identify the script")
	}
}

func TestJSONValues(t *testing.T) {
	if got := jsonValue(math.NaN()); got != "NaN" {
		t.Errorf("NaN: %v", got)
	}
	if got := jsonValue([16]byte{1}); got != "01000000-0000-0000-0000-000000000000" {
		t.Errorf("uuid: %v", got)
	}
	if got := jsonValue([]byte{0xde, 0xad}); got != `\xdead` {
		t.Errorf("bytes: %v", got)
	}
	if got := clipText("äbc", 2); got != "äb…" {
		t.Errorf("clip: %q", got)
	}
}
