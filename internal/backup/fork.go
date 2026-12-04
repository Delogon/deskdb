package backup

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"

	"github.com/google/uuid"
)

// A fork restores a base archive as a new base. Every id the archive creates
// (bases, tables, fields, views, records, attachment files) gets a new value
// in one pass over the data as it is loaded: the id columns are collected
// first, then every occurrence of one of those ids, in a column, inside JSON
// (formulas, view configs, attachment lists, link values) or in a name
// derived from it (db_uniq_<id>, formula_<id>), is replaced. Ids of things
// outside the base (users, the workspace) are not collected and so stay. The
// mapping keeps the first eight bytes of an id, which hold the timestamp of a
// UUIDv7, so the order of records by id stays what it was.
//
// This is generic on purpose: it does not know the tables or fields it
// copies, so a column or option a later migration adds is copied as well.

var uuidPattern = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|[0-9a-f]{32}`)

type forkState struct {
	ids          map[uuid.UUID]uuid.UUID
	oldBase      uuid.UUID
	newBase      uuid.UUID
	oldWorkspace uuid.UUID
	newWorkspace uuid.UUID
	s3Keys       []string
	// schemaFrom and schemaTo rename the schema in the row of the base.
	schemaFrom, schemaTo string
}

func newID(old uuid.UUID) (uuid.UUID, error) {
	var n uuid.UUID
	copy(n[:8], old[:8])
	if _, err := rand.Read(n[8:]); err != nil {
		return n, err
	}
	n[8] = n[8]&0x3f | 0x80
	return n, nil
}

// rewrite replaces the collected ids in b.
func (f *forkState) rewrite(b []byte) []byte {
	if f == nil {
		return b
	}
	return uuidPattern.ReplaceAllFunc(b, func(m []byte) []byte {
		id, err := uuid.ParseBytes(m)
		if err != nil {
			return m
		}
		n, ok := f.ids[id]
		if !ok {
			return m
		}
		if len(m) == 32 {
			out := make([]byte, 32)
			hexEncode(out, n[:])
			return out
		}
		return []byte(n.String())
	})
}

func hexEncode(dst, src []byte) {
	const digits = "0123456789abcdef"
	for i, c := range src {
		dst[2*i] = digits[c>>4]
		dst[2*i+1] = digits[c&0xf]
	}
}

// fileKey maps the key of an archived attachment file to its key in the new
// base: the workspace and the file id change.
func (f *forkState) fileKey(key string) string {
	ws, name, ok := strings.Cut(key, "/")
	if !ok {
		return key
	}
	suffix := ""
	base := name
	if strings.HasSuffix(name, ".png") {
		base, suffix = strings.TrimSuffix(name, ".png"), ".png"
	}
	wid, err1 := uuid.Parse(ws)
	fid, err2 := uuid.Parse(base)
	if err1 != nil || err2 != nil {
		return key
	}
	if n, ok := f.ids[wid]; ok {
		wid = n
	}
	if n, ok := f.ids[fid]; ok {
		fid = n
	}
	return wid.String() + "/" + fid.String() + suffix
}

// lineReader rewrites a COPY text stream line by line.
type lineReader struct {
	src  *bufio.Reader
	f    *forkState
	buf  []byte
	done bool
	// base is set for the rows of deskdb.bases, whose schema_name is unique
	// and must not clash with the source base's while the rows are loaded.
	base bool
}

func (r *lineReader) Read(p []byte) (int, error) {
	for len(r.buf) == 0 {
		if r.done {
			return 0, io.EOF
		}
		line, err := r.src.ReadBytes('\n')
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return 0, err
			}
			r.done = true
		}
		r.buf = r.f.rewrite(line)
		if r.base {
			r.buf = bytes.ReplaceAll(r.buf, []byte("\t"+r.f.schemaFrom+"\t"), []byte("\t"+r.f.schemaTo+"\t"))
		}
	}
	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}

// scanFork reads the archive once and decides the new id of everything it
// creates.
func scanFork(src io.ReadSeeker, m Manifest, workspace uuid.UUID) (*forkState, error) {
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("restore: rewind archive: %w", err)
	}
	gz, err := gzip.NewReader(src)
	if err != nil {
		return nil, corrupt("not a gzip stream: %v", err)
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)

	f := &forkState{ids: map[uuid.UUID]uuid.UUID{}, oldBase: m.Scope.BaseID, newWorkspace: workspace}
	found := map[uuid.UUID]bool{}
	dumps := map[string]SchemaDump{}
	deskdb := map[string][]string{}
	for _, t := range m.Tables {
		deskdb[t.Name] = t.Columns
	}

	var carry []byte
	var current string
	var idCol, wsCol int
	feed := func(table string, data []byte) {
		data = append(carry, data...)
		for {
			i := bytes.IndexByte(data, '\n')
			if i < 0 {
				break
			}
			fields := bytes.Split(data[:i], []byte{'\t'})
			if idCol >= 0 && idCol < len(fields) {
				if id, err := uuid.ParseBytes(fields[idCol]); err == nil {
					found[id] = true
				}
			}
			if wsCol >= 0 && wsCol < len(fields) && table == "deskdb/bases" {
				if id, err := uuid.ParseBytes(fields[wsCol]); err == nil {
					f.oldWorkspace = id
				}
			}
			data = data[i+1:]
		}
		carry = append([]byte(nil), data...)
	}

	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, corrupt("%v", err)
		}
		switch {
		case strings.HasPrefix(h.Name, schemaDir):
			var d SchemaDump
			if err := readJSON(tr, h.Size, &d); err != nil {
				return nil, err
			}
			dumps[d.Name] = d
		case strings.HasPrefix(h.Name, dataDir):
			parts := strings.Split(strings.TrimPrefix(h.Name, dataDir), "/")
			if len(parts) != 3 {
				return nil, corrupt("bad data entry %s", h.Name)
			}
			schema, err1 := url.PathUnescape(parts[0])
			table, err2 := url.PathUnescape(parts[1])
			if err1 != nil || err2 != nil {
				return nil, corrupt("bad data entry %s", h.Name)
			}
			key := schema + "/" + table
			if key != current {
				carry = nil
				current = key
				var cols []string
				if schema == "deskdb" {
					cols = deskdb[table]
				} else {
					for _, t := range dumps[schema].Tables {
						if t.Name == table {
							cols = copyColumns(t)
						}
					}
				}
				idCol, wsCol = -1, -1
				for i, c := range cols {
					switch c {
					case "id":
						idCol = i
					case "workspace_id":
						wsCol = i
					}
				}
			}
			if idCol < 0 && wsCol < 0 {
				continue
			}
			data, err := io.ReadAll(tr)
			if err != nil {
				return nil, corrupt("%v", err)
			}
			feed(key, data)
		case strings.HasPrefix(h.Name, filesDir):
			_, name, ok := strings.Cut(strings.TrimPrefix(h.Name, filesDir), "/")
			if ok {
				if id, err := uuid.Parse(strings.TrimSuffix(name, ".png")); err == nil {
					found[id] = true
				}
			}
		case h.Name == s3KeysName:
			var keys S3Keys
			if err := readJSON(tr, h.Size, &keys); err != nil {
				return nil, err
			}
			for _, k := range keys.Keys {
				_, name, ok := strings.Cut(k, "/")
				if !ok {
					continue
				}
				if id, err := uuid.Parse(strings.TrimSuffix(name, ".png")); err == nil {
					found[id] = true
					f.s3Keys = append(f.s3Keys, k)
				}
			}
		}
	}
	if !found[f.oldBase] {
		return nil, corrupt("the archive does not hold the row of its base")
	}
	for id := range found {
		n, err := newID(id)
		if err != nil {
			return nil, err
		}
		f.ids[id] = n
	}
	f.newBase = f.ids[f.oldBase]
	if f.oldWorkspace != uuid.Nil && f.oldWorkspace != workspace {
		f.ids[f.oldWorkspace] = workspace
	}
	return f, nil
}

// copyFiles lists the objects a fork on S3 must copy: the archive names the
// keys it refers to but does not hold the objects.
func (f *forkState) copyFiles() []FileCopy {
	out := make([]FileCopy, 0, len(f.s3Keys))
	for _, k := range f.s3Keys {
		out = append(out, FileCopy{From: k, To: f.fileKey(k)})
	}
	return out
}
