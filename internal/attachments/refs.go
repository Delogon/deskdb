package attachments

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

// Key is the storage key of an attachment file, "<workspace>/<file>", with
// ".png" for its thumbnail. Backup, scrub and snapshots build keys with it.
func Key(workspace, file uuid.UUID, thumbnail bool) string {
	name := file.String()
	if thumbnail {
		name += ".png"
	}
	return workspace.String() + "/" + name
}

// RefFilter narrows the files RefsSQL lists. At most one field is set; none
// lists every file of the database.
type RefFilter struct {
	Base      *uuid.UUID
	Workspace *uuid.UUID
}

// RefsSQL builds one UNION ALL query that lists every file the database refers
// to: the elements of attachment fields (also in trashed bases, tables and
// records, whose files remain until purged) and of comment attachments. Its
// columns are (workspace_id uuid, file_id uuid, thumb boolean, size bigint,
// sha256 text), one row per reference. Columns dropped from their table are
// left out. With a filter set, the query takes the base or workspace id as $1
// and the caller passes it (the returned args hold it); without one it takes
// no parameter.
func RefsSQL(ctx context.Context, q db.Querier, f RefFilter) (string, []any, error) {
	var where string
	var args []any
	switch {
	case f.Base != nil:
		where, args = " AND b.id = $1", []any{*f.Base}
	case f.Workspace != nil:
		where, args = " AND b.workspace_id = $1", []any{*f.Workspace}
	}
	rows, err := q.Query(ctx, `
		SELECT b.schema_name, t.physical_name, f.physical_name, b.workspace_id
		FROM deskdb.fields f
		JOIN deskdb.tables t ON t.id = f.table_id
		JOIN deskdb.bases b ON b.id = t.base_id
		WHERE f.type = 'attachment'`+where+`
		  AND EXISTS (SELECT 1 FROM pg_attribute a
		              WHERE a.attrelid = to_regclass(quote_ident(b.schema_name) || '.' || quote_ident(t.physical_name))
		                AND a.attname = f.physical_name AND NOT a.attisdropped)`, args...)
	if err != nil {
		return "", nil, fmt.Errorf("attachments: list attachment fields: %w", err)
	}
	type column struct {
		schema, table, column string
		workspace             uuid.UUID
	}
	cols, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (column, error) {
		var c column
		return c, r.Scan(&c.schema, &c.table, &c.column, &c.workspace)
	})
	if err != nil {
		return "", nil, fmt.Errorf("attachments: list attachment fields: %w", err)
	}

	const elem = `(e->>'id')::uuid AS file_id, COALESCE((e->>'hasThumbnail')::boolean, false) AS thumb,
		COALESCE((e->>'size')::bigint, 0) AS size, COALESCE(e->>'sha256', '') AS sha256`
	var parts []string
	for _, c := range cols {
		col := sqlbuilder.Ident(c.column)
		parts = append(parts, `SELECT '`+c.workspace.String()+`'::uuid AS workspace_id, `+elem+` FROM `+
			sqlbuilder.Ident(c.schema, c.table)+`, jsonb_array_elements(
			CASE WHEN jsonb_typeof(`+col+`) = 'array' THEN `+col+` ELSE '[]'::jsonb END) e`)
	}
	// A database from before comments (migration 0024), such as one backed up
	// right before its upgrade, has no comment attachments.
	var comments bool
	if err := q.QueryRow(ctx, `SELECT to_regclass('deskdb.record_comments') IS NOT NULL`).Scan(&comments); err != nil {
		return "", nil, fmt.Errorf("attachments: inspect comments: %w", err)
	}
	if comments {
		parts = append(parts, `SELECT b.workspace_id, `+elem+`
			FROM deskdb.record_comments c
			JOIN deskdb.tables t ON t.id = c.table_id JOIN deskdb.bases b ON b.id = t.base_id,
			jsonb_array_elements(CASE WHEN jsonb_typeof(c.attachments) = 'array' THEN c.attachments ELSE '[]'::jsonb END) e
			WHERE true`+where)
	}
	if len(parts) == 0 {
		return `SELECT NULL::uuid AS workspace_id, NULL::uuid AS file_id, false AS thumb, 0::bigint AS size, ''::text AS sha256 WHERE false`, nil, nil
	}
	return strings.Join(parts, "\nUNION ALL\n"), args, nil
}
