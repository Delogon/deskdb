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

	"github.com/Delogon/deskdb/internal/fieldtypes"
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
//
// The rewrite covers the deskdb metadata rows, the schema description and,
// in the base's own tables, only the id column and the columns of field types
// that hold ids (attachment lists, collaborators). Whatever people typed into
// text, long text or other value columns is copied untouched, even when it
// happens to contain an id of the base.
//
// A few deskdb columns are bound to the id of their row by more than text and
// cannot follow it: forkNull loads them as NULL.

// forkNull are deskdb columns a fork loads as NULL. An automation's secrets
// are sealed with its id as context and its webhook token hash is unique, so
// neither can be carried to the copy: secret headers and the webhook URL must
// be set again (a new token is made when the automation is next saved).
var forkNull = map[string][]string{
	"automations": {"secrets", "hook_token_hash"},
}

// idFieldTypes are the field types whose column values hold ids that a fork
// rewrites: attachment lists (file ids) and collaborators (user ids, which a
// fork leaves as they are, but which are ids and not text). Link, created-by
// and last-modified-by fields hold ids too but have no column.
var idFieldTypes = map[string]bool{
	string(fieldtypes.Attachment):     true,
	string(fieldtypes.Collaborator):   true,
	string(fieldtypes.Link):           true,
	string(fieldtypes.CreatedBy):      true,
	string(fieldtypes.LastModifiedBy): true,
}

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
	// columns says, for a table of the archive ("schema/table"), which COPY
	// columns are rewritten; a table that is not listed is rewritten whole.
	columns map[string][]int
	// nulls are the COPY columns of a table loaded as NULL (forkNull).
	nulls map[string][]int
}

// lineRule is what a fork does to the COPY lines of one table.
type lineRule struct {
	// whole rewrites every column; otherwise only cols.
	whole bool
	cols  []int
	nulls []int
	// base is set for the rows of deskdb.bases, whose schema_name is unique
	// and must not clash with the source base's while the rows are loaded.
	base bool
}

func (f *forkState) rule(schema, table string) lineRule {
	key := schema + "/" + table
	cols, listed := f.columns[key]
	return lineRule{whole: !listed, cols: cols, nulls: f.nulls[key], base: schema == "deskdb" && table == "bases"}
}

// line applies the rule to one COPY text line (without its newline).
func (f *forkState) line(b []byte, r lineRule) []byte {
	if r.whole && len(r.nulls) == 0 {
		return f.rewrite(b)
	}
	fields := bytes.Split(b, []byte{'\t'})
	for _, i := range r.nulls {
		if i < len(fields) {
			fields[i] = []byte(`\N`)
		}
	}
	if r.whole {
		return f.rewrite(bytes.Join(fields, []byte{'\t'}))
	}
	for _, i := range r.cols {
		if i < len(fields) {
			fields[i] = f.rewrite(fields[i])
		}
	}
	return bytes.Join(fields, []byte{'\t'})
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
	rule lineRule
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
		body, nl := line, []byte(nil)
		if n := len(body); n > 0 && body[n-1] == '\n' {
			body, nl = body[:n-1], []byte{'\n'}
		}
		if len(body) > 0 {
			body = r.f.line(body, r.rule)
		}
		r.buf = append(body, nl...)
		if r.rule.base {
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
	var colIdx map[string]int
	// What the rewrite needs to know about the base's tables: the physical
	// name of each table, and the fields with their columns and types.
	tablePhys := map[string]string{}
	type fieldRow struct{ table, column, typ string }
	var fieldRows []fieldRow
	get := func(fields [][]byte, name string) string {
		i, ok := colIdx[name]
		if !ok || i >= len(fields) {
			return ""
		}
		return copyValue(fields[i])
	}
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
			switch table {
			case "deskdb/bases":
				if wsCol >= 0 && wsCol < len(fields) {
					if id, err := uuid.ParseBytes(fields[wsCol]); err == nil {
						f.oldWorkspace = id
					}
				}
			case "deskdb/tables":
				tablePhys[get(fields, "id")] = get(fields, "physical_name")
			case "deskdb/fields":
				fieldRows = append(fieldRows, fieldRow{get(fields, "table_id"), get(fields, "physical_name"), get(fields, "type")})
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
				colIdx = map[string]int{}
				for i, c := range cols {
					colIdx[c] = i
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

	// In the base's tables only the id column and the columns of fields that
	// hold ids are rewritten; deskdb rows are rewritten whole.
	idColumns := map[string]map[string]bool{}
	for _, fr := range fieldRows {
		if !idFieldTypes[fr.typ] {
			continue
		}
		phys := tablePhys[fr.table]
		if idColumns[phys] == nil {
			idColumns[phys] = map[string]bool{}
		}
		idColumns[phys][fr.column] = true
	}
	f.columns, f.nulls = map[string][]int{}, map[string][]int{}
	for _, s := range m.Schemas {
		for _, t := range dumps[s].Tables {
			cols := []int{}
			for i, c := range copyColumns(t) {
				if c == "id" || idColumns[t.Name][c] {
					cols = append(cols, i)
				}
			}
			f.columns[s+"/"+t.Name] = cols
		}
	}
	for table, names := range forkNull {
		for i, c := range deskdb[table] {
			for _, n := range names {
				if c == n {
					f.nulls["deskdb/"+table] = append(f.nulls["deskdb/"+table], i)
				}
			}
		}
	}
	return f, nil
}

// copyValue decodes one column of a COPY text line. NULL is the empty string.
func copyValue(b []byte) string {
	if string(b) == `\N` {
		return ""
	}
	if bytes.IndexByte(b, '\\') < 0 {
		return string(b)
	}
	var out strings.Builder
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c != '\\' || i+1 == len(b) {
			out.WriteByte(c)
			continue
		}
		i++
		switch b[i] {
		case 't':
			out.WriteByte('\t')
		case 'n':
			out.WriteByte('\n')
		case 'r':
			out.WriteByte('\r')
		case 'b':
			out.WriteByte('\b')
		case 'f':
			out.WriteByte('\f')
		case 'v':
			out.WriteByte('\v')
		default:
			out.WriteByte(b[i])
		}
	}
	return out.String()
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
