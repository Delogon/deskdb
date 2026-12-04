package backup

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/db"
)

// Restore loads an archive into the database of the engine. An instance
// archive needs an empty database (or ForceReplace) and no running server;
// everything the database gets, from the migrations to the last row, happens
// in one transaction. A base archive adds the base's schema to a running
// instance. Migrations newer than the archive run afterwards.
func (e *Engine) Restore(ctx context.Context, src io.ReadSeeker, opts RestoreOptions) (*RestoreResult, error) {
	plan := opts.Plan
	if plan == nil {
		var err error
		if plan, err = e.Preflight(ctx, src, opts); err != nil {
			return nil, err
		}
	}
	m := plan.Manifest
	instance := m.Scope.Kind == "instance"
	if instance && (opts.Replace || opts.Fork != nil) {
		return nil, errors.New("restore: Replace and Fork need a base archive")
	}
	var fork *forkState
	if opts.Fork != nil {
		var err error
		if fork, err = scanFork(src, m, opts.Fork.Workspace); err != nil {
			return nil, err
		}
		fork.schemaFrom, fork.schemaTo = m.Scope.SchemaName, targetSchemaOf(m, opts)
	}

	var baseSchemas []string
	var hasDeskdb bool
	if instance {
		release, pid, err := lockExclusive(ctx, e.Pool)
		if err != nil {
			return nil, err
		}
		defer release()
		if err := ensureNoServer(ctx, e.Pool, pid); err != nil {
			return nil, err
		}
		state, bases, err := e.targetState(ctx)
		if err != nil {
			return nil, err
		}
		if state == stateInUse && !opts.ForceReplace {
			return nil, ErrTargetInUse
		}
		baseSchemas, hasDeskdb = bases, state != stateEmpty
	}

	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("restore: rewind archive: %w", err)
	}
	gz, err := gzip.NewReader(src)
	if err != nil {
		return nil, corrupt("not a gzip stream: %v", err)
	}
	defer func() { _ = gz.Close() }()

	conn, err := e.Pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("restore: connect: %w", err)
	}
	defer conn.Release()
	tx, err := conn.Conn().Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("restore: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	l := &loader{
		e: e, tx: tx, plan: plan, opts: opts, tr: tar.NewReader(gz),
		oldSchemas: baseSchemas, hasDeskdb: hasDeskdb,
		sums: map[string]EntryInfo{}, rows: map[string]int64{},
		dumps: map[string]SchemaDump{}, loadedTables: map[string]bool{}, fork: fork,
	}
	switch {
	case opts.Replace:
		l.skip = replaceSkip
	case opts.Fork != nil:
		l.skip = forkSkip
	}
	for _, en := range plan.Trailer.Entries {
		l.sums[en.Name] = en
	}
	for _, t := range plan.Trailer.Tables {
		l.rows[t.Schema+"/"+t.Table] = t.Rows
	}
	defer l.closeRoot()
	if err := l.run(ctx); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("restore: commit: %w", err)
	}

	result := &RestoreResult{Manifest: m, Rows: l.loadedRows, Files: l.files, Dropped: l.dropped}
	switch {
	case opts.Replace:
		result.BaseID = m.Scope.BaseID
	case fork != nil:
		result.BaseID = fork.newBase
		if l.e.Backend == "s3" {
			result.CopyFiles = fork.copyFiles()
		}
	}
	if instance {
		migrations, err := db.LoadMigrations()
		if err != nil {
			return result, err
		}
		result.AppliedMigrations, err = migrations.Apply(ctx, e.Pool)
		if err != nil {
			return result, fmt.Errorf("restore: the data is restored but the newer migrations failed: %w", err)
		}
		// An archive from an older data layout is upgraded to this build's.
		if _, _, err := db.UpgradeLayout(ctx, e.Pool); err != nil {
			return result, fmt.Errorf("restore: the data is restored but its layout could not be upgraded: %w", err)
		}
	}
	return result, nil
}

// copyTarget is where the rows of one archive table go.
type copyTarget struct {
	schema, table string
	origSchema    string
	columns       []string
}

type loader struct {
	e    *Engine
	tx   pgx.Tx
	plan *Plan
	opts RestoreOptions
	tr   *tar.Reader

	oldSchemas []string
	hasDeskdb  bool

	sums  map[string]EntryInfo
	rows  map[string]int64
	dumps map[string]SchemaDump

	loadedTables map[string]bool
	prepared     bool
	finished     bool
	targets      map[string]copyTarget
	trigTables   []string
	loadedRows   int64
	files        int
	root         *os.Root
	pending      *tar.Header

	// skip lists the deskdb tables whose archive rows are not loaded.
	skip    map[string]bool
	fork    *forkState
	dropped map[string]int64
}

// deskdbRows reports whether the rows of the deskdb schema are loaded: always
// for an instance, only on request for a base.
func (l *loader) deskdbRows() bool { return l.instance() || l.metadata() }

// metadata reports whether a base archive's deskdb rows are loaded.
func (l *loader) metadata() bool { return l.opts.Metadata || l.opts.Replace || l.opts.Fork != nil }

// skipped reports whether an archive entry is a chunk of a deskdb table that
// is not loaded.
func (l *loader) skipped(entry string) bool {
	if !l.deskdbRows() {
		return strings.HasPrefix(entry, dataDir+"deskdb/")
	}
	rest, ok := strings.CutPrefix(entry, dataDir+"deskdb/")
	if !ok {
		return false
	}
	table, _, _ := strings.Cut(rest, "/")
	name, err := url.PathUnescape(table)
	return err == nil && l.skip[name]
}

func (l *loader) manifest() Manifest { return l.plan.Manifest }
func (l *loader) instance() bool     { return l.manifest().Scope.Kind == "instance" }

// target maps a schema of the archive to the schema it is restored into.
func (l *loader) target(schema string) string {
	if l.instance() || schema == "deskdb" {
		return schema
	}
	return targetSchemaOf(l.manifest(), l.opts)
}

func (l *loader) exec(ctx context.Context, sql string, args ...any) error {
	if _, err := l.tx.Exec(ctx, sql, args...); err != nil {
		return fmt.Errorf("restore: %s: %w", firstLine(sql), err)
	}
	return nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 120 {
		s = s[:120] + "..."
	}
	return s
}

func (l *loader) next() (*tar.Header, error) {
	if l.pending != nil {
		h := l.pending
		l.pending = nil
		return h, nil
	}
	return l.tr.Next()
}

func (l *loader) run(ctx context.Context) error {
	for _, s := range []string{
		"SET LOCAL statement_timeout = 0",
		"SET LOCAL idle_in_transaction_session_timeout = 0",
	} {
		if err := l.exec(ctx, s); err != nil {
			return err
		}
	}
	for {
		h, err := l.next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return corrupt("%v", err)
		}
		switch {
		case h.Name == manifestName || h.Name == s3KeysName:
			if _, err := io.Copy(io.Discard, l.tr); err != nil {
				return corrupt("%v", err)
			}
		case h.Name == trailerName:
			if err := l.finish(ctx); err != nil {
				return err
			}
			if _, err := io.Copy(io.Discard, l.tr); err != nil {
				return corrupt("%v", err)
			}
		case strings.HasPrefix(h.Name, schemaDir):
			var d SchemaDump
			if l.fork != nil {
				raw, err := io.ReadAll(io.LimitReader(l.tr, maxJSONEntry))
				if err != nil {
					return corrupt("%v", err)
				}
				if err := json.Unmarshal(l.fork.rewrite(raw), &d); err != nil {
					return corrupt("%v", err)
				}
			} else if err := readJSON(l.tr, h.Size, &d); err != nil {
				return err
			}
			l.dumps[d.Name] = d
		case strings.HasPrefix(h.Name, dataDir):
			if err := l.prepare(ctx); err != nil {
				return err
			}
			if l.skipped(h.Name) {
				if _, err := io.Copy(io.Discard, l.tr); err != nil {
					return corrupt("%v", err)
				}
				continue
			}
			if err := l.loadTable(ctx, h); err != nil {
				return err
			}
		case strings.HasPrefix(h.Name, filesDir):
			if err := l.finish(ctx); err != nil {
				return err
			}
			if l.opts.SkipAttachments {
				if _, err := io.Copy(io.Discard, l.tr); err != nil {
					return corrupt("%v", err)
				}
				continue
			}
			if err := l.writeFile(h); err != nil {
				return err
			}
		default:
			return corrupt("unknown entry %s", h.Name)
		}
	}
	if !l.finished {
		return corrupt("the archive ended without a trailer")
	}
	return nil
}

// prepare creates everything the data goes into: the deskdb schema through
// the migrations, and the base schemas and their tables.
func (l *loader) prepare(ctx context.Context) error {
	if l.prepared {
		return nil
	}
	l.prepared = true
	m := l.manifest()
	for _, s := range m.Schemas {
		if _, ok := l.dumps[s]; !ok {
			return corrupt("the schema description of %s is missing", s)
		}
	}
	l.targets = map[string]copyTarget{}

	if l.instance() {
		for _, s := range l.oldSchemas {
			if err := l.exec(ctx, "DROP SCHEMA "+quoteIdent(s)+" CASCADE"); err != nil {
				return err
			}
		}
		if l.hasDeskdb {
			if err := l.exec(ctx, "DROP SCHEMA deskdb CASCADE"); err != nil {
				return err
			}
		}
		migrations, err := db.LoadMigrations()
		if err != nil {
			return err
		}
		if _, err := migrations.UpTo(m.MigrationVersion).ApplyTx(ctx, l.tx); err != nil {
			return fmt.Errorf("restore: migrate the target to version %d: %w", m.MigrationVersion, err)
		}
	}

	// The deskdb tables: the migrations created them, the archive fills them.
	var names []string
	for _, t := range m.Tables {
		if !l.deskdbRows() {
			break
		}
		names = append(names, quoteIdent("deskdb", t.Name))
		l.targets[dataPrefix("deskdb", t.Name)] = copyTarget{schema: "deskdb", table: t.Name, origSchema: "deskdb", columns: t.Columns}
	}
	if l.instance() && len(names) > 0 {
		if err := l.exec(ctx, "TRUNCATE "+strings.Join(names, ", ")); err != nil {
			return err
		}
	}
	// User triggers on deskdb tables (queue notifications, link and
	// history rules) must not run on archived rows.
	rows, err := l.tx.Query(ctx, `
		SELECT c.relname, t.tgname FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid
		WHERE c.relnamespace = 'deskdb'::regnamespace AND NOT t.tgisinternal AND c.relname = ANY($1) ORDER BY 1, 2`, trigCandidates(m.Tables, l.deskdbRows()))
	if err != nil {
		return fmt.Errorf("restore: list triggers: %w", err)
	}
	var stray []string
	for rows.Next() {
		var table, trigger string
		if err := rows.Scan(&table, &trigger); err != nil {
			rows.Close()
			return err
		}
		if n := len(l.trigTables); n == 0 || l.trigTables[n-1] != table {
			l.trigTables = append(l.trigTables, table)
		}
		if !restoringAware[table+"."+trigger] {
			stray = append(stray, table+"."+trigger)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if l.instance() {
		// Nothing else runs during an instance restore, so the triggers can
		// simply be switched off.
		for _, n := range l.trigTables {
			if err := l.exec(ctx, "ALTER TABLE "+quoteIdent("deskdb", n)+" DISABLE TRIGGER USER"); err != nil {
				return err
			}
		}
	} else if len(l.trigTables) > 0 {
		// A base restore shares these tables with every other workspace:
		// disabling a trigger would lock them until the restore commits. The
		// trigger functions step aside for this transaction instead (0040).
		if len(stray) > 0 {
			return fmt.Errorf("restore: the triggers %s do not check deskdb.restoring; add them to restoringAware in internal/backup/load.go once they do", strings.Join(stray, ", "))
		}
		if err := l.exec(ctx, "SELECT set_config('deskdb.restoring', 'on', true)"); err != nil {
			return err
		}
	}

	if l.opts.Replace {
		if err := l.replaceBegin(ctx); err != nil {
			return err
		}
	}

	for _, s := range m.Schemas {
		d := l.dumps[s]
		to := l.target(s)
		if err := l.exec(ctx, "CREATE SCHEMA "+quoteIdent(to)); err != nil {
			return err
		}
		for _, t := range d.Tables {
			if err := l.exec(ctx, createTableSQL(to, t)); err != nil {
				return err
			}
			l.targets[dataPrefix(s, t.Name)] = copyTarget{schema: to, table: t.Name, origSchema: s, columns: copyColumns(t)}
		}
	}
	return nil
}

// restoringAware are the triggers on deskdb tables whose functions return
// early while deskdb.restoring is on (migration 0040). A base restore refuses
// to run when a table it loads has any other trigger.
var restoringAware = map[string]bool{
	"links.links_one_to_many":           true,
	"tables.tables_drop_record_history": true,
}

func trigCandidates(ts []TableInfo, include bool) []string {
	out := []string{}
	if !include {
		return out
	}
	for _, t := range ts {
		out = append(out, t.Name)
	}
	return out
}

// entryReader checks each tar entry against the trailer while it is read.
type entryReader struct {
	l      *loader
	prefix string
	name   string
	h      hash.Hash
	done   bool
}

func (r *entryReader) begin(name string) {
	r.name = name
	r.h = sha256.New()
}

func (r *entryReader) end() error {
	want, ok := r.l.sums[r.name]
	if !ok {
		return corrupt("entry %s is not in the trailer", r.name)
	}
	if hex.EncodeToString(r.h.Sum(nil)) != want.SHA256 {
		return corrupt("checksum mismatch for %s", r.name)
	}
	return nil
}

// Read serves the chunks of one table as a single stream and stops at the
// first entry of another table, which it leaves for the main loop.
func (r *entryReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	for {
		n, err := r.l.tr.Read(p)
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
		h, err := r.l.tr.Next()
		if errors.Is(err, io.EOF) {
			r.done = true
			return 0, io.EOF
		}
		if err != nil {
			return 0, corrupt("%v", err)
		}
		if !strings.HasPrefix(h.Name, r.prefix) {
			r.l.pending = h
			r.done = true
			return 0, io.EOF
		}
		r.begin(h.Name)
	}
}

func (l *loader) loadTable(ctx context.Context, first *tar.Header) error {
	prefix := first.Name[:strings.LastIndexByte(first.Name, '/')+1]
	t, ok := l.targets[prefix]
	if !ok {
		return corrupt("data entry %s belongs to no table of the archive", first.Name)
	}
	if _, err := url.PathUnescape(prefix); err != nil {
		return corrupt("bad entry name %s", first.Name)
	}
	r := &entryReader{l: l, prefix: prefix}
	r.begin(first.Name)
	sql := "COPY " + quoteIdent(t.schema, t.table) + " (" + quoteList(t.columns) + ") FROM STDIN"
	var in io.Reader = r
	if l.fork != nil {
		in = &lineReader{src: bufio.NewReaderSize(r, 1<<20), f: l.fork, rule: l.fork.rule(t.origSchema, t.table)}
	}
	tag, err := l.tx.Conn().PgConn().CopyFrom(ctx, in, sql)
	if err != nil {
		return fmt.Errorf("restore: load %s.%s: %w", t.schema, t.table, err)
	}
	if !r.done {
		return corrupt("the data of %s.%s ended early", t.schema, t.table)
	}
	want := l.rows[t.origSchema+"/"+t.table]
	if tag.RowsAffected() != want {
		return corrupt("%s.%s has %d rows in the archive but %d were loaded", t.schema, t.table, want, tag.RowsAffected())
	}
	l.loadedRows += want
	l.loadedTables[t.origSchema+"/"+t.table] = true
	if l.opts.Progress != nil {
		l.opts.Progress(l.loadedRows, l.plan.Rows)
	}
	return nil
}

// finish runs the steps that come after all the data is in: constraints,
// indexes and triggers of the base schemas, sequence values and the
// triggers of the deskdb tables.
func (l *loader) finish(ctx context.Context) error {
	if l.finished {
		return nil
	}
	if err := l.prepare(ctx); err != nil {
		return err
	}
	l.finished = true
	m := l.manifest()

	// Every table the trailer gives rows for must have been loaded.
	for _, t := range l.plan.Trailer.Tables {
		if t.Schema == "deskdb" && (!l.deskdbRows() || l.skip[t.Table]) {
			continue
		}
		if t.Rows > 0 && !l.hasData(t) {
			return corrupt("rows of %s.%s are missing", t.Schema, t.Table)
		}
	}

	for _, pass := range []func(string) bool{
		func(t string) bool { return t != "f" }, func(t string) bool { return t == "f" },
	} {
		for _, s := range m.Schemas {
			to := l.target(s)
			for _, t := range l.dumps[s].Tables {
				for _, c := range t.Constraints {
					if !pass(c.Type) {
						continue
					}
					sql := "ALTER TABLE " + quoteIdent(to, t.Name) + " ADD CONSTRAINT " + quoteIdent(c.Name) + " " + retarget(c.Def, s, to)
					if err := l.exec(ctx, sql); err != nil {
						return err
					}
				}
			}
		}
	}
	for _, s := range m.Schemas {
		to := l.target(s)
		for _, t := range l.dumps[s].Tables {
			for _, ix := range t.Indexes {
				if err := l.exec(ctx, retarget(ix.Def, s, to)); err != nil {
					return err
				}
			}
		}
	}
	for _, s := range m.Schemas {
		to := l.target(s)
		for _, t := range l.dumps[s].Tables {
			for _, tg := range t.Triggers {
				// The trigger of a field conversion is useless without the
				// conversion's row, which a base archive never holds. Base
				// archives written before the dump left it out still have it.
				if !l.instance() && strings.Contains(tg.Def, " "+conversionFunction+"(") {
					continue
				}
				if err := l.exec(ctx, retarget(tg.Def, s, to)); err != nil {
					return err
				}
			}
		}
	}

	for _, sv := range l.plan.Trailer.Sequences {
		if sv.Schema == "deskdb" && !l.instance() {
			continue
		}
		if err := l.setSequence(ctx, l.target(sv.Schema), sv.Table, sv.Column, sv.LastValue, sv.IsCalled); err != nil {
			return err
		}
	}
	if !l.instance() {
		if err := l.bumpSequences(ctx); err != nil {
			return err
		}
	}
	if !l.instance() {
		// The rest of the database is at this build's data layout; bring the
		// base's rows up to it, before rows a Replace keeps are put back.
		base := m.Scope.BaseID
		if l.fork != nil {
			base = l.fork.newBase
		}
		if err := db.UpgradeBaseLayout(ctx, l.tx, m.Layout(), db.LayoutScope{Base: base, Schema: l.target(m.Scope.SchemaName)}); err != nil {
			return fmt.Errorf("restore: %w", err)
		}
	}
	if l.opts.Replace {
		if err := l.replaceEnd(ctx); err != nil {
			return err
		}
	}
	if l.instance() {
		for _, n := range l.trigTables {
			if err := l.exec(ctx, "ALTER TABLE "+quoteIdent("deskdb", n)+" ENABLE TRIGGER USER"); err != nil {
				return err
			}
		}
	} else if len(l.trigTables) > 0 {
		if err := l.exec(ctx, "SELECT set_config('deskdb.restoring', 'off', true)"); err != nil {
			return err
		}
	}
	if !l.instance() && l.metadata() && l.target(m.Scope.SchemaName) != m.Scope.SchemaName {
		id := m.Scope.BaseID
		if l.fork != nil {
			id = l.fork.newBase
		}
		if err := l.exec(ctx, "UPDATE deskdb.bases SET schema_name = $2 WHERE id = $1", id, l.target(m.Scope.SchemaName)); err != nil {
			return err
		}
	}
	if l.opts.PostLoad != nil && !l.instance() {
		info := LoadInfo{BaseID: m.Scope.BaseID, Schema: l.target(m.Scope.SchemaName), Dropped: l.dropped}
		if l.fork != nil {
			info.BaseID = l.fork.newBase
		}
		if err := l.tx.QueryRow(ctx, "SELECT workspace_id FROM deskdb.bases WHERE id = $1", info.BaseID).Scan(&info.WorkspaceID); err != nil {
			return fmt.Errorf("restore: read restored base: %w", err)
		}
		if err := l.opts.PostLoad(ctx, l.tx, info); err != nil {
			return err
		}
	}
	if !l.instance() && l.metadata() {
		base := m.Scope.BaseID
		if l.fork != nil {
			base = l.fork.newBase
		}
		if err := l.recreateTrash(ctx, base); err != nil {
			return err
		}
	}
	return nil
}

// recreateTrash gives the tables, fields and views that were in the trash when
// the archive was written a trash entry again, so that they can be restored or
// purged: the trash is instance data and not part of a base archive. The
// entries start a fresh trash period. Existing entries are left as they are.
func (l *loader) recreateTrash(ctx context.Context, base uuid.UUID) error {
	var ws uuid.UUID
	if err := l.tx.QueryRow(ctx, "SELECT workspace_id FROM deskdb.bases WHERE id = $1", base).Scan(&ws); err != nil {
		return fmt.Errorf("restore: read restored base: %w", err)
	}
	// Who deleted it, if the account still exists; otherwise the actor of
	// the restore, otherwise a workspace owner.
	deleter := func(col string) string {
		return `COALESCE((SELECT u.id FROM deskdb.users u WHERE u.id = ` + col + `), $3::uuid,
			(SELECT m.user_id FROM deskdb.memberships m WHERE m.workspace_id = $2 ORDER BY m.role = 'owner' DESC, m.created_at LIMIT 1))`
	}
	for _, sql := range []string{
		`SELECT 'table', t.id, t.base_id, t.name, ` + deleter("t.deleted_by") + `, NULL::uuid
		 FROM deskdb.tables t WHERE t.base_id = $1 AND t.deleted_at IS NOT NULL`,
		`SELECT 'field', f.id, f.table_id, f.name, ` + deleter("f.deleted_by") + `, NULL::uuid
		 FROM deskdb.fields f JOIN deskdb.tables t ON t.id = f.table_id
		 WHERE t.base_id = $1 AND f.deleted_at IS NOT NULL`,
		`SELECT 'view', v.id, v.table_id, v.name, ` + deleter("v.owner_user_id") + `, v.owner_user_id
		 FROM deskdb.views v JOIN deskdb.tables t ON t.id = v.table_id
		 WHERE t.base_id = $1 AND v.deleted_at IS NOT NULL`,
	} {
		_, err := l.tx.Exec(ctx, `
			INSERT INTO deskdb.trash (workspace_id, kind, object_id, parent_id, label, snapshot, deleted_by, owner_user_id)
			SELECT $2, d.kind, d.id, d.parent, left(d.label, 256), '{}'::jsonb, d.deleter, d.owner
			FROM (`+sql+`) AS d(kind, id, parent, label, deleter, owner)
			WHERE d.deleter IS NOT NULL
			ON CONFLICT (kind, object_id) DO NOTHING`, base, ws, l.opts.Actor)
		if err != nil {
			return fmt.Errorf("restore: recreate trash entries: %w", err)
		}
	}
	return nil
}

func (l *loader) hasData(t TableRows) bool {
	_, ok := l.loadedTables[t.Schema+"/"+t.Table]
	return ok
}

func (l *loader) setSequence(ctx context.Context, schema, table, column string, last int64, called bool) error {
	var set *int64
	err := l.tx.QueryRow(ctx, `SELECT setval(pg_get_serial_sequence($1, $2), $3, $4)`,
		quoteIdent(schema, table), column, last, called).Scan(&set)
	if err != nil {
		return fmt.Errorf("restore: reset sequence of %s.%s.%s: %w", schema, table, column, err)
	}
	return nil
}

// bumpSequences moves the sequences of the deskdb tables that a base archive
// filled past the highest id it inserted, without ever moving one back.
func (l *loader) bumpSequences(ctx context.Context) error {
	if !l.metadata() {
		return nil
	}
	for _, sv := range l.plan.Trailer.Sequences {
		if sv.Schema != "deskdb" {
			continue
		}
		var seq string
		if err := l.tx.QueryRow(ctx, `SELECT pg_get_serial_sequence($1, $2)`, quoteIdent(sv.Schema, sv.Table), sv.Column).Scan(&seq); err != nil {
			return fmt.Errorf("restore: find sequence: %w", err)
		}
		var highest *int64
		if err := l.tx.QueryRow(ctx, `SELECT max(`+quoteIdent(sv.Column)+`) FROM `+quoteIdent(sv.Schema, sv.Table)).Scan(&highest); err != nil {
			return fmt.Errorf("restore: read highest id: %w", err)
		}
		if highest == nil {
			continue
		}
		var last int64
		var called bool
		if err := l.tx.QueryRow(ctx, `SELECT last_value, is_called FROM `+seq).Scan(&last, &called); err != nil {
			return fmt.Errorf("restore: read sequence: %w", err)
		}
		if !called || last < *highest {
			if _, err := l.tx.Exec(ctx, `SELECT setval($1::regclass, $2, true)`, seq, *highest); err != nil {
				return fmt.Errorf("restore: move sequence: %w", err)
			}
		}
	}
	return nil
}

// writeFile stores one attachment file of the archive. The key was written
// by a server, but the archive is input like any other, so it is checked.
func (l *loader) writeFile(h *tar.Header) error {
	key := strings.TrimPrefix(h.Name, filesDir)
	if !fs.ValidPath(key) || path.Clean(key) != key || key == "." {
		return corrupt("unsafe attachment key %q", key)
	}
	if l.fork != nil {
		key = l.fork.fileKey(key)
	}
	if l.root == nil {
		if err := os.MkdirAll(l.e.attachmentsRoot(), 0o700); err != nil {
			return fmt.Errorf("restore: create attachment directory: %w", err)
		}
		root, err := os.OpenRoot(l.e.attachmentsRoot())
		if err != nil {
			return fmt.Errorf("restore: open attachment directory: %w", err)
		}
		l.root = root
	}
	local := filepath.FromSlash(key)
	if dir := filepath.Dir(local); dir != "." {
		if err := l.root.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("restore: create %s: %w", dir, err)
		}
	}
	f, err := l.root.OpenFile(local, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("restore: create attachment %s: %w", key, err)
	}
	sum := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(f, sum), l.tr)
	if err := errors.Join(copyErr, f.Close()); err != nil {
		return fmt.Errorf("restore: write attachment %s: %w", key, err)
	}
	if want, ok := l.sums[h.Name]; !ok || want.SHA256 != hex.EncodeToString(sum.Sum(nil)) {
		return corrupt("checksum mismatch for %s", h.Name)
	}
	l.files++
	return nil
}

func (l *loader) closeRoot() {
	if l.root != nil {
		_ = l.root.Close()
	}
}
