package pitr

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The spool's own files (deploy/postgres-scripts/archive-wal.sh).
const (
	// PausedFile makes the archive command drop WAL segments instead of
	// copying them. The app writes and removes it.
	PausedFile = "PAUSED"
	// DroppedFile is where the archive command records each dropped segment:
	// "<name> <UTC time> <reason>", one line each.
	DroppedFile = "DROPPED"
	// RestoreDir is the staging directory of a restore.
	RestoreDir = "restore"
	// partialPrefix starts a copy the archive command has not finished.
	partialPrefix = ".partial."
	// takenPrefix starts a DROPPED file the app has taken over, followed by
	// the time it did, in Unix nanoseconds.
	takenPrefix = ".dropped-"
)

// Spool is the directory the archive command fills.
type Spool struct {
	Dir string
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

func (s *Spool) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// File is a finished WAL file in the spool.
type File struct {
	WALFile
	Path    string
	Size    int64
	ModTime time.Time
}

// Listing is what the spool holds.
type Listing struct {
	// Files are the finished WAL files: history files first (a restore of
	// a later file needs them), then by name, which is the order PostgreSQL
	// wrote them in.
	Files []File
	// Bytes is the size of everything in the spool, staging excluded.
	Bytes int64
	// Paused is true when PAUSED exists.
	Paused bool
	// Partials are copies the archive command did not finish, with their age.
	Partials map[string]time.Time
	// Other lists names that are neither WAL files nor the spool's own.
	Other []string
}

// List reads the spool. A spool that does not exist is an error: the
// shipper cannot work without it.
func (s *Spool) List() (Listing, error) {
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		return Listing{}, fmt.Errorf("pitr: read the spool %s: %w", s.Dir, err)
	}
	l := Listing{Partials: map[string]time.Time{}}
	for _, e := range entries {
		name := e.Name()
		info, err := e.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue // shipped or removed meanwhile
			}
			return Listing{}, err
		}
		if e.IsDir() {
			continue
		}
		l.Bytes += info.Size()
		switch {
		case name == PausedFile:
			l.Paused = true
			continue
		case name == DroppedFile, strings.HasPrefix(name, takenPrefix):
			continue
		case strings.HasPrefix(name, partialPrefix):
			l.Partials[name] = info.ModTime()
			continue
		}
		w, ok := ParseWALName(name)
		if !ok || !info.Mode().IsRegular() {
			l.Other = append(l.Other, name)
			continue
		}
		l.Files = append(l.Files, File{WALFile: w, Path: filepath.Join(s.Dir, name), Size: info.Size(), ModTime: info.ModTime()})
	}
	slices.SortFunc(l.Files, func(a, b File) int {
		ah, bh := a.Kind == KindHistory, b.Kind == KindHistory
		if ah != bh {
			if ah {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return l, nil
}

// SetPaused writes or removes PAUSED. The reason is written into the file for
// people who look.
func (s *Spool) SetPaused(on bool, reason string) error {
	p := filepath.Join(s.Dir, PausedFile)
	if !on {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("pitr: resume archiving: %w", err)
		}
		return nil
	}
	body := s.now().UTC().Format(time.RFC3339) + " " + reason + "\n"
	if err := os.WriteFile(p, []byte(body), 0o640); err != nil {
		return fmt.Errorf("pitr: pause archiving: %w", err)
	}
	return nil
}

// Dropped is one segment the archive command dropped.
type Dropped struct {
	Name   string
	At     time.Time
	Reason string
}

// takeGrace is how long a taken DROPPED file is left alone before it is
// read, so that an archive command that opened it just before it was taken
// has finished its line.
const takeGrace = 2 * time.Second

// TakeDropped reads what the archive command dropped since the last call
// and removes it from the spool. It takes DROPPED over by renaming it, and
// reads a taken file on a later call, after takeGrace. The app cannot truncate
// a file PostgreSQL owns, but it may rename and delete files in the spool.
func (s *Spool) TakeDropped() ([]Dropped, error) {
	now := s.now()
	src := filepath.Join(s.Dir, DroppedFile)
	if _, err := os.Stat(src); err == nil {
		dst := filepath.Join(s.Dir, takenPrefix+strconv.FormatInt(now.UnixNano(), 10))
		if err := os.Rename(src, dst); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("pitr: take %s: %w", DroppedFile, err)
		}
	}
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		return nil, err
	}
	var out []Dropped
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, takenPrefix) {
			continue
		}
		ns, err := strconv.ParseInt(strings.TrimPrefix(name, takenPrefix), 10, 64)
		if err == nil && now.Sub(time.Unix(0, ns)) < takeGrace {
			continue
		}
		p := filepath.Join(s.Dir, name)
		lines, err := readDropped(p)
		if err != nil {
			return out, err
		}
		out = append(out, lines...)
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return out, err
		}
	}
	slices.SortFunc(out, func(a, b Dropped) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func readDropped(p string) ([]Dropped, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, fmt.Errorf("pitr: read the dropped segments: %w", err)
	}
	defer func() { _ = f.Close() }()
	var out []Dropped
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.SplitN(strings.TrimSpace(sc.Text()), " ", 3)
		if len(fields) < 2 {
			continue
		}
		if _, ok := ParseWALName(fields[0]); !ok {
			continue
		}
		d := Dropped{Name: fields[0]}
		d.At, _ = time.Parse(time.RFC3339, fields[1])
		if len(fields) == 3 {
			d.Reason = fields[2]
		}
		out = append(out, d)
	}
	return out, sc.Err()
}

// partialMaxAge is how old a copy the archive command left unfinished must
// be before the shipper deletes it: a killed copy is retried by PostgreSQL
// under a new temporary name.
const partialMaxAge = 10 * time.Minute

// CleanPartials removes unfinished copies older than partialMaxAge.
func (s *Spool) CleanPartials(l Listing) int {
	n := 0
	for name, mod := range l.Partials {
		if s.now().Sub(mod) < partialMaxAge {
			continue
		}
		if err := os.Remove(filepath.Join(s.Dir, name)); err == nil {
			n++
		}
	}
	return n
}

// Remove deletes a shipped file.
func (s *Spool) Remove(f File) error {
	if err := os.Remove(f.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("pitr: remove %s from the spool: %w", f.Name, err)
	}
	return nil
}
