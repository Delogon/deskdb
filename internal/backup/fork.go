package backup

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/timeseries"
)

// A fork restores a base archive as a new base. Every id the archive creates
// (bases, tables, fields, views, records, attachment files) gets a new value
// as it is loaded. The ids of the deskdb rows and of the attachment files are
// collected first, in one pass over the archive; the record ids are collected
// while the rows of the base's tables load, which happens before the deskdb
// rows that refer to them (links). Then every occurrence of a collected id, in
// a column, inside JSON (formulas, view configs, attachment lists, link
// values) or in a name derived from it (db_uniq_<id>, formula_<id>), is
// replaced. Ids of things outside the base (users, the workspace) are not
// collected and so stay. The mapping keeps the first eight bytes of an id,
// which hold the timestamp of a UUIDv7, so the order of records by id stays
// what it was.
//
// This is generic on purpose: it does not know the tables or fields it
// copies, so a column or option a later migration adds is copied as well.
//
// The rewrite covers the deskdb metadata rows, the SQL of the schema's dump
// (where the schema is also renamed) and, in the rows of the base's own
// tables, only the id column and the columns of field types that hold ids
// (attachment lists, collaborators). Whatever people typed into text, long
// text or other value columns is copied untouched, even when it happens to
// contain an id of the base or the name of its schema.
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
// and last-modified-by fields hold ids too but have no column. A reference
// (M7-D07) holds the id of a record of the base: see refFieldType.
var idFieldTypes = map[string]bool{
	string(fieldtypes.Attachment):     true,
	string(fieldtypes.Collaborator):   true,
	string(fieldtypes.Link):           true,
	string(fieldtypes.CreatedBy):      true,
	string(fieldtypes.LastModifiedBy): true,
	string(fieldtypes.Reference):      true,
}

// refFieldType is the reference field (M7-D07): its column holds the id of a
// record of a standard table of the same base, which the fork gives a new id.
// The rows of that table may load after the reading that refers to it, so a
// record's new id does not depend on the order: recordID derives it from the
// old one with a key of the fork.
const refFieldType = string(fieldtypes.Reference)

// partitionSuffix is what internal/partition appends to a parent's name for
// a partition (deskdb.partition_ensure, migration 0082): pg_dump writes the
// rows of a time series per partition.
var partitionSuffix = regexp.MustCompile(`_p[0-9]{8}$`)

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
	// idColumns are, by physical table name of the archive, the columns of
	// fields that hold ids; refColumns those of reference fields.
	idColumns  map[string]map[string]bool
	refColumns map[string]map[string]bool
	// tables are the physical names of the base's tables in the archive.
	tables map[string]bool
	// dedupe are the time series that keep one record per time and series
	// (M7-D07 Dedupe), by physical name.
	dedupe map[string]dedupeTable
	// key makes the new record ids of this fork (recordID).
	key [32]byte
	// nulls are the COPY columns of a deskdb table loaded as NULL (forkNull).
	nulls map[string][]int
	// err is the first error of a lazily made id.
	err error
}

// dedupeTable is a time series whose record id is made from the time and the
// series values (timeseries.IDForSeries), so that ingesting a reading again
// finds its record. A fork keeps such an id, which is already right for the
// copy, unless a series value is a reference, which the fork changes: then
// the id is made again from the new values.
type dedupeTable struct {
	// columns and types are those of the series fields, in the table's order.
	columns, types []string
}

// remakes reports whether the ids of the table are made again in a fork.
func (d dedupeTable) remakes() bool {
	return slices.Contains(d.types, refFieldType)
}

// lineRule is what a fork does to the COPY lines of one table.
type lineRule struct {
	// whole rewrites every column; otherwise only cols.
	whole bool
	cols  []int
	nulls []int
	// refs are the columns of reference fields: record ids of the base.
	refs []int
	// idCol is the id column of a base table, whose every value is a new
	// record id; -1 for none (also for a Dedupe time series whose ids stay).
	idCol int
	// series are, for a Dedupe time series whose ids are made again, the
	// columns of the series fields and their types; seriesIDs is set then.
	series     []int
	seriesType []string
	seriesIDs  bool
	// base is set for the rows of deskdb.bases, whose schema_name is unique
	// and must not clash with the source base's while the rows are loaded.
	base bool
}

// rule is the rule for the rows of a deskdb table, which are rewritten whole.
func (f *forkState) rule(schema, table string) lineRule {
	return lineRule{whole: true, idCol: -1, nulls: f.nulls[table], base: schema == "deskdb" && table == "bases"}
}

// tableRule returns the line rewrite for the rows of a table of the base's
// schema: the id column gets new ids, the columns of fields that hold ids are
// rewritten, everything else stays as it is.
func (f *forkState) tableRule(h copyHeader) func([]byte) []byte {
	r := lineRule{idCol: -1}
	table := f.parentOf(h.table)
	dd, isDedupe := f.dedupe[table]
	at := map[string]int{}
	for i, c := range h.columns {
		at[c] = i
		switch {
		case c == "id":
			if !isDedupe || dd.remakes() {
				r.idCol = i
			}
		case f.refColumns[table][c]:
			r.refs = append(r.refs, i)
		case f.idColumns[table][c]:
			r.cols = append(r.cols, i)
		}
	}
	if isDedupe && dd.remakes() && r.idCol >= 0 {
		r.seriesIDs = true
		for j, c := range dd.columns {
			i, ok := at[c]
			if !ok {
				i = -1
			}
			r.series = append(r.series, i)
			r.seriesType = append(r.seriesType, dd.types[j])
		}
	}
	return func(b []byte) []byte { return f.line(b, r) }
}

// parentOf returns the physical name of the table whose rows a COPY block of
// the base schema holds: the table itself, or the parent of a partition.
func (f *forkState) parentOf(table string) string {
	if f.tables[table] {
		return table
	}
	if loc := partitionSuffix.FindStringIndex(table); loc != nil && f.tables[table[:loc[0]]] {
		return table[:loc[0]]
	}
	return table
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
	for _, i := range r.refs {
		if i < len(fields) && string(fields[i]) != `\N` {
			fields[i] = f.newRecordID(fields[i])
		}
	}
	if r.idCol >= 0 && r.idCol < len(fields) {
		if r.seriesIDs {
			fields[r.idCol] = f.seriesRecordID(fields, r)
		} else {
			fields[r.idCol] = f.newRecordID(fields[r.idCol])
		}
	}
	for _, i := range r.cols {
		if i < len(fields) {
			fields[i] = f.rewrite(fields[i])
		}
	}
	return bytes.Join(fields, []byte{'\t'})
}

// newRecordID gives the id of a row of a base table, or a reference to one,
// its new value, and remembers it for the deskdb rows that refer to it.
func (f *forkState) newRecordID(b []byte) []byte {
	id, err := uuid.ParseBytes(b)
	if err != nil {
		return b
	}
	n, ok := f.ids[id]
	if !ok {
		n = f.recordID(id)
		f.ids[id] = n
	}
	return []byte(n.String())
}

// recordID is the new id of a record: the first eight bytes of the old one
// (the time of a UUIDv7) and eight bytes from an HMAC of it with the fork's
// key, with the variant bits. The same old id always gets the same new one,
// whichever of a reference and its record is loaded first.
func (f *forkState) recordID(old uuid.UUID) uuid.UUID {
	mac := hmac.New(sha256.New, f.key[:])
	mac.Write(old[:])
	sum := mac.Sum(nil)
	var n uuid.UUID
	copy(n[:8], old[:8])
	copy(n[8:], sum[:8])
	n[8] = n[8]&0x3f | 0x80
	return n
}

// seriesRecordID makes the id of a reading of a Dedupe time series again from
// its time (the millisecond in its old id) and its series values as the fork
// loads them, the way an ingest makes it (records.seriesIDs: the canonical
// JSON of each value), and remembers it for the deskdb rows. The reference
// columns of fields are already rewritten.
func (f *forkState) seriesRecordID(fields [][]byte, r lineRule) []byte {
	b := fields[r.idCol]
	old, err := uuid.ParseBytes(b)
	if err != nil {
		return b
	}
	if n, ok := f.ids[old]; ok {
		return []byte(n.String())
	}
	series := make([]any, len(r.series))
	for j, i := range r.series {
		if i < 0 || i >= len(fields) || string(fields[i]) == `\N` {
			continue
		}
		v := copyValue(fields[i])
		switch r.seriesType[j] {
		case string(fieldtypes.Number):
			series[j] = json.RawMessage(v)
		default: // text, single select (an option id) and reference: a JSON string
			raw, err := json.Marshal(v)
			if err != nil {
				return b
			}
			series[j] = json.RawMessage(raw)
		}
	}
	n := timeseries.IDForSeries(timeseries.TimeOf(old), series)
	f.ids[old] = n
	return []byte(n.String())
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

// scanFork reads the archive once and decides the new id of everything the
// deskdb rows and the files of the archive create. Record ids follow while
// the rows load (newRecordID).
func scanFork(src io.ReadSeeker, m Manifest, workspace uuid.UUID, sums map[string]EntryInfo) (*forkState, error) {
	ar, err := openArchive(src, sums)
	if err != nil {
		return nil, err
	}
	defer ar.close()

	f := &forkState{ids: map[uuid.UUID]uuid.UUID{}, oldBase: m.Scope.BaseID, newWorkspace: workspace}
	if _, err := rand.Read(f.key[:]); err != nil {
		return nil, err
	}
	found := map[uuid.UUID]bool{}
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
	type fieldRow struct{ id, table, column, typ string }
	var fieldRows []fieldRow
	type seriesRow struct {
		table  string
		series []string
	}
	var dedupeRows []seriesRow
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
			case "bases":
				if wsCol >= 0 && wsCol < len(fields) {
					if id, err := uuid.ParseBytes(fields[wsCol]); err == nil {
						f.oldWorkspace = id
					}
				}
			case "tables":
				tablePhys[get(fields, "id")] = get(fields, "physical_name")
				if get(fields, "storage_kind") == "time_series" && get(fields, "dedupe") == "t" {
					dedupeRows = append(dedupeRows, seriesRow{get(fields, "id"), uuidArray(get(fields, "series_field_ids"))})
				}
			case "fields":
				fieldRows = append(fieldRows, fieldRow{get(fields, "id"), get(fields, "table_id"), get(fields, "physical_name"), get(fields, "type")})
			}
			data = data[i+1:]
		}
		carry = append([]byte(nil), data...)
	}

	for {
		h, err := ar.next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		switch {
		case strings.HasPrefix(h.Name, dataDir+"deskdb/"):
			parts := strings.Split(strings.TrimPrefix(h.Name, dataDir+"deskdb/"), "/")
			if len(parts) != 2 {
				return nil, corrupt("bad data entry %s", h.Name)
			}
			table, err := url.PathUnescape(parts[0])
			if err != nil {
				return nil, corrupt("bad data entry %s", h.Name)
			}
			if table != current {
				carry = nil
				current = table
				idCol, wsCol = -1, -1
				colIdx = map[string]int{}
				for i, c := range deskdb[table] {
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
				if err := ar.discard(); err != nil {
					return nil, err
				}
				continue
			}
			data, err := io.ReadAll(ar.chunks(h, h.Name))
			if err != nil {
				return nil, err
			}
			feed(table, data)
		case strings.HasPrefix(h.Name, filesDir):
			_, name, ok := strings.Cut(strings.TrimPrefix(h.Name, filesDir), "/")
			if ok {
				if id, err := uuid.Parse(strings.TrimSuffix(name, ".png")); err == nil {
					found[id] = true
				}
			}
			if err := ar.discard(); err != nil {
				return nil, err
			}
		case h.Name == s3KeysName:
			var keys S3Keys
			if err := readJSON(ar.tr, h.Size, &keys); err != nil {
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
		default:
			if err := ar.discard(); err != nil {
				return nil, err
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
	f.idColumns, f.refColumns = map[string]map[string]bool{}, map[string]map[string]bool{}
	f.tables = map[string]bool{}
	for _, phys := range tablePhys {
		f.tables[phys] = true
	}
	byID := map[string]fieldRow{}
	for _, fr := range fieldRows {
		byID[fr.id] = fr
		if !idFieldTypes[fr.typ] {
			continue
		}
		phys := tablePhys[fr.table]
		cols := f.idColumns
		if fr.typ == refFieldType {
			cols = f.refColumns
		}
		if cols[phys] == nil {
			cols[phys] = map[string]bool{}
		}
		cols[phys][fr.column] = true
	}
	f.dedupe = map[string]dedupeTable{}
	for _, d := range dedupeRows {
		var dt dedupeTable
		for _, id := range d.series {
			fr := byID[id]
			dt.columns = append(dt.columns, fr.column)
			dt.types = append(dt.types, fr.typ)
		}
		f.dedupe[tablePhys[d.table]] = dt
	}
	f.nulls = map[string][]int{}
	for table, names := range forkNull {
		for i, c := range deskdb[table] {
			for _, n := range names {
				if c == n {
					f.nulls[table] = append(f.nulls[table], i)
				}
			}
		}
	}
	return f, nil
}

// uuidArray reads a uuid[] in PostgreSQL's text form ({a,b}).
func uuidArray(s string) []string {
	s = strings.TrimSuffix(strings.TrimPrefix(s, "{"), "}")
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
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
