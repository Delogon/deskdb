package kernel

import (
	"strings"
	"testing"
)

func TestMaskDatabaseURL(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"postgres://u:s3cret@db/deskdb", "postgres://u:REDACTED@db/deskdb"},
		{"postgres://u@db/deskdb?password=s3cret&sslmode=disable", "postgres://u@db/deskdb?password=REDACTED&sslmode=disable"},
		{"postgres://u@db/deskdb?sslpassword=k3y&sslmode=disable", "postgres://u@db/deskdb?sslmode=disable&sslpassword=REDACTED"},
		{"postgres://u:one@db/deskdb?PASSWORD=two", "postgres://u:REDACTED@db/deskdb?PASSWORD=REDACTED"},
		{"postgres://u@db/deskdb", "postgres://u@db/deskdb"},
		{"postgres://db/deskdb", "postgres://db/deskdb"},
	} {
		if got := MaskDatabaseURL(tc.in); got != tc.want {
			t.Errorf("MaskDatabaseURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := MaskDatabaseURL("postgres://u:p@%zz"); strings.Contains(got, "p@") {
		t.Errorf("an unreadable URL is shown: %q", got)
	}
}
