package backup

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/history"
)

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
	target := sqlbuilder.Ident("deskdb", table)
	staged := partitionedHistory(table)
	if staged {
		// M7-D03: the record history is partitioned by month and has no
		// partition for rows of a time nobody wrote in yet. The rows go to a
		// scratch table first; the partitions of their range are made, then
		// the rows are moved.
		target = sqlbuilder.Ident("restore_record_history")
		if err := l.exec(ctx, "CREATE TEMP TABLE "+target+" (LIKE deskdb.record_history INCLUDING DEFAULTS) ON COMMIT DROP"); err != nil {
			return err
		}
	}
	fresh, freshCols := freshIDColumns(table, t.Columns)
	if fresh {
		// M7 review S5: the rows get new ids from the table's identity; the
		// archive's may be taken (by the source base's rows, in a fork).
		target = sqlbuilder.Ident("restore_" + table)
		if err := l.exec(ctx, "CREATE TEMP TABLE "+target+" (LIKE "+sqlbuilder.Ident("deskdb", table)+") ON COMMIT DROP"); err != nil {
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
		if err := l.exec(ctx, "INSERT INTO "+sqlbuilder.Ident("deskdb", table)+" ("+quoteList(freshCols)+") SELECT "+quoteList(freshCols)+" FROM "+target); err != nil {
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
		ORDER BY 1, 2`, conversionFunction, sqlbuilder.Ident(l.schema()))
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
		if err := l.exec(ctx, "ALTER TABLE "+sqlbuilder.Ident(l.schema(), c.table)+" DROP COLUMN IF EXISTS "+sqlbuilder.Ident(column)); err != nil {
			return err
		}
	}
	return nil
}

// recreateTrash gives the tables, fields, views and pages that were in the trash when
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
		`SELECT 'page', p.id, p.base_id, p.name, ` + deleter("p.deleted_by") + `, CASE WHEN p.access = 'draft' THEN (SELECT u.id FROM deskdb.users u WHERE u.id = p.created_by) END
		 FROM deskdb.pages p WHERE p.base_id = $1 AND p.deleted_at IS NOT NULL
		   AND (p.access <> 'draft' OR EXISTS (SELECT 1 FROM deskdb.users u WHERE u.id = p.created_by))`,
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
		if err := l.tx.QueryRow(ctx, `SELECT pg_get_serial_sequence($1, $2)`, sqlbuilder.Ident(sv.Schema, sv.Table), sv.Column).Scan(&seq); err != nil {
			return fmt.Errorf("restore: find sequence: %w", err)
		}
		var highest *int64
		if err := l.tx.QueryRow(ctx, `SELECT max(`+sqlbuilder.Ident(sv.Column)+`) FROM `+sqlbuilder.Ident(sv.Schema, sv.Table)).Scan(&highest); err != nil {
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
