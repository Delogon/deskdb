package backup

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/history"
)

// Restore loads an archive into the database of the engine.
//
// An instance archive needs an empty database (or ForceReplace) and no running
// server. pg_restore loads the dump in one transaction; what the database held
// before is set aside first and dropped only once the dump is in, so a failed
// restore leaves it as it was. Migrations newer than the archive and the
// layout steps run afterwards.
//
// A base archive adds the base's schema to a running instance, in one
// transaction of the engine's own: pg_restore prints the SQL of the dump,
// which the engine runs together with the base's deskdb rows.
func (e *Engine) Restore(ctx context.Context, src io.ReadSeeker, opts RestoreOptions) (*RestoreResult, error) {
	plan := opts.Plan
	if plan == nil {
		var err error
		if plan, err = e.Preflight(ctx, src, opts); err != nil {
			return nil, err
		}
	}
	tools, err := e.tools()
	if err != nil {
		return nil, err
	}
	m := plan.Manifest
	sums := map[string]EntryInfo{}
	for _, en := range plan.Trailer.Entries {
		sums[en.Name] = en
	}
	if m.Scope.Kind == "instance" {
		if opts.Replace || opts.Fork != nil {
			return nil, errors.New("restore: Replace and Fork need a base archive")
		}
		return e.restoreInstance(ctx, src, plan, opts, tools, sums)
	}
	return e.restoreBase(ctx, src, plan, opts, tools, sums)
}

// ------------------------------------------------------------- instance

func (e *Engine) restoreInstance(ctx context.Context, src io.ReadSeeker, plan *Plan, opts RestoreOptions, tools *pgtools.Tools, sums map[string]EntryInfo) (*RestoreResult, error) {
	m := plan.Manifest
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

	// The files first: a failed restore can leave unreferenced files behind,
	// never rows that refer to missing ones.
	files := 0
	if !opts.SkipAttachments {
		if files, err = e.restoreFiles(src, sums, nil); err != nil {
			return nil, err
		}
	}

	// What the database holds is renamed aside, not dropped: pg_restore runs
	// in a transaction of its own, and if it fails the old schemas go back.
	present := bases
	if state != stateEmpty {
		var hasDeskdb bool
		if err := e.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = 'deskdb')`).Scan(&hasDeskdb); err != nil {
			return nil, fmt.Errorf("restore: inspect target: %w", err)
		}
		if hasDeskdb {
			present = append([]string{"deskdb"}, present...)
		}
	}
	aside, err := e.setAside(ctx, present)
	if err != nil {
		return nil, err
	}

	// M7-D06: pgvector itself is never restored from the dump (only a
	// superuser may create it): the engine creates it where it may, and
	// without it the vector side tables are left out (review C1).
	var restoreOpts pgtools.RestoreOptions
	list, cleanup, skippedSide, err := e.restoreList(ctx, src, sums, tools)
	if err != nil {
		return nil, e.putBack(ctx, aside, err)
	}
	defer cleanup()
	restoreOpts.UseList = list
	ar, err := openArchive(src, sums)
	if err != nil {
		return nil, e.putBack(ctx, aside, err)
	}
	dump, err := ar.dump()
	if err == nil {
		err = tools.Restore(ctx, dump, restoreOpts)
		if err != nil {
			err = fmt.Errorf("restore: pg_restore: %w", err)
		}
	}
	ar.close()
	if err != nil {
		return nil, e.putBack(ctx, aside, err)
	}

	// The safety nets, and what was set aside goes, in one transaction.
	tx, err := e.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("restore: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	for _, s := range aside {
		if _, err := tx.Exec(ctx, "DROP SCHEMA "+quoteIdent(s)+" CASCADE"); err != nil {
			return nil, fmt.Errorf("restore: drop the replaced schema %s: %w", s, err)
		}
	}
	if err := dropConversionTriggers(ctx, tx, nil, true); err != nil {
		return nil, err
	}
	if len(skippedSide) > 0 && e.OnSideTablesSkipped != nil {
		bySchema := map[string][]string{}
		for _, s := range skippedSide {
			schema, table, _ := strings.Cut(s, ".")
			bySchema[schema] = append(bySchema[schema], table)
		}
		for schema, tables := range bySchema {
			if err := e.OnSideTablesSkipped(ctx, tx, schema, tables); err != nil {
				return nil, fmt.Errorf("restore: pause the embedding fields: %w", err)
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("restore: commit: %w", err)
	}

	result := &RestoreResult{Manifest: m, Rows: plan.Rows, Files: files}
	if len(skippedSide) > 0 {
		result.SideTablesSkipped = skippedSide
		result.Notes = append(result.Notes, vectorNote(skippedSide))
	}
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
	return result, nil
}

// setAside renames the schemas to free names and returns the new names by
// old name.
func (e *Engine) setAside(ctx context.Context, schemas []string) (map[string]string, error) {
	aside := map[string]string{}
	if len(schemas) == 0 {
		return aside, nil
	}
	var suffix [4]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return nil, err
	}
	tx, err := e.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("restore: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	for _, s := range schemas {
		to := s
		if len(to) > 40 {
			to = to[:40]
		}
		to += "_replaced_" + hex.EncodeToString(suffix[:])
		if _, err := tx.Exec(ctx, "ALTER SCHEMA "+quoteIdent(s)+" RENAME TO "+quoteIdent(to)); err != nil {
			return nil, fmt.Errorf("restore: set %s aside: %w", s, err)
		}
		aside[s] = to
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("restore: set the old schemas aside: %w", err)
	}
	return aside, nil
}

// putBack gives the schemas set aside their names again after a failed
// restore and returns cause.
func (e *Engine) putBack(ctx context.Context, aside map[string]string, cause error) error {
	if len(aside) == 0 {
		return cause
	}
	ctx = context.WithoutCancel(ctx)
	tx, err := e.Pool.Begin(ctx)
	if err == nil {
		defer func() { _ = tx.Rollback(ctx) }()
		for from, to := range aside {
			if _, err = tx.Exec(ctx, "ALTER SCHEMA "+quoteIdent(to)+" RENAME TO "+quoteIdent(from)); err != nil {
				break
			}
		}
		if err == nil {
			err = tx.Commit(ctx)
		}
	}
	if err != nil {
		var names []string
		for _, to := range aside {
			names = append(names, to)
		}
		return fmt.Errorf("%w; the previous contents are in the schemas %s and could not be renamed back: %v", cause, strings.Join(names, ", "), err)
	}
	return cause
}

// dropConversionTriggers removes the triggers that note writes for field
// conversions in the base schemas (all but deskdb when schemas is nil). With
// orphansOnly it removes only those without a running conversion row.
func dropConversionTriggers(ctx context.Context, tx pgx.Tx, schemas []string, orphansOnly bool) error {
	rows, err := tx.Query(ctx, `
		SELECT n.nspname, c.relname, t.tgname,
		       COALESCE(substring(pg_get_triggerdef(t.oid) FROM 'conversion_note_write\(''([0-9a-f-]+)''\)'), '')
		FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE NOT t.tgisinternal AND t.tgfoid = to_regproc($1)
		  AND n.nspname <> 'deskdb' AND ($2::text[] IS NULL OR n.nspname = ANY($2))
		ORDER BY 1, 2, 3`, conversionFunction, schemas)
	if err != nil {
		return fmt.Errorf("restore: list conversion triggers: %w", err)
	}
	type trig struct{ schema, table, name, conversion string }
	var list []trig
	for rows.Next() {
		var t trig
		if err := rows.Scan(&t.schema, &t.table, &t.name, &t.conversion); err != nil {
			rows.Close()
			return err
		}
		list = append(list, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, t := range list {
		if orphansOnly && t.conversion != "" {
			var running bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.field_conversions WHERE id::text = $1 AND state = 'running')`, t.conversion).Scan(&running); err != nil {
				return fmt.Errorf("restore: read field conversions: %w", err)
			}
			if running {
				continue
			}
		}
		if _, err := tx.Exec(ctx, "DROP TRIGGER "+quoteIdent(t.name)+" ON "+quoteIdent(t.schema, t.table)); err != nil {
			return fmt.Errorf("restore: drop conversion trigger %s: %w", t.name, err)
		}
	}
	return nil
}

// restoreFiles writes the attachment files of the archive and returns how
// many it wrote.
func (e *Engine) restoreFiles(src io.ReadSeeker, sums map[string]EntryInfo, fork *forkState) (int, error) {
	ar, err := openArchive(src, sums)
	if err != nil {
		return 0, err
	}
	defer ar.close()
	fw := &fileWriter{e: e, sums: sums, fork: fork}
	defer fw.close()
	for {
		h, err := ar.next()
		if errors.Is(err, io.EOF) {
			return fw.files, nil
		}
		if err != nil {
			return 0, err
		}
		if !strings.HasPrefix(h.Name, filesDir) {
			if err := ar.discard(); err != nil {
				return 0, err
			}
			continue
		}
		if err := fw.write(h, ar.tr); err != nil {
			return 0, err
		}
	}
}

// fileWriter stores attachment files of an archive in the data directory.
type fileWriter struct {
	e     *Engine
	sums  map[string]EntryInfo
	fork  *forkState
	root  *os.Root
	files int
}

func (w *fileWriter) close() {
	if w.root != nil {
		_ = w.root.Close()
	}
}

// write stores one attachment file of the archive. The key was written by a
// server, but the archive is input like any other, so it is checked.
func (w *fileWriter) write(h *tar.Header, body io.Reader) error {
	key := strings.TrimPrefix(h.Name, filesDir)
	if !fs.ValidPath(key) || path.Clean(key) != key || key == "." {
		return corrupt("unsafe attachment key %q", key)
	}
	if w.fork != nil {
		key = w.fork.fileKey(key)
	}
	if w.root == nil {
		if err := os.MkdirAll(w.e.attachmentsRoot(), 0o700); err != nil {
			return fmt.Errorf("restore: create attachment directory: %w", err)
		}
		root, err := os.OpenRoot(w.e.attachmentsRoot())
		if err != nil {
			return fmt.Errorf("restore: open attachment directory: %w", err)
		}
		w.root = root
	}
	local := filepath.FromSlash(key)
	if dir := filepath.Dir(local); dir != "." {
		if err := w.root.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("restore: create %s: %w", dir, err)
		}
	}
	f, err := w.root.OpenFile(local, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("restore: create attachment %s: %w", key, err)
	}
	sum := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(f, sum), body)
	if err := errors.Join(copyErr, f.Close()); err != nil {
		return fmt.Errorf("restore: write attachment %s: %w", key, err)
	}
	if want, ok := w.sums[h.Name]; !ok || want.SHA256 != hex.EncodeToString(sum.Sum(nil)) {
		return corrupt("checksum mismatch for %s", h.Name)
	}
	w.files++
	return nil
}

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
		conversions: map[string]string{}, files: fileWriter{e: e, sums: sums, fork: fork},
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
	defer l.files.close()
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
		if l.e.Backend == "s3" {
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
	for _, s := range []string{
		"SET LOCAL statement_timeout = 0",
		"SET LOCAL idle_in_transaction_session_timeout = 0",
	} {
		if err := l.exec(ctx, s); err != nil {
			return err
		}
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
			return fmt.Errorf("restore: the triggers %s do not check deskdb.restoring; add them to restoringAware in internal/backup/load.go once they do", strings.Join(stray, ", "))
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
// early while deskdb.restoring is on (migration 0040). A base restore refuses
// to run when a table it loads has any other trigger.
var restoringAware = map[string]bool{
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
	target := quoteIdent(to)
	if isPlainIdent(to) {
		target = to
	}
	stmt = strings.ReplaceAll(stmt, quoteIdent(from), target)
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
	sql := "COPY " + quoteIdent(l.schema(), table) + " (" + quoteList(columns) + ") FROM STDIN"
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

// loadDeskdb loads (or reads, or skips) the rows of one deskdb table.
func (l *loader) loadDeskdb(ctx context.Context, ar *archiveReader, first *tar.Header, table string) error {
	t, ok := l.tableInfo(table)
	if !ok {
		return corrupt("data entry %s belongs to no table of the archive", first.Name)
	}
	prefix := dataPrefix("deskdb", table)
	if !strings.HasPrefix(first.Name, prefix) {
		return corrupt("bad entry name %s", first.Name)
	}
	r := ar.chunks(first, prefix)
	if baseNeverLoad[table] {
		return l.readConversions(r, t)
	}
	if !l.metadata() || l.skip[table] {
		_, err := io.Copy(io.Discard, r)
		return err
	}
	target := quoteIdent("deskdb", table)
	staged := partitionedHistory(table)
	if staged {
		// M7-D03: the record history is partitioned by month and has no
		// partition for rows of a time nobody wrote in yet. The rows go to a
		// scratch table first; the partitions of their range are made, then
		// the rows are moved.
		target = quoteIdent("restore_record_history")
		if err := l.exec(ctx, "CREATE TEMP TABLE "+target+" (LIKE deskdb.record_history INCLUDING DEFAULTS) ON COMMIT DROP"); err != nil {
			return err
		}
	}
	fresh, freshCols := freshIDColumns(table, t.Columns)
	if fresh {
		// M7 review S5: the rows get new ids from the table's identity; the
		// archive's may be taken (by the source base's rows, in a fork).
		target = quoteIdent("restore_" + table)
		if err := l.exec(ctx, "CREATE TEMP TABLE "+target+" (LIKE "+quoteIdent("deskdb", table)+") ON COMMIT DROP"); err != nil {
			return err
		}
	}
	sql := "COPY " + target + " (" + quoteList(t.Columns) + ") FROM STDIN"
	var in io.Reader = r
	if l.fork != nil {
		in = &lineReader{src: bufio.NewReaderSize(r, 1<<20), f: l.fork, rule: l.fork.rule("deskdb", table)}
	}
	tag, err := l.tx.Conn().PgConn().CopyFrom(ctx, in, sql)
	if err != nil {
		return fmt.Errorf("restore: load deskdb.%s: %w", table, err)
	}
	if staged {
		if err := l.moveHistory(ctx, target, t.Columns); err != nil {
			return err
		}
	}
	if fresh {
		if err := l.exec(ctx, "INSERT INTO "+quoteIdent("deskdb", table)+" ("+quoteList(freshCols)+") SELECT "+quoteList(freshCols)+" FROM "+target); err != nil {
			return fmt.Errorf("restore: load deskdb.%s: %w", table, err)
		}
	}
	if !r.done {
		return corrupt("the data of deskdb.%s ended early", table)
	}
	key := "deskdb/" + table
	if want := l.rows[key]; tag.RowsAffected() != want {
		return corrupt("deskdb.%s has %d rows in the archive but %d were loaded", table, want, tag.RowsAffected())
	}
	l.loaded(key, tag.RowsAffected())
	return nil
}

// freshIDs are the deskdb tables of a base archive whose identity column
// (named here) a base restore leaves to the database: nothing refers to it,
// and the archive's values may be in use, by the source base's own rows when
// it is forked. freshIDColumns returns the other columns of such a table.
var freshIDs = map[string]string{"summary_dirty": "id"}

func freshIDColumns(table string, columns []string) (bool, []string) {
	id, ok := freshIDs[table]
	if !ok {
		return false, nil
	}
	var out []string
	for _, c := range columns {
		if c != id {
			out = append(out, c)
		}
	}
	return true, out
}

// partitionedHistory reports whether table is the partitioned record history.
func partitionedHistory(table string) bool { return table == "record_history" }

// moveHistory makes the record history's partitions for the range of the
// rows in the scratch table and moves them in. The partitions are made by
// deskdb.history_partition_ensure on another connection, so that they exist
// whatever happens to this transaction.
func (l *loader) moveHistory(ctx context.Context, scratch string, columns []string) error {
	var lo, hi *time.Time
	if err := l.tx.QueryRow(ctx, "SELECT min(created_at), max(created_at) FROM "+scratch).Scan(&lo, &hi); err != nil {
		return fmt.Errorf("restore: read the range of the record history: %w", err)
	}
	if lo == nil {
		return nil
	}
	if err := history.EnsureRange(ctx, l.e.Pool, *lo, hi.Add(time.Millisecond)); err != nil {
		return fmt.Errorf("restore: %w", err)
	}
	return l.exec(ctx, "INSERT INTO deskdb.record_history ("+quoteList(columns)+") SELECT "+quoteList(columns)+" FROM "+scratch)
}

// readConversions notes the new column of every field conversion that ran
// when the archive was written.
func (l *loader) readConversions(r io.Reader, t TableInfo) error {
	idCol, colCol := -1, -1
	for i, c := range t.Columns {
		switch c {
		case "id":
			idCol = i
		case "new_column":
			colCol = i
		}
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if idCol < 0 || colCol < 0 {
		return nil
	}
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		fields := bytes.Split(line, []byte{'\t'})
		if len(fields) <= max(idCol, colCol) {
			continue
		}
		id, column := copyValue(fields[idCol]), copyValue(fields[colCol])
		l.conversions[id] = column
		if l.fork != nil {
			if u, err := uuid.Parse(id); err == nil {
				if n, ok := l.fork.ids[u]; ok {
					l.conversions[n.String()] = column
				}
			}
		}
	}
	return nil
}

// finish runs the steps that come after all the data is in.
func (l *loader) finish(ctx context.Context) error {
	m := l.manifest()

	// Every table the trailer gives rows for must have been loaded.
	for _, t := range l.plan.Trailer.Tables {
		if t.Schema == "deskdb" && (!l.metadata() || l.skip[t.Table] || baseNeverLoad[t.Table]) {
			continue
		}
		if t.Rows > 0 && !l.loadedTables[t.Schema+"/"+t.Table] {
			return corrupt("rows of %s.%s are missing", t.Schema, t.Table)
		}
	}

	// A field conversion that ran when the archive was written does not come
	// back (its state is not restored): its half-filled column and the
	// trigger that notes writes for it go, and the field keeps its old type.
	if err := l.dropConversions(ctx); err != nil {
		return err
	}

	if err := l.bumpSequences(ctx); err != nil {
		return err
	}
	// The rest of the database is at this build's data layout; bring the
	// base's rows up to it, before rows a Replace keeps are put back.
	base := m.Scope.BaseID
	if l.fork != nil {
		base = l.fork.newBase
	}
	if err := db.UpgradeBaseLayout(ctx, l.tx, m.Layout(), db.LayoutScope{Base: base, Schema: l.schema()}); err != nil {
		return fmt.Errorf("restore: %w", err)
	}
	// M7-D15: a table conversion of the archive does not come back.
	if err := l.dropTableConversions(ctx, base); err != nil {
		return err
	}
	if l.opts.Replace {
		if err := l.replaceEnd(ctx); err != nil {
			return err
		}
	}
	if len(l.trigTables) > 0 {
		if err := l.exec(ctx, "SELECT set_config('deskdb.restoring', 'off', true)"); err != nil {
			return err
		}
	}
	if l.metadata() && l.schema() != m.Scope.SchemaName {
		if err := l.exec(ctx, "UPDATE deskdb.bases SET schema_name = $2 WHERE id = $1", base, l.schema()); err != nil {
			return err
		}
	}
	if l.noVector {
		if tables := sideTables(l.skippedSide); len(tables) > 0 {
			l.sideSkipped = tables
			if l.e.OnSideTablesSkipped != nil {
				if err := l.e.OnSideTablesSkipped(ctx, l.tx, l.schema(), tables); err != nil {
					return fmt.Errorf("restore: pause the embedding fields: %w", err)
				}
			}
		}
	}
	if l.opts.PostLoad != nil {
		info := LoadInfo{BaseID: base, Schema: l.schema(), Dropped: l.dropped}
		if err := l.tx.QueryRow(ctx, "SELECT workspace_id FROM deskdb.bases WHERE id = $1", info.BaseID).Scan(&info.WorkspaceID); err != nil {
			return fmt.Errorf("restore: read restored base: %w", err)
		}
		if err := l.opts.PostLoad(ctx, l.tx, info); err != nil {
			return err
		}
	}
	if l.metadata() {
		if err := l.recreateTrash(ctx, base); err != nil {
			return err
		}
	}
	return nil
}

// dropConversions removes the trigger of every field conversion from the
// restored schema and the new column of each one the archive lists.
func (l *loader) dropConversions(ctx context.Context) error {
	rows, err := l.tx.Query(ctx, `
		SELECT c.relname, COALESCE(substring(pg_get_triggerdef(t.oid) FROM 'conversion_note_write\(''([0-9a-f-]+)''\)'), '')
		FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid
		WHERE NOT t.tgisinternal AND t.tgfoid = to_regproc($1) AND c.relnamespace = $2::regnamespace
		ORDER BY 1, 2`, conversionFunction, quoteIdent(l.schema()))
	if err != nil {
		return fmt.Errorf("restore: list conversion triggers: %w", err)
	}
	type conv struct{ table, id string }
	var list []conv
	for rows.Next() {
		var c conv
		if err := rows.Scan(&c.table, &c.id); err != nil {
			rows.Close()
			return err
		}
		list = append(list, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if err := dropConversionTriggers(ctx, l.tx, []string{l.schema()}, false); err != nil {
		return err
	}
	for _, c := range list {
		column, ok := l.conversions[c.id]
		if !ok {
			continue
		}
		if err := l.exec(ctx, "ALTER TABLE "+quoteIdent(l.schema(), c.table)+" DROP COLUMN IF EXISTS "+quoteIdent(column)); err != nil {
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
