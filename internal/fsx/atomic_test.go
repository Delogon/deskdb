package fsx

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteFileAtomicReplacesAndLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f")
	for _, body := range []string{"one", "two"} {
		if err := WriteFileAtomic(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := os.ReadFile(p)
	if string(got) != "two" {
		t.Fatalf("got %q", got)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("leftovers: %v", entries)
	}
}

func TestAbortLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	a, err := CreateAtomic(filepath.Join(dir, "f"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = a.WriteString("half")
	a.Abort()
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("leftovers: %v", entries)
	}
}

func TestCommitNoClobberKeepsTheFirst(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "k")
	for i, body := range []string{"first", "second"} {
		a, err := CreateAtomic(p, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = a.WriteString(body)
		created, err := a.CommitNoClobber()
		if err != nil || created != (i == 0) {
			t.Fatalf("attempt %d: created=%v err=%v", i, created, err)
		}
	}
	got, _ := os.ReadFile(p)
	if string(got) != "first" {
		t.Fatalf("got %q", got)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("leftovers: %v", entries)
	}
}
