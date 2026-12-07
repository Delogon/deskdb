package workspaces

import (
	"testing"
	"time"
)

func TestLocation(t *testing.T) {
	for _, name := range []string{"", "UTC"} {
		loc, err := Location(name)
		if err != nil || loc != time.UTC {
			t.Fatalf("Location(%q) = %v, %v; want UTC", name, loc, err)
		}
	}
	if _, err := Location("Local"); err == nil {
		t.Fatal("Local must be refused")
	}
	if _, err := Location("Not/AZone"); err == nil {
		t.Fatal("an unknown zone must be refused")
	}
}
