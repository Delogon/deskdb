package backup

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"strings"
)

// archiveReader reads an archive from its start. A restore reads the archive
// several times (to check it, to give pg_restore the dump, to load the rows
// and files), and every pass checks the entries it uses against the
// trailer's checksums, so an archive that changes between passes is caught.
type archiveReader struct {
	gz      *gzip.Reader
	tr      *tar.Reader
	sums    map[string]EntryInfo
	pending *tar.Header
}

func openArchive(src io.ReadSeeker, sums map[string]EntryInfo) (*archiveReader, error) {
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("restore: rewind archive: %w", err)
	}
	gz, err := gzip.NewReader(src)
	if err != nil {
		return nil, corrupt("not a gzip stream: %v", err)
	}
	return &archiveReader{gz: gz, tr: tar.NewReader(gz), sums: sums}, nil
}

func (a *archiveReader) close() { _ = a.gz.Close() }

// next returns the next entry header, or io.EOF at the end.
func (a *archiveReader) next() (*tar.Header, error) {
	if a.pending != nil {
		h := a.pending
		a.pending = nil
		return h, nil
	}
	h, err := a.tr.Next()
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, corrupt("%v", err)
	}
	return h, err
}

// discard skips the body of the current entry.
func (a *archiveReader) discard() error {
	if _, err := io.Copy(io.Discard, a.tr); err != nil {
		return corrupt("%v", err)
	}
	return nil
}

// chunks serves the bodies of the consecutive entries whose names begin
// with prefix, starting at first, as one stream. It checks each entry's
// checksum when the entry ends and stops at the first entry of another
// prefix, which next returns.
func (a *archiveReader) chunks(first *tar.Header, prefix string) *chunkReader {
	r := &chunkReader{a: a, prefix: prefix}
	r.begin(first.Name)
	return r
}

// dump returns the pg_dump output of the archive, skipping what comes before
// it.
func (a *archiveReader) dump() (*chunkReader, error) { return a.dumpAt(dumpDir) }

// dumpAt is dump for the dump whose entries begin with prefix.
func (a *archiveReader) dumpAt(prefix string) (*chunkReader, error) {
	for {
		h, err := a.next()
		if errors.Is(err, io.EOF) {
			return nil, corrupt("the archive holds no dump at %s", prefix)
		}
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(h.Name, prefix) {
			return a.chunks(h, prefix), nil
		}
		if err := a.discard(); err != nil {
			return nil, err
		}
	}
}

type chunkReader struct {
	a      *archiveReader
	prefix string
	name   string
	h      hash.Hash
	done   bool
}

func (r *chunkReader) begin(name string) {
	r.name = name
	r.h = sha256.New()
}

func (r *chunkReader) end() error {
	want, ok := r.a.sums[r.name]
	if !ok {
		return corrupt("entry %s is not in the trailer", r.name)
	}
	if hex.EncodeToString(r.h.Sum(nil)) != want.SHA256 {
		return corrupt("checksum mismatch for %s", entryLabel(r.name))
	}
	return nil
}

func (r *chunkReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	for {
		n, err := r.a.tr.Read(p)
		if n > 0 {
			r.h.Write(p[:n])
			return n, nil
		}
		if err == nil {
			continue
		}
		if !errors.Is(err, io.EOF) {
			return 0, corrupt("%v", err)
		}
		if err := r.end(); err != nil {
			return 0, err
		}
		h, err := r.a.tr.Next()
		if errors.Is(err, io.EOF) {
			r.done = true
			return 0, io.EOF
		}
		if err != nil {
			return 0, corrupt("%v", err)
		}
		if !strings.HasPrefix(h.Name, r.prefix) {
			r.a.pending = h
			r.done = true
			return 0, io.EOF
		}
		r.begin(h.Name)
	}
}
