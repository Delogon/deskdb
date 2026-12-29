package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

// ------------------------------------------------------------- base

func (e *Engine) restoreBase(ctx context.Context, src io.ReadSeeker, plan *Plan, opts RestoreOptions, tools *pgtools.Tools, sums map[string]EntryInfo) (*RestoreResult, error) {
	m := plan.Manifest
	var fork *forkState
	if opts.Fork != nil {
		var err error
		if fork, err = scanFork(src, m, opts.Fork.Workspace, sums); err != nil {
			return nil, err
		}
		fork.schemaFrom, fork.schemaTo = m.Scope.SchemaName, targetSchemaOf(m, opts)
	}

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
		e: e, tx: tx, plan: plan, opts: opts, src: src, tools: tools, sums: sums,
		rows: map[string]int64{}, loadedTables: map[string]bool{}, fork: fork,
		conversions: map[string]string{}, files: fileWriter{store: e.localFiles(), sums: sums, fork: fork},
	}
	switch {
	case opts.Replace:
		l.skip = replaceSkip
	case opts.Fork != nil:
		l.skip = forkSkip
	}
	for _, t := range plan.Trailer.Tables {
		l.rows[t.Schema+"/"+t.Table] = t.Rows
	}
	if err := l.run(ctx); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("restore: commit: %w", err)
	}

	result := &RestoreResult{Manifest: m, Rows: l.loadedRows, Files: l.files.files, Dropped: l.dropped}
	if len(l.sideSkipped) > 0 {
		for _, t := range l.sideSkipped {
			result.SideTablesSkipped = append(result.SideTablesSkipped, l.schema()+"."+t)
		}
		result.Notes = append(result.Notes, vectorNote(result.SideTablesSkipped))
	}
	switch {
	case opts.Replace:
		result.BaseID = m.Scope.BaseID
	case fork != nil:
		result.BaseID = fork.newBase
		if l.e.s3Files() {
			result.CopyFiles = fork.copyFiles()
		}
	}
	return result, nil
}

type loader struct {
	e     *Engine
	tx    pgx.Tx
	plan  *Plan
	opts  RestoreOptions
	src   io.ReadSeeker
	tools *pgtools.Tools
	sums  map[string]EntryInfo
	rows  map[string]int64

	loadedTables map[string]bool
	trigTables   []string
	loadedRows   int64
	files        fileWriter

	// skip lists the deskdb tables whose archive rows are not loaded.
	skip    map[string]bool
	fork    *forkState
	dropped map[string]int64
	// conversions maps the id of each field conversion that ran when the
	// archive was written (and, in a fork, its new id) to its new column.
	conversions map[string]string

	// M7-D06: noVector is true when the target has no pgvector; the side
	// tables of the archive are then left out, and skippedSide collects their
	// names.
	noVector    bool
	skippedSide map[string]bool
	sideSkipped []string
}

// metadata reports whether a base archive's deskdb rows are loaded.
func (l *loader) metadata() bool { return l.opts.Metadata || l.opts.Replace || l.opts.Fork != nil }

func (l *loader) manifest() Manifest { return l.plan.Manifest }

// schema is the schema the base is restored into.
func (l *loader) schema() string { return targetSchemaOf(l.manifest(), l.opts) }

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

// run restores a base archive: the schema's tables (pre-data), their rows
// (data), the base's deskdb rows and files, the constraints, indexes and
// triggers (post-data), then the steps that need everything in place.
func (l *loader) run(ctx context.Context) error {
	l.skippedSide = map[string]bool{}
	l.noVector = !l.e.vectorTarget(ctx)
	if err := db.SetLocalTimeouts(ctx, l.tx, 0, db.KeepTimeout); err != nil {
		return fmt.Errorf("restore: set timeouts: %w", err)
	}
	if err := l.exec(ctx, "SET LOCAL idle_in_transaction_session_timeout = 0"); err != nil {
		return err
	}
	if err := l.prepare(ctx); err != nil {
		return err
	}
	if err := l.section(ctx, "pre-data"); err != nil {
		return err
	}
	if err := l.section(ctx, "data"); err != nil {
		return err
	}
	if err := l.loadRest(ctx); err != nil {
		return err
	}
	if err := l.section(ctx, "post-data"); err != nil {
		return err
	}
	return l.finish(ctx)
}

// prepare readies the transaction for the base's rows.
func (l *loader) prepare(ctx context.Context) error {
	m := l.manifest()
	if l.metadata() {
		// User triggers on deskdb tables (link and history rules) must not
		// run on archived rows. These tables are shared with every other
		// workspace: disabling a trigger would lock them until the restore
		// commits, so the trigger functions step aside for this transaction
		// instead (0040).
		names := make([]string, 0, len(m.Tables))
		for _, t := range m.Tables {
			names = append(names, t.Name)
		}
		rows, err := l.tx.Query(ctx, `
			SELECT c.relname, t.tgname FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid
			WHERE c.relnamespace = 'deskdb'::regnamespace AND NOT t.tgisinternal AND c.relname = ANY($1) ORDER BY 1, 2`, names)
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
		if len(stray) > 0 {
			return fmt.Errorf("restore: the triggers %s do not check deskdb.restoring; add them to restoringAware in internal/backup/loader.go once they do", strings.Join(stray, ", "))
		}
		if len(l.trigTables) > 0 {
			if err := l.exec(ctx, "SELECT set_config('deskdb.restoring', 'on', true)"); err != nil {
				return err
			}
		}
	}
	if l.opts.Replace {
		return l.replaceBegin(ctx)
	}
	return nil
}

// restoringAware are the triggers on deskdb tables whose functions return
// early while deskdb.restoring is on (migration 0040), and those that must run
// during a restore. A base restore refuses to run when a table it loads has
// any other trigger.
var restoringAware = map[string]bool{
	// PC03: they change no row of a base. They note that its read connections
	// need new views, which a restore over the base makes true.
	"bases.pg_read_changed": true, "tables.pg_read_changed": true, "fields.pg_read_changed": true,
	"base_roles.pg_read_changed": true, "table_access.pg_read_changed": true, "field_access.pg_read_changed": true,

	"links.links_one_to_many":           true,
	"tables.tables_drop_record_history": true,
}

// section runs one section of the dump's SQL script in the transaction.
//
// The structure sections create the base's schema, tables and indexes; they run
// as deskdb_bases so that it owns them (M5-S09). The data section loads rows
// into tables that deskdb_bases owns, which the connection's role may do as a
// member.
func (l *loader) section(ctx context.Context, section string) error {
	if section != "data" {
		if err := db.SetBasesRole(ctx, l.tx); err != nil {
			return fmt.Errorf("restore: %w", err)
		}
		defer func() { _ = db.ResetRole(context.WithoutCancel(ctx), l.tx) }()
	}
	ar, err := openArchive(l.src, l.sums)
	if err != nil {
		return err
	}
	defer ar.close()
	dump, err := ar.dump()
	if err != nil {
		return err
	}
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := l.tools.Script(ctx, pw, dump, pgtools.RestoreOptions{Section: section})
		pw.CloseWithError(err)
		done <- err
	}()
	runner := &scriptRunner{tx: l.tx, stmt: l.statement, copy: l.copyRows}
	runErr := runner.run(ctx, pr)
	// Stop pg_restore if the script failed half way.
	_ = pr.CloseWithError(errors.New("restore: the script was not read to its end"))
	scriptErr := <-done
	if runErr != nil {
		if scriptErr != nil && errors.Is(runErr, scriptErr) {
			return fmt.Errorf("restore: pg_restore (%s): %w", section, scriptErr)
		}
		return fmt.Errorf("%w (section %s)", runErr, section)
	}
	if scriptErr != nil {
		return fmt.Errorf("restore: pg_restore (%s): %w", section, scriptErr)
	}
	return nil
}

// statement adapts a statement of the script to the target: the schema's new
// name and, in a fork, the new ids. A statement of a vector side table that the
// target cannot hold becomes empty (M7-D06).
func (l *loader) statement(stmt string) string {
	if l.skipsVector(stmt) {
		return ""
	}
	if l.fork != nil {
		stmt = string(l.fork.rewrite([]byte(stmt)))
	}
	return renameSchema(stmt, l.manifest().Scope.SchemaName, l.schema())
}

// renameSchema replaces the schema name where it stands as a whole name, bare
// or quoted. The name of a base schema is a random token, so it does not
// otherwise occur in the DDL.
func renameSchema(stmt, from, to string) string {
	if from == to {
		return stmt
	}
	target := sqlbuilder.Ident(to)
	if isPlainIdent(to) {
		target = to
	}
	stmt = strings.ReplaceAll(stmt, sqlbuilder.Ident(from), target)
	if !isPlainIdent(from) {
		return stmt
	}
	var b strings.Builder
	for i := 0; i < len(stmt); {
		j := strings.Index(stmt[i:], from)
		if j < 0 {
			b.WriteString(stmt[i:])
			break
		}
		j += i
		end := j + len(from)
		if (j == 0 || !isIdentByte(stmt[j-1])) && (end == len(stmt) || !isIdentByte(stmt[end])) {
			b.WriteString(stmt[i:j])
			b.WriteString(target)
		} else {
			b.WriteString(stmt[i:end])
		}
		i = end
	}
	return b.String()
}

// isPlainIdent reports whether a name needs no quotes: lower case letters,
// digits and underscores, starting with "b_" so that it is no keyword.
func isPlainIdent(s string) bool {
	if !strings.HasPrefix(s, "b_") {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '_' && (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// copyRows loads the rows of one table of the base schema from the script.
func (l *loader) copyRows(ctx context.Context, h copyHeader, rows *copyRows) error {
	m := l.manifest()
	if h.schema != m.Scope.SchemaName {
		return corrupt("the dump holds rows of %s.%s, outside the base's schema", h.schema, h.table)
	}
	if l.skipsVectorCopy(h.table) {
		if _, err := io.Copy(io.Discard, rows); err != nil {
			return err
		}
		l.skippedSide[h.table] = true
		l.loadedTables[h.schema+"/"+h.table] = true
		return nil
	}
	table, columns := h.table, h.columns
	if l.fork != nil {
		rows.line = l.fork.tableRule(h)
		table = string(l.fork.rewrite([]byte(table)))
		columns = make([]string, len(h.columns))
		for i, c := range h.columns {
			columns[i] = string(l.fork.rewrite([]byte(c)))
		}
	}
	sql := "COPY " + sqlbuilder.Ident(l.schema(), table) + " (" + quoteList(columns) + ") FROM STDIN"
	tag, err := l.tx.Conn().PgConn().CopyFrom(ctx, rows, sql)
	if err != nil {
		return fmt.Errorf("restore: load %s.%s: %w", l.schema(), table, err)
	}
	if l.fork != nil && l.fork.err != nil {
		return l.fork.err
	}
	key := h.schema + "/" + h.table
	if want := l.rows[key]; tag.RowsAffected() != want {
		return corrupt("%s.%s has %d rows in the archive but %d were loaded", h.schema, h.table, want, tag.RowsAffected())
	}
	l.loaded(key, tag.RowsAffected())
	return nil
}

func (l *loader) loaded(key string, rows int64) {
	l.loadedRows += rows
	l.loadedTables[key] = true
	if l.opts.Progress != nil {
		l.opts.Progress(l.loadedRows, l.plan.Rows)
	}
}

// loadRest reads the archive past the dump: the base's deskdb rows and the
// attachment files.
func (l *loader) loadRest(ctx context.Context) error {
	ar, err := openArchive(l.src, l.sums)
	if err != nil {
		return err
	}
	defer ar.close()
	for {
		h, err := ar.next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		rest, isData := strings.CutPrefix(h.Name, dataDir+"deskdb/")
		switch {
		case isData:
			name, _, _ := strings.Cut(rest, "/")
			table, err := url.PathUnescape(name)
			if err != nil {
				return corrupt("bad entry name %s", h.Name)
			}
			if err := l.loadDeskdb(ctx, ar, h, table); err != nil {
				return err
			}
		case strings.HasPrefix(h.Name, filesDir):
			if l.opts.SkipAttachments {
				if err := ar.discard(); err != nil {
					return err
				}
				continue
			}
			if err := l.files.write(h, ar.tr); err != nil {
				return err
			}
		case h.Name == manifestName || h.Name == trailerName || h.Name == s3KeysName || strings.HasPrefix(h.Name, dumpDir):
			if err := ar.discard(); err != nil {
				return err
			}
		default:
			return corrupt("unknown entry %s", h.Name)
		}
	}
}

func (l *loader) tableInfo(name string) (TableInfo, bool) {
	for _, t := range l.manifest().Tables {
		if t.Name == name {
			return t, true
		}
	}
	return TableInfo{}, false
}
