package backup

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDefaultScheduleIsAQuietLocalNightHourInUTC(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("no time zone database")
	}
	newYork, _ := time.LoadLocation("America/New_York")
	kolkata, _ := time.LoadLocation("Asia/Kolkata")
	winter := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	summer := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name string
		now  time.Time
		loc  *time.Location
		min  int
		want string
	}{
		{"UTC", winter, time.UTC, 17, "17 3 * * *"},
		{"Berlin winter", winter, berlin, 17, "17 2 * * *"},
		{"Berlin summer", summer, berlin, 17, "17 1 * * *"},
		{"New York summer", summer, newYork, 40, "40 7 * * *"},
		{"India has a half hour offset", winter, kolkata, 10, "40 21 * * *"},
	} {
		if got := DefaultSchedule(c.now, c.loc, c.min); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSameDeviceComparesTheNearestExistingParent(t *testing.T) {
	dir := t.TempDir()
	same, known := SameDevice(dir, filepath.Join(dir, "does", "not", "exist"))
	if known && !same {
		t.Fatal("a directory and its own child are on different devices")
	}
	if !known {
		t.Skip("device ids are not readable here")
	}
	if _, err := os.Stat("/proc/self"); err == nil {
		// /proc is its own filesystem, apart from a temporary directory.
		if same, known := SameDevice(dir, "/proc/self"); !known || same {
			t.Fatalf("a temporary directory and /proc: same %v known %v", same, known)
		}
	}
}
