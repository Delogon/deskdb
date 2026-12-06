package ai

import (
	"strings"
	"testing"
)

func TestRedactorReplacesAndRestores(t *testing.T) {
	r := NewRedactor()
	in := "Mail ada@example.org or call +49 30 1234567, pay DE89 3704 0044 0532 0130 00, id 1234567890, again ada@example.org."
	out := r.Text(in)
	for _, leaked := range []string{"ada@example.org", "1234567", "DE89", "1234567890"} {
		if strings.Contains(out, leaked) {
			t.Errorf("%q leaked into %q", leaked, out)
		}
	}
	for _, want := range []string{"[EMAIL_1]", "[PHONE_1]", "[IBAN_1]", "[NUMBER_1]"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q missing from %q", want, out)
		}
	}
	if strings.Count(out, "[EMAIL_1]") != 2 || strings.Contains(out, "[EMAIL_2]") {
		t.Errorf("the same address must get the same placeholder: %q", out)
	}
	if got := r.Restore(`{"to":"[EMAIL_1]","note":"[NUMBER_1]","other":"[EMAIL_9]"}`); got != `{"to":"ada@example.org","note":"1234567890","other":"[EMAIL_9]"}` {
		t.Errorf("restore: %s", got)
	}
	if r.Count() != 4 {
		t.Errorf("count %d", r.Count())
	}
}

func TestRedactorLeavesOrdinaryNumbersAlone(t *testing.T) {
	r := NewRedactor()
	for _, s := range []string{
		"Created 2026-12-06 at 10:15, total 12345678, version 1.2.3, 0.5 percent, room 42",
		"06-12-2026", "Price 1,234,567.89", "no digits here",
	} {
		if got := r.Text(s); got != s {
			t.Errorf("%q became %q", s, got)
		}
	}
	// Eight digits stay, nine go.
	if got := NewRedactor().Text("123456789"); got != "[NUMBER_1]" {
		t.Errorf("nine digits: %q", got)
	}
}

func TestRedactorKeepLeavesNamedValuesAlone(t *testing.T) {
	r := NewRedactor()
	r.Keep("ana@example.org", "short")
	got := r.Text("ana@example.org wrote to bob@example.org about 12345678901 and short")
	if !strings.Contains(got, "ana@example.org") || strings.Contains(got, "bob@example.org") || strings.Contains(got, "12345678901") {
		t.Errorf("redacted text: %q", got)
	}
	if r.Count() != 2 {
		t.Errorf("replaced %d values, want the address of bob and the number", r.Count())
	}
	// A value too short for any pattern is not worth protecting.
	if len(r.keep) != 1 {
		t.Errorf("kept %v", r.keep)
	}
}
