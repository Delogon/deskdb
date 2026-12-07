package targets

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Delogon/deskdb/internal/fsx"
)

// Local keeps archives in a directory. It is created on first use with
// owner-only permissions; archives are written under a temporary name and
// renamed when complete, so a failed backup never leaves a plausible archive.
type Local struct {
	Dir string
}

// Kind implements Target.
func (l *Local) Kind() string { return KindLocal }

// Location implements Target.
func (l *Local) Location(name string) string { return filepath.Join(l.Dir, name) }

// Path is the file of an archive, or an error for an unsafe name.
func (l *Local) Path(name string) (string, error) {
	if err := ValidName(name); err != nil {
		return "", err
	}
	return filepath.Join(l.Dir, name), nil
}

func (l *Local) ensure() error {
	if l.Dir == "" {
		return errors.New("targets: no backup directory")
	}
	if err := os.MkdirAll(l.Dir, 0o700); err != nil {
		return fmt.Errorf("targets: create %s: %w", l.Dir, err)
	}
	return nil
}

// Check implements Target.
func (l *Local) Check(ctx context.Context) error {
	if err := l.ensure(); err != nil {
		return err
	}
	f, err := os.CreateTemp(l.Dir, ".deskdb-check-*")
	if err != nil {
		return fmt.Errorf("targets: %s is not writable: %w", l.Dir, err)
	}
	_ = f.Close()
	return os.Remove(f.Name())
}

type localUpload struct {
	final string
	f     *fsx.AtomicFile
	w     *bufio.Writer
	sum   hash.Hash
	n     int64
	err   error
}

// Create implements Target.
func (l *Local) Create(_ context.Context, name string) (Upload, error) {
	final, err := l.Path(name)
	if err != nil {
		return nil, err
	}
	if err := l.ensure(); err != nil {
		return nil, err
	}
	if _, err := os.Stat(final); err == nil {
		return nil, fmt.Errorf("targets: %s already exists", final)
	}
	f, err := fsx.CreateAtomic(final, 0o600)
	if err != nil {
		return nil, fmt.Errorf("targets: create a file in %s: %w", l.Dir, err)
	}
	return &localUpload{final: final, f: f, w: bufio.NewWriterSize(f, 1<<20), sum: sha256.New()}, nil
}

func (u *localUpload) Write(p []byte) (int, error) {
	if u.err != nil {
		return 0, u.err
	}
	n, err := u.w.Write(p)
	u.sum.Write(p[:n])
	u.n += int64(n)
	u.err = err
	return n, err
}

func (u *localUpload) Abort(context.Context) { u.f.Abort() }

// Commit flushes and syncs the file, reads it back to compare size and
// checksum with what was written, and renames it into place.
func (u *localUpload) Commit(context.Context) (Receipt, error) {
	if u.err != nil {
		u.Abort(context.Background())
		return Receipt{}, u.err
	}
	if err := u.w.Flush(); err != nil {
		u.f.Abort()
		return Receipt{}, fmt.Errorf("targets: write %s: %w", u.final, err)
	}
	want := hex.EncodeToString(u.sum.Sum(nil))
	err := u.f.CommitAfter(func(tmp string) error { return verifyFile(tmp, u.n, want) })
	if err != nil {
		return Receipt{}, fmt.Errorf("targets: write %s: %w", u.final, err)
	}
	return Receipt{Size: u.n, SHA256: want, ChecksumVerified: true}, nil
}

// verifyFile reads the file back and compares size and SHA-256.
func verifyFile(path string, size int64, sum string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("targets: verify: %w", err)
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return fmt.Errorf("targets: verify: %w", err)
	}
	if n != size {
		return fmt.Errorf("targets: verify: the file has %d bytes, %d were written", n, size)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return fmt.Errorf("targets: verify: the checksum of the stored file is %s, expected %s", got, sum)
	}
	return nil
}

// Open implements Target.
func (l *Local) Open(_ context.Context, name string) (io.ReadCloser, int64, error) {
	path, err := l.Path(name)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, ErrNotFound
	}
	if err != nil {
		return nil, 0, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	return f, st.Size(), nil
}

// Delete implements Target.
func (l *Local) Delete(_ context.Context, name string) error {
	path, err := l.Path(name)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// List implements Target.
func (l *Local) List(context.Context) ([]Object, error) {
	entries, err := os.ReadDir(l.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Object
	for _, e := range entries {
		if !e.Type().IsRegular() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, Object{Name: e.Name(), Size: info.Size(), Modified: info.ModTime()})
	}
	return out, nil
}
