package backup

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/google/uuid"
)

// A Replace restores a base over itself. These tables hold rows of the base
// that must survive it, and the conditions say which rows still have what
// they belong to afterwards (k is the saved row). Rows that fail the
// condition are dropped: a share link whose view is gone is disabled.
var replaceKeep = []struct{ table, valid string }{
	{"table_access", "EXISTS (SELECT 1 FROM deskdb.tables t WHERE t.id = k.table_id)"},
	{"field_access", "EXISTS (SELECT 1 FROM deskdb.fields f WHERE f.id = k.field_id)"},
	{"view_links", "EXISTS (SELECT 1 FROM deskdb.views v WHERE v.id = k.view_id)"},
	{"form_links", "EXISTS (SELECT 1 FROM deskdb.views v WHERE v.id = k.view_id)"},
	{"record_comments", "EXISTS (SELECT 1 FROM deskdb.tables t WHERE t.id = k.table_id)"},
	{"webhooks", "k.table_id IS NULL OR EXISTS (SELECT 1 FROM deskdb.tables t WHERE t.id = k.table_id)"},
}

// replaceSkip are the deskdb tables whose archive rows a Replace does not
// load: the base's own row, its members, automations and history stay as they
// are, and so do the tables of replaceKeep.
var replaceSkip = map[string]bool{
	"bases": true, "base_roles": true, "automations": true, "automation_runs": true, "record_history": true,
	"table_access": true, "field_access": true, "view_links": true, "form_links": true,
	"record_comments": true, "webhooks": true,
}

// forkSkip are the deskdb tables whose archive rows a Fork leaves out: who may
// see the new base starts from its owner, nothing is published, and the
// history and the discussion of the old records do not come along.
var forkSkip = map[string]bool{
	"base_roles": true, "table_access": true, "field_access": true, "record_history": true,
	"record_comments": true, "webhooks": true, "automation_runs": true,
	"view_links": true, "form_links": true,
}

// baseFilter is the condition that selects a base's rows of a deskdb table.
func baseFilter(table string, base uuid.UUID) string {
	tables := fmt.Sprintf("SELECT id FROM deskdb.tables WHERE base_id = '%s'", base)
	f := strings.ReplaceAll(baseFilters[table], "%T%", tables)
	return strings.ReplaceAll(f, "%B%", base.String())
}

// replaceBegin prepares the replacement of a base inside the restore
// transaction: the rows that must survive are saved, the base's tables (and
// with them fields, views, links) and pages are deleted, and its schema is
// dropped.
// History is not touched: the trigger that clears the history of a deleted
// table steps aside while deskdb.restoring is on (migration 0040).
func (l *loader) replaceBegin(ctx context.Context) error {
	m := l.manifest()
	base := m.Scope.BaseID
	if err := db.SetLocalTimeouts(ctx, l.tx, db.KeepTimeout, time.Minute); err != nil {
		return fmt.Errorf("restore: set lock timeout: %w", err)
	}
	if l.e.OnReplace != nil {
		if err := l.e.OnReplace(ctx, l.tx, base); err != nil {
			return fmt.Errorf("restore: %w", err)
		}
	}
	for _, k := range replaceKeep {
		sql := fmt.Sprintf("CREATE TEMP TABLE %s ON COMMIT DROP AS SELECT * FROM %s WHERE %s",
			sqlbuilder.Ident("keep_"+k.table), sqlbuilder.Ident("deskdb", k.table), baseFilter(k.table, base))
		if err := l.exec(ctx, sql); err != nil {
			return err
		}
	}
	// What the trash holds of this base's tables, pages, fields, views and records
	// is about rows that are replaced.
	if err := l.exec(ctx, `
		DELETE FROM deskdb.trash
		WHERE (kind IN ('table', 'page') AND parent_id = $1)
		   OR (kind IN ('field', 'record', 'view') AND parent_id IN (SELECT id FROM deskdb.tables WHERE base_id = $1))`, base); err != nil {
		return err
	}
	for _, table := range []string{"tables", "pages"} {
		if err := l.exec(ctx, "DELETE FROM "+sqlbuilder.Ident("deskdb", table)+" WHERE base_id = $1", base); err != nil {
			return err
		}
	}
	return l.exec(ctx, "DROP SCHEMA "+sqlbuilder.Ident(m.Scope.SchemaName)+" CASCADE")
}

// replaceEnd puts the saved rows back where what they belong to still exists.
func (l *loader) replaceEnd(ctx context.Context) error {
	l.dropped = map[string]int64{}
	for _, k := range replaceKeep {
		keep := sqlbuilder.Ident("keep_" + k.table)
		var lost int64
		if err := l.tx.QueryRow(ctx, fmt.Sprintf("SELECT count(*) FROM %s k WHERE NOT (%s)", keep, k.valid)).Scan(&lost); err != nil {
			return fmt.Errorf("restore: count lost %s: %w", k.table, err)
		}
		// Rows the cascade did not reach are still there; the conflict skips them.
		if _, err := l.tx.Exec(ctx, fmt.Sprintf("INSERT INTO %s SELECT * FROM %s k WHERE %s ON CONFLICT DO NOTHING",
			sqlbuilder.Ident("deskdb", k.table), keep, k.valid)); err != nil {
			return fmt.Errorf("restore: put back %s: %w", k.table, err)
		}
		if lost > 0 {
			l.dropped[k.table] = lost
		}
	}
	return nil
}
