package attachments

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/google/uuid"
)

func TestKeyFormat(t *testing.T) {
	ws, file := uuid.New(), uuid.New()
	if got, want := Key(ws, file, false), ws.String()+"/"+file.String(); got != want {
		t.Fatalf("Key = %q, want %q", got, want)
	}
	if got, want := Key(ws, file, true), ws.String()+"/"+file.String()+".png"; got != want {
		t.Fatalf("thumbnail Key = %q, want %q", got, want)
	}
}

func leftovers(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func TestReplaceWritesAtomically(t *testing.T) {
	store := NewLocalStore(t.TempDir())
	sum := sha256.Sum256([]byte("new contents"))
	good := func(got string) error {
		if got != hex.EncodeToString(sum[:]) {
			return errors.New("wrong checksum")
		}
		return nil
	}
	if err := store.Replace("ws/file", strings.NewReader("old"), nil); err != nil {
		t.Fatal(err)
	}

	// A read that fails halfway leaves the old file and no temporary file.
	broken := io.MultiReader(strings.NewReader("new con"), iotest.ErrReader(errors.New("disk gone")))
	if err := store.Replace("ws/file", broken, good); err == nil {
		t.Fatal("an interrupted copy succeeded")
	}
	// So does a checksum that does not match.
	if err := store.Replace("ws/file", strings.NewReader("other"), good); err == nil {
		t.Fatal("a bad checksum succeeded")
	}
	got, err := os.ReadFile(filepath.Join(store.Dir(), "ws", "file"))
	if err != nil || string(got) != "old" {
		t.Fatalf("file after failures: %q, %v", got, err)
	}
	if files := leftovers(t, store.Dir()); len(files) != 1 {
		t.Fatalf("leftover files: %v", files)
	}

	if err := store.Replace("ws/file", strings.NewReader("new contents"), good); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(filepath.Join(store.Dir(), "ws", "file"))
	if string(got) != "new contents" {
		t.Fatalf("file = %q", got)
	}
	if files := leftovers(t, store.Dir()); len(files) != 1 {
		t.Fatalf("leftover files: %v", files)
	}
	// A key that was never restored does not appear.
	if err := store.Replace("ws/fresh", iotest.ErrReader(errors.New("boom")), nil); err == nil {
		t.Fatal("a failed copy succeeded")
	}
	if _, err := os.Stat(filepath.Join(store.Dir(), "ws", "fresh")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a half-written file is under its key: %v", err)
	}
}
