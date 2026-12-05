package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

// archiveWriter writes tar entries into a gzip stream and keeps the checksum
// of each one for the trailer.
type archiveWriter struct {
	gz      *gzip.Writer
	tw      *tar.Writer
	modTime time.Time
	entries []EntryInfo
}

func newArchiveWriter(w io.Writer, modTime time.Time) *archiveWriter {
	gz := gzip.NewWriter(w)
	return &archiveWriter{gz: gz, tw: tar.NewWriter(gz), modTime: modTime}
}

func (a *archiveWriter) header(name string, size int64) *tar.Header {
	return &tar.Header{Name: name, Mode: 0o600, Size: size, ModTime: a.modTime, Typeflag: tar.TypeReg, Format: tar.FormatPAX}
}

// bytesEntry writes a small entry from memory. rows is the row count of a
// data chunk, otherwise 0.
func (a *archiveWriter) bytesEntry(name string, data []byte, rows int64) error {
	if err := a.tw.WriteHeader(a.header(name, int64(len(data)))); err != nil {
		return fmt.Errorf("backup: write %s: %w", name, err)
	}
	if _, err := a.tw.Write(data); err != nil {
		return fmt.Errorf("backup: write %s: %w", name, err)
	}
	sum := sha256.Sum256(data)
	a.entries = append(a.entries, EntryInfo{Name: name, Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:]), Rows: rows})
	return nil
}

func (a *archiveWriter) jsonEntry(name string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("backup: encode %s: %w", name, err)
	}
	return a.bytesEntry(name, append(data, '\n'), 0)
}

// streamEntry copies exactly size bytes from r into an entry. It fails when
// r is shorter, which a file that shrinks during the backup would be.
func (a *archiveWriter) streamEntry(name string, size int64, r io.Reader) error {
	if err := a.tw.WriteHeader(a.header(name, size)); err != nil {
		return fmt.Errorf("backup: write %s: %w", name, err)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(a.tw, h), io.LimitReader(r, size))
	if err != nil {
		return fmt.Errorf("backup: copy %s: %w", name, err)
	}
	if n != size {
		return fmt.Errorf("backup: %s changed while it was being read (%d of %d bytes)", name, n, size)
	}
	a.entries = append(a.entries, EntryInfo{Name: name, Size: size, SHA256: hex.EncodeToString(h.Sum(nil))})
	return nil
}

func (a *archiveWriter) close() error {
	if err := a.tw.Close(); err != nil {
		return err
	}
	return a.gz.Close()
}

// chunkWriter receives the COPY stream of one table, or the output of
// pg_dump, and cuts it into entries of about chunkSize, so that memory use
// does not depend on the size of the database.
type chunkWriter struct {
	a      *archiveWriter
	prefix string
	// dump marks the chunks of the pg_dump output: they are named by number
	// alone and hold no rows.
	dump   bool
	buf    bytes.Buffer
	chunks int
	rows   int64
	err    error
}

func (c *chunkWriter) Write(p []byte) (int, error) {
	if c.err != nil {
		return 0, c.err
	}
	c.buf.Write(p)
	if c.buf.Len() >= chunkSize {
		c.err = c.flush()
	}
	return len(p), c.err
}

// flush writes the buffered bytes as the next chunk. In COPY's text format a
// newline inside a value is escaped, so every raw newline ends one row.
func (c *chunkWriter) flush() error {
	if c.buf.Len() == 0 {
		return nil
	}
	c.chunks++
	if c.dump {
		name := fmt.Sprintf("%s%06d", c.prefix, c.chunks)
		err := c.a.bytesEntry(name, c.buf.Bytes(), 0)
		c.buf.Reset()
		return err
	}
	rows := int64(bytes.Count(c.buf.Bytes(), []byte{'\n'}))
	c.rows += rows
	name := fmt.Sprintf("%s%06d.copy", c.prefix, c.chunks)
	err := c.a.bytesEntry(name, c.buf.Bytes(), rows)
	c.buf.Reset()
	return err
}
