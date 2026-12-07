package backup

// M7-D06: a backup that holds vector side tables (M7-D12: `<table>__emb_<n>`,
// one per embedding field, with a deskdb_ext.halfvec column) restored onto a
// server where pgvector is not created in deskdb_ext. The side tables cannot
// be created there, so the restore leaves them out, says so in the result, and
// calls Engine.OnSideTablesSkipped so that the embedding fields can be marked
// paused. Everything else is restored as usual; text search keeps working.
//
// What counts as part of a side table is decided by name, not by looking at
// column types: the table, its constraints and its COPY block all carry
// `__emb_<n>` in the name of the table, and so must any index DeskDB builds on
// one (M7-D02/D12: name managed indexes of a side table after it).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/backup/pgtools"
)

// sideTableName matches the name of a side table, and of what is named after
// one (its primary key, its foreign key).
var sideTableName = regexp.MustCompile(`[A-Za-z0-9_]*__emb_[0-9]+`)

// tableOnly matches exactly a side table's name.
var tableOnly = regexp.MustCompile(`^[A-Za-z0-9_]*__emb_[0-9]+$`)

// vectorTarget reports whether the target database can hold vector side
// tables: the extension is created in deskdb_ext. A failed check counts as
// available, so that a restore is never changed by a hiccup of the check.
func (e *Engine) vectorTarget(ctx context.Context) bool {
	if e.VectorAvailable != nil {
		return e.VectorAvailable(ctx)
	}
	var ok bool
	err := e.Pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM pg_extension x JOIN pg_namespace n ON n.oid = x.extnamespace
		               WHERE x.extname = 'vector' AND n.nspname = 'deskdb_ext')`).Scan(&ok)
	if err != nil && e.Log != nil {
		e.Log.Warn("restore: could not check for pgvector on the target; restoring vector side tables as they are", "err", err)
	}
	return ok || err != nil
}

// skipsVector reports whether a statement of the restore script belongs to a
// vector side table (and so cannot run here), and notes the table.
func (l *loader) skipsVector(stmt string) bool {
	if !l.noVector {
		return false
	}
	names := sideTableName.FindAllString(stmt, -1)
	for _, n := range names {
		// A name that is only an index or constraint named after the table
		// ends in a suffix; the table itself is the part up to the number.
		l.skippedSide[n] = true
	}
	return len(names) > 0 || strings.Contains(stmt, "deskdb_ext.")
}

// skipsVectorCopy reports whether the rows of a COPY block belong to a side
// table that was left out.
func (l *loader) skipsVectorCopy(table string) bool {
	return l.noVector && sideTableName.MatchString(table)
}

// sideTables returns the names of the skipped tables, sorted. The pattern
// stops at the number, so the primary key `t__emb_1_pkey` of a side table
// yields the table's own name.
func sideTables(set map[string]bool) []string {
	return slices.Sorted(maps.Keys(set))
}

// extensionSchema is where DeskDB creates pgvector (internal/pgext.Schema;
// that package depends on this one).
const extensionSchema = "deskdb_ext"

// tocEntry splits a line of `pg_restore --list` into its type and the two
// name parts that follow: "<id>; <catalog id> <oid> <type> <schema> <name>
// <owner>", where the type may be two words ("TABLE DATA"). ok is false for
// comments and blank lines.
func tocEntry(line string) (typ string, rest []string, ok bool) {
	trim := strings.TrimSpace(line)
	if trim == "" || strings.HasPrefix(trim, ";") {
		return "", nil, false
	}
	f := strings.Fields(trim)
	if len(f) < 5 {
		return "", nil, false
	}
	typ, rest = f[3], f[4:]
	if len(rest) > 0 && (typ == "TABLE" && rest[0] == "DATA" || typ == "DEFAULT" && rest[0] == "ACL" ||
		typ == "SEQUENCE" && rest[0] == "SET" || typ == "SECURITY" && rest[0] == "LABEL") {
		typ, rest = typ+" "+rest[0], rest[1:]
	}
	return typ, rest, true
}

// pgvectorEntry reports whether an entry of the table of contents is pgvector
// itself: the schema deskdb_ext, the extension, or a comment, privilege or
// label on either. A restore never runs these from the dump: a role that is
// not a superuser may not create pgvector (its control file does not mark it
// trusted), and the schema may already be there. The restore creates both
// itself where it may (Engine.ensureVector).
func pgvectorEntry(typ string, rest []string) bool {
	if len(rest) < 2 {
		return false
	}
	switch typ {
	case "SCHEMA":
		return rest[1] == extensionSchema
	case "EXTENSION":
		return rest[1] == "vector"
	case "COMMENT", "ACL", "SECURITY LABEL":
		return rest[0] == "-" && len(rest) >= 3 &&
			(rest[1] == "EXTENSION" && rest[2] == "vector" || rest[1] == "SCHEMA" && rest[2] == extensionSchema)
	}
	return false
}

// listUsesVector reports whether a table of contents holds pgvector or a
// vector side table, so that the restore should create the extension first.
func listUsesVector(list string) bool {
	for _, line := range strings.Split(list, "\n") {
		typ, rest, ok := tocEntry(line)
		if ok && (pgvectorEntry(typ, rest) || sideTableName.MatchString(line)) {
			return true
		}
	}
	return false
}

// filterVectorList prepares the table of contents that `pg_restore --list`
// prints for `pg_restore --use-list`: the entries of pgvector itself are
// always commented out (see pgvectorEntry), and with noVector so are those of
// the vector side tables, returned as "schema.table". changed reports whether
// any line was commented out; when none was, the restore needs no list.
func filterVectorList(list string, noVector bool) (kept string, changed bool, skipped []string) {
	var b strings.Builder
	seen := map[string]bool{}
	for _, line := range strings.SplitAfter(list, "\n") {
		typ, rest, ok := tocEntry(line)
		switch {
		case ok && pgvectorEntry(typ, rest):
			b.WriteString("; (created by the restore where it may) ")
		case ok && noVector && sideTableName.MatchString(line):
			// "TABLE <schema> <name>" and "TABLE DATA <schema> <name>"
			if (typ == "TABLE" || typ == "TABLE DATA") && len(rest) >= 2 && tableOnly.MatchString(rest[1]) {
				seen[rest[0]+"."+rest[1]] = true
			}
			b.WriteString("; (left out, pgvector is not available) ")
		default:
			b.WriteString(line)
			continue
		}
		b.WriteString(line)
		changed = true
	}
	skipped = slices.Sorted(maps.Keys(seen))
	return b.String(), changed, skipped
}

// createVectorSQL creates pgvector where DeskDB keeps it and lets the runtime
// roles use the schema: deskdb_app reads the side tables, deskdb_bases owns
// and creates them (M5-S09). The same statements as internal/pgext's Ensure.
var createVectorSQL = []string{
	"CREATE SCHEMA IF NOT EXISTS " + extensionSchema,
	"CREATE EXTENSION IF NOT EXISTS vector SCHEMA " + extensionSchema,
	`DO $$ BEGIN
		IF to_regrole('deskdb_app') IS NOT NULL THEN GRANT USAGE ON SCHEMA deskdb_ext TO deskdb_app; END IF;
		IF to_regrole('deskdb_bases') IS NOT NULL THEN GRANT USAGE ON SCHEMA deskdb_ext TO deskdb_bases; END IF;
	END $$`,
}

// createVector tries to create pgvector in deskdb_ext through b, in one
// transaction. A refusal (the role may not create the extension, the server
// has no pgvector files) is returned; nothing is left behind then.
func createVector(ctx context.Context, b interface {
	Begin(context.Context) (pgx.Tx, error)
}, extra ...string) error {
	tx, err := b.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	for _, q := range append(slices.Clone(createVectorSQL), extra...) {
		if _, err := tx.Exec(ctx, q); err != nil {
			return err
		}
	}
	var here bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM pg_extension x JOIN pg_namespace n ON n.oid = x.extnamespace
		               WHERE x.extname = 'vector' AND n.nspname = $1)`, extensionSchema).Scan(&here); err != nil {
		return err
	}
	if !here {
		return errors.New("pgvector is created in another schema than " + extensionSchema)
	}
	return tx.Commit(ctx)
}

// ensureVector makes the target hold pgvector before an instance restore
// whose dump uses it: if it is not created in deskdb_ext yet, the engine's
// role (the owner, for `deskdb restore`) creates it where PostgreSQL lets it.
// It reports whether the target can hold the side tables. With
// Engine.VectorAvailable set, that answer stands and nothing is created.
func (e *Engine) ensureVector(ctx context.Context) bool {
	if ok := e.vectorTarget(ctx); ok || e.VectorAvailable != nil {
		return ok
	}
	if err := createVector(ctx, e.Pool); err != nil {
		if e.Log != nil {
			e.Log.Warn("restore: pgvector cannot be created on the target; the vector side tables are left out", "err", err)
		}
		return false
	}
	if e.Log != nil {
		e.Log.Info("restore: created pgvector in " + extensionSchema)
	}
	return e.vectorTarget(ctx)
}

// vectorNote is the sentence a restore result gives for the tables it left out.
func vectorNote(tables []string) string {
	return fmt.Sprintf("%d vector side table(s) were left out because pgvector is not available on this server (%s). "+
		"The embedding fields are paused and text search still works; enable pgvector (admin panel, Extensions) and switch the fields on again.",
		len(tables), strings.Join(tables, ", "))
}

// restoreList writes the dump's table of contents, prepared by
// filterVectorList, to a temporary file for pg_restore --use-list, creating
// pgvector on the target first where the dump uses it (ensureVector). path is
// empty when the dump has nothing to leave out; cleanup removes the file.
func (e *Engine) restoreList(ctx context.Context, src io.ReadSeeker, sums map[string]EntryInfo, tools *pgtools.Tools) (path string, cleanup func(), skipped []string, err error) {
	ar, err := openArchive(src, sums)
	if err != nil {
		return "", nil, nil, err
	}
	dump, err := ar.dump()
	var text string
	if err == nil {
		text, err = tools.ListText(ctx, dump)
	}
	ar.close()
	if err != nil {
		return "", nil, nil, fmt.Errorf("restore: list the dump: %w", err)
	}
	if !listUsesVector(text) {
		return "", func() {}, nil, nil
	}
	kept, changed, skipped := filterVectorList(text, !e.ensureVector(ctx))
	if !changed {
		return "", func() {}, nil, nil
	}
	path, err = writeList(kept)
	if err != nil {
		return "", nil, nil, err
	}
	return path, func() { _ = os.Remove(path) }, skipped, nil
}

// writeList writes a table of contents to a temporary file.
func writeList(list string) (string, error) {
	f, err := os.CreateTemp("", "deskdb-restore-list-*")
	if err != nil {
		return "", fmt.Errorf("restore: %w", err)
	}
	if _, err := f.WriteString(list); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("restore: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("restore: %w", err)
	}
	return f.Name(), nil
}
