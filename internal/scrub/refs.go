package scrub

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// querier of the pool or a connection.
type rower interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func quote(parts ...string) string { return pgx.Identifier(parts).Sanitize() }

// refsQuery builds the query that lists every file the database refers to
// (attachment fields and comment attachments) as rows of
// (key, thumb, size, sha), one per field column, as a UNION ALL. The key is
// "<workspace id>/<file id>", the one attachments store the file under.
func refsQuery(ctx context.Context, q rower) (string, error) {
	rows, err := q.Query(ctx, `
		SELECT b.schema_name, t.physical_name, f.physical_name, b.workspace_id::text
		FROM deskdb.fields f
		JOIN deskdb.tables t ON t.id = f.table_id
		JOIN deskdb.bases b ON b.id = t.base_id
		WHERE f.type = 'attachment'
		  AND EXISTS (SELECT 1 FROM pg_attribute a
		              WHERE a.attrelid = to_regclass(quote_ident(b.schema_name) || '.' || quote_ident(t.physical_name))
		                AND a.attname = f.physical_name AND NOT a.attisdropped)`)
	if err != nil {
		return "", fmt.Errorf("scrub: list attachment fields: %w", err)
	}
	defer rows.Close()
	var parts []string
	const cols = `(e->>'id')::uuid::text AS id, COALESCE((e->>'hasThumbnail')::boolean, false) AS thumb,
		COALESCE((e->>'size')::bigint, 0) AS size, COALESCE(e->>'sha256', '') AS sha`
	for rows.Next() {
		var schema, table, column, ws string
		if err := rows.Scan(&schema, &table, &column, &ws); err != nil {
			return "", err
		}
		col := quote(column)
		parts = append(parts, `SELECT '`+ws+`/' || id AS key, thumb, size, sha FROM (SELECT `+cols+` FROM `+quote(schema, table)+`, jsonb_array_elements(
			CASE WHEN jsonb_typeof(`+col+`) = 'array' THEN `+col+` ELSE '[]'::jsonb END) e) x`)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", err
	}
	var comments bool
	if err := q.QueryRow(ctx, `SELECT to_regclass('deskdb.record_comments') IS NOT NULL`).Scan(&comments); err != nil {
		return "", fmt.Errorf("scrub: inspect comments: %w", err)
	}
	if comments {
		parts = append(parts, `SELECT ws || '/' || id AS key, thumb, size, sha FROM (SELECT b.workspace_id::text AS ws, `+cols+`
			FROM deskdb.record_comments c
			JOIN deskdb.tables t ON t.id = c.table_id JOIN deskdb.bases b ON b.id = t.base_id,
			jsonb_array_elements(CASE WHEN jsonb_typeof(c.attachments) = 'array' THEN c.attachments ELSE '[]'::jsonb END) e) y`)
	}
	if len(parts) == 0 {
		return `SELECT ''::text AS key, false AS thumb, 0::bigint AS size, ''::text AS sha WHERE false`, nil
	}
	return strings.Join(parts, "\nUNION ALL\n"), nil
}

// batch returns up to n files whose keys are after cursor, in key order.
func (s *Scrubber) batch(ctx context.Context, query, cursor string, n int) ([]ref, error) {
	rows, err := s.o.Pool.Query(ctx, `
		SELECT DISTINCT ON (key) key, thumb, size, sha FROM (`+query+`) u
		WHERE key > $1 ORDER BY key, sha DESC LIMIT $2`, cursor, n)
	if err != nil {
		return nil, fmt.Errorf("scrub: list files: %w", err)
	}
	defer rows.Close()
	var out []ref
	for rows.Next() {
		var r ref
		if err := rows.Scan(&r.key, &r.thumb, &r.size, &r.sha); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// lookup returns the reference to one file, if records still refer to it.
func (s *Scrubber) lookup(ctx context.Context, query, key string) (ref, bool, error) {
	var r ref
	err := s.o.Pool.QueryRow(ctx, `
		SELECT key, thumb, size, sha FROM (`+query+`) u WHERE key = $1 ORDER BY sha DESC LIMIT 1`, key).Scan(&r.key, &r.thumb, &r.size, &r.sha)
	if errors.Is(err, pgx.ErrNoRows) {
		return ref{}, false, nil
	}
	if err != nil {
		return ref{}, false, fmt.Errorf("scrub: look up a file: %w", err)
	}
	return r, true, nil
}
