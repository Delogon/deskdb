//go:build linux

package kernel

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRaiseOOMScoreAdj(t *testing.T) {
	path := filepath.Join(t.TempDir(), "oom_score_adj")
	read := func() string { b, _ := os.ReadFile(path); return string(b) }

	if err := os.WriteFile(path, []byte("0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old, now, changed, err := raiseOOMScoreAdj(path, 500)
	if err != nil || old != 0 || now != 500 || !changed || read() != "500" {
		t.Errorf("raise: old=%d now=%d changed=%v err=%v file=%q", old, now, changed, err, read())
	}
	// A higher value that is already set is kept.
	if err := os.WriteFile(path, []byte("800\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old, now, changed, err = raiseOOMScoreAdj(path, 500)
	if err != nil || old != 800 || now != 800 || changed || read() != "800\n" {
		t.Errorf("keep: old=%d now=%d changed=%v err=%v file=%q", old, now, changed, err, read())
	}
	// A missing file (no /proc) is an error to log, not a crash.
	if _, _, _, err := raiseOOMScoreAdj(filepath.Join(t.TempDir(), "none"), 500); err == nil {
		t.Error("missing file: no error")
	}
	// A read-only file (no permission to write) is an error too.
	if err := os.WriteFile(path, []byte("0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// WriteFile's mode applies only to a new file.
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		if _, _, changed, err := raiseOOMScoreAdj(path, 500); err == nil || changed {
			t.Errorf("read-only: changed=%v err=%v", changed, err)
		}
	}
}
