package secrets

import (
	"bytes"
	"testing"
)

func testKeyring(t *testing.T, fill byte) *Keyring {
	t.Helper()
	k, err := NewKeyring(1, bytes.Repeat([]byte{fill}, KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestPseudonymsAreStableAndSeparated(t *testing.T) {
	k := testKeyring(t, 7)
	a, err := k.PseudonymKey("base-1", "field-1")
	if err != nil {
		t.Fatal(err)
	}
	again, _ := k.PseudonymKey("base-1", "field-1")
	otherField, _ := k.PseudonymKey("base-1", "field-2")
	otherBase, _ := k.PseudonymKey("base-2", "field-1")
	otherKey, _ := testKeyring(t, 8).PseudonymKey("base-1", "field-1")

	code := a.Code("ada@example.org")
	if !IsCode(code) {
		t.Fatalf("%q is not a code", code)
	}
	if code != again.Code("ada@example.org") {
		t.Error("the same value must give the same code")
	}
	if code == a.Code("ada@example.com") {
		t.Error("different values must give different codes")
	}
	for name, p := range map[string]PseudonymKey{"field": otherField, "base": otherBase, "key": otherKey} {
		if p.Code("ada@example.org") == code {
			t.Errorf("a different %s must give a different code", name)
		}
	}
}

func TestPseudonymNeedsTheKey(t *testing.T) {
	var none *Keyring
	if _, err := none.PseudonymKey("b", "f"); err != ErrNoKey {
		t.Errorf("without a key: %v, want ErrNoKey", err)
	}
}

func TestPadsGiveTheSameHMAC(t *testing.T) {
	k := testKeyring(t, 3)
	p, _ := k.PseudonymKey("b", "f")
	inner, outer := p.Pads()
	if len(inner) != 64 || len(outer) != 64 || bytes.Equal(inner, outer) {
		t.Fatal("pads must be two different 64-byte blocks")
	}
}

func TestIsCode(t *testing.T) {
	for s, want := range map[string]bool{"P-0123ABCDEF": true, "P-0123abcdef": false, "P-0123ABCDE": false, "Q-0123ABCDEF": false, "": false} {
		if IsCode(s) != want {
			t.Errorf("IsCode(%q) = %v", s, !want)
		}
	}
}
