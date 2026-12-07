package backup

// M7-D15: a table conversion that ran when the archive was written does not
// come back. Its state (deskdb.table_conversions) is instance data and not in
// the archive, so the table's write block is lifted; and the half-made tables
// the dump may hold (the new physical table and the mapping of old to new
// ids, both marked by a comment that names the old table) are dropped, unless
// the table already uses them.

import (
	"context"
	"fmt"
	"strings"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/google/uuid"
)

// conversionNote starts the comment on a conversion's new table and mapping.
const conversionNote = "deskdb conversion; old table "

// dropTableConversions lifts the write blocks of the base's tables and drops
// what a conversion had made in the schema.
func (l *loader) dropTableConversions(ctx context.Context, base uuid.UUID) error {
	if err := l.exec(ctx, `UPDATE deskdb.tables SET write_block = NULL WHERE base_id = $1 AND write_block IS NOT NULL`, base); err != nil {
		return err
	}
	rows, err := l.tx.Query(ctx, `
		SELECT c.relname, substring(obj_description(c.oid, 'pg_class') FROM length($2) + 1)
		FROM pg_class c
		WHERE c.relnamespace = $1::regnamespace AND c.relkind IN ('r', 'p') AND NOT c.relispartition
		  AND obj_description(c.oid, 'pg_class') LIKE $2 || '%'`, sqlbuilder.Ident(l.schema()), conversionNote)
	if err != nil {
		return fmt.Errorf("restore: list conversion tables: %w", err)
	}
	type made struct{ table, old string }
	var list []made
	for rows.Next() {
		var m made
		if err := rows.Scan(&m.table, &m.old); err != nil {
			rows.Close()
			return err
		}
		list = append(list, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, m := range list {
		newTable := strings.TrimSuffix(m.table, "__conv_map")
		var live bool
		if err := l.tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.tables WHERE base_id = $1 AND physical_name = $2)`,
			base, newTable).Scan(&live); err != nil {
			return err
		}
		if live {
			// The swap had happened: the table uses the new one, the old one
			// (if dumped) and the mapping go.
			if newTable != m.table {
				if err := l.exec(ctx, "DROP TABLE IF EXISTS "+sqlbuilder.Ident(l.schema(), m.table)); err != nil {
					return err
				}
			}
			var oldLive bool
			if err := l.tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.tables WHERE base_id = $1 AND physical_name = $2)`,
				base, m.old).Scan(&oldLive); err != nil {
				return err
			}
			if !oldLive && m.old != "" {
				if err := l.exec(ctx, "DROP TABLE IF EXISTS "+sqlbuilder.Ident(l.schema(), m.old)); err != nil {
					return err
				}
			}
			if newTable == m.table {
				if err := l.exec(ctx, "COMMENT ON TABLE "+sqlbuilder.Ident(l.schema(), m.table)+" IS NULL"); err != nil {
					return err
				}
			}
			continue
		}
		if err := l.exec(ctx, "DROP TABLE IF EXISTS "+sqlbuilder.Ident(l.schema(), m.table)); err != nil {
			return err
		}
	}
	return nil
}
