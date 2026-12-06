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
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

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

// filterVectorList removes the entries of vector side tables from the table of
// contents that `pg_restore --list` prints (for `pg_restore --use-list`), and
// returns the tables left out, as "schema.table".
func filterVectorList(list string) (kept string, skipped []string) {
	var b strings.Builder
	seen := map[string]bool{}
	for _, line := range strings.SplitAfter(list, "\n") {
		trim := strings.TrimSpace(line)
		if trim != "" && !strings.HasPrefix(trim, ";") && sideTableName.MatchString(trim) {
			// "<id>; <catalog id> <oid> TABLE <schema> <name> <owner>", and for
			// the rows "... TABLE DATA <schema> <name> <owner>".
			if f := strings.Fields(trim); len(f) >= 6 && f[3] == "TABLE" {
				schema, name := f[4], f[5]
				if f[4] == "DATA" && len(f) >= 7 {
					schema, name = f[5], f[6]
				}
				if tableOnly.MatchString(name) {
					seen[schema+"."+name] = true
				}
			}
			b.WriteString("; (left out, pgvector is not available) ")
			b.WriteString(line)
			continue
		}
		b.WriteString(line)
	}
	for k := range seen {
		skipped = append(skipped, k)
	}
	slices.Sort(skipped)
	return b.String(), skipped
}

// vectorNote is the sentence a restore result gives for the tables it left out.
func vectorNote(tables []string) string {
	return fmt.Sprintf("%d vector side table(s) were left out because pgvector is not available on this server (%s). "+
		"The embedding fields are paused and text search still works; enable pgvector (admin panel, Extensions) and switch the fields on again.",
		len(tables), strings.Join(tables, ", "))
}

// listWithoutSideTables writes the dump's table of contents without the side
// tables to a temporary file for pg_restore --use-list. cleanup removes it.
func (e *Engine) listWithoutSideTables(ctx context.Context, src io.ReadSeeker, sums map[string]EntryInfo, tools *pgtools.Tools) (path string, cleanup func(), skipped []string, err error) {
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
	kept, skipped := filterVectorList(text)
	if len(skipped) == 0 {
		return "", func() {}, nil, nil
	}
	f, err := os.CreateTemp("", "deskdb-restore-list-*")
	if err != nil {
		return "", nil, nil, fmt.Errorf("restore: %w", err)
	}
	if _, err := f.WriteString(kept); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return "", nil, nil, fmt.Errorf("restore: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(f.Name())
		return "", nil, nil, fmt.Errorf("restore: %w", err)
	}
	return f.Name(), func() { _ = os.Remove(f.Name()) }, skipped, nil
}
