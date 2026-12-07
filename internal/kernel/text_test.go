package kernel

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestClipBytes(t *testing.T) {
	name := strings.Repeat("表", 120) // 360 bytes
	got := ClipBytes(name, 256)
	if !utf8.ValidString(got) || len(got) != 255 {
		t.Fatalf("ClipBytes cut to %d bytes, valid %v", len(got), utf8.ValidString(got))
	}
	if ClipBytes("abc", 5) != "abc" || ClipBytes("abc", 0) != "" || ClipBytes("äbc", 1) != "" {
		t.Fatal("ClipBytes edge cases")
	}
}

func TestClipRunes(t *testing.T) {
	cases := []struct {
		in   string
		n    int
		ell  bool
		want string
	}{
		{"hello", 10, true, "hello"},
		{"hello", 3, false, "hel"},
		{"hello", 3, true, "he…"},
		{"äöüß", 2, false, "äö"},
		{"x", 0, true, ""},
	}
	for _, c := range cases {
		if got := ClipRunes(c.in, c.n, c.ell); got != c.want {
			t.Errorf("ClipRunes(%q, %d, %v) = %q, want %q", c.in, c.n, c.ell, got, c.want)
		}
	}
}
