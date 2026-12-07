package fsinfo

import (
	"os"
	"path/filepath"
	"testing"
)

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

func TestUsageOfAMissingDirectoryReadsItsNearestParent(t *testing.T) {
	dir := t.TempDir()
	if got := NearestExisting(filepath.Join(dir, "a", "b")); got != dir {
		t.Fatalf("nearest %q, want %q", got, dir)
	}
	free, total, _, err := Usage(filepath.Join(dir, "a", "b"))
	if err != nil {
		if free != -1 || total != -1 {
			t.Fatalf("unknown must be -1, got %d %d", free, total)
		}
		t.Skip("free space is not known here")
	}
	if free < 0 || total <= 0 || free > total {
		t.Fatalf("free %d total %d", free, total)
	}
}
