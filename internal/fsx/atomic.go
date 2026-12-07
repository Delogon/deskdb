// Package fsx holds small file-system helpers shared by several modules.
package fsx

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// AtomicFile is a file that appears under its final name only when it is
// complete. It is written under a temporary name in the same directory and
// moved into place by Commit, so a crash, a failed write or an Abort never
// leaves half a file under the final name. Write to it like any *os.File.
type AtomicFile struct {
	*os.File
	final string
	done  bool
}

// CreateAtomic starts a file that Commit will place at path with mode perm.
// The temporary file lives in path's directory, which must exist, and is
// named "."+base+".tmp-*" (so a caller can clear what a crash left behind).
func CreateAtomic(path string, perm fs.FileMode) (*AtomicFile, error) {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return nil, err
	}
	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return nil, err
	}
	return &AtomicFile{File: f, final: path}, nil
}

// Commit syncs and closes the file and renames it over the final name. On any
// error the temporary file is removed.
func (a *AtomicFile) Commit() error { return a.CommitAfter(nil) }

// CommitAfter is Commit with a check that runs on the closed temporary file
// (given its path) before it is placed; a check error aborts the commit.
func (a *AtomicFile) CommitAfter(check func(tmp string) error) error {
	if a.done {
		return errors.New("fsx: the file is already committed or aborted")
	}
	a.done = true
	err := a.Sync()
	if cerr := a.Close(); err == nil {
		err = cerr
	}
	if err == nil && check != nil {
		err = check(a.Name())
	}
	if err == nil {
		err = os.Rename(a.Name(), a.final)
	}
	if err != nil {
		_ = os.Remove(a.Name())
	}
	return err
}

// CommitNoClobber places the file under its final name only if nothing is
// there: it reports false, and drops the file, when the name exists. It
// links where the file system can and falls back to rename (after a check)
// where it cannot.
func (a *AtomicFile) CommitNoClobber() (bool, error) {
	if a.done {
		return false, errors.New("fsx: the file is already committed or aborted")
	}
	a.done = true
	defer func() { _ = os.Remove(a.Name()) }()
	err := a.Sync()
	if cerr := a.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return false, err
	}
	switch err := os.Link(a.Name(), a.final); {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrExist):
		return false, nil
	}
	// A file system without hard links.
	if _, err := os.Lstat(a.final); err == nil {
		return false, nil
	}
	return true, os.Rename(a.Name(), a.final)
}

// Abort drops the file. It is safe to call after Commit (as a deferred
// cleanup) and does nothing then.
func (a *AtomicFile) Abort() {
	if a.done {
		return
	}
	a.done = true
	_ = a.Close()
	_ = os.Remove(a.Name())
}

// WriteFileAtomic writes data to path through a temporary file, replacing
// what is there.
func WriteFileAtomic(path string, data []byte, perm fs.FileMode) error {
	a, err := CreateAtomic(path, perm)
	if err != nil {
		return err
	}
	defer a.Abort()
	if _, err := a.Write(data); err != nil {
		return err
	}
	return a.Commit()
}
