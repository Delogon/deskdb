package db

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/naming"
)

// systemColumns are the fixed columns of every base table. They keep their
// names: they hold no user content and every reader knows them.
var systemColumns = map[string]bool{
	"id": true, "created_at": true, "created_by": true, "updated_at": true, "updated_by": true,
}

// layoutStorageNames is layout step 2: the tables and columns of the bases
// carry random ids instead of names derived from what people call them.
//
// It renames every base table (live and trashed), its primary key
// constraint and index, and every column of a field (live and trashed, and
// the half-built column of a running type conversion), and records the new
// names in deskdb.tables, deskdb.fields and deskdb.field_conversions. Objects
// that already have the id form are skipped, so a second run changes nothing.
// For one base (a restore or fork from an older archive) it touches only that
// base's tables, in scope.Schema.
func layoutStorageNames(ctx context.Context, tx pgx.Tx, scope LayoutScope) error {
	type tableRow struct {
		id           string
		schema, name string
	}
	query := `SELECT t.id::text, b.schema_name, t.physical_name FROM deskdb.tables t JOIN deskdb.bases b ON b.id = t.base_id`
	args := []any{}
	if scope.Base != uuid.Nil {
		query += ` WHERE b.id = $1`
		args = append(args, scope.Base)
	}
	rows, err := tx.Query(ctx, query+` ORDER BY t.created_at, t.id`, args...)
	if err != nil {
		return fmt.Errorf("list tables: %w", err)
	}
	var tables []tableRow
	for rows.Next() {
		var t tableRow
		if err := rows.Scan(&t.id, &t.schema, &t.name); err != nil {
			rows.Close()
			return err
		}
		if scope.Base != uuid.Nil && scope.Schema != "" {
			// The base's row still names the schema it had in the archive.
			t.schema = scope.Schema
		}
		tables = append(tables, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, t := range tables {
		if err := storageNamesOfTable(ctx, tx, t.id, t.schema, t.name); err != nil {
			return fmt.Errorf("table %s: %w", t.name, err)
		}
	}
	return nil
}

func storageNamesOfTable(ctx context.Context, tx pgx.Tx, tableID, schema, name string) error {
	qualified := pgx.Identifier{schema, name}.Sanitize()
	var oid *uint32
	if err := tx.QueryRow(ctx, `SELECT to_regclass($1)::oid`, qualified).Scan(&oid); err != nil {
		return err
	}
	if oid == nil {
		return nil // no table in PostgreSQL: nothing to rename
	}
	have := map[string]bool{}
	cols, err := tx.Query(ctx, `SELECT attname FROM pg_attribute WHERE attrelid = $1 AND attnum > 0 AND NOT attisdropped`, *oid)
	if err != nil {
		return err
	}
	for cols.Next() {
		var c string
		if err := cols.Scan(&c); err != nil {
			cols.Close()
			return err
		}
		have[c] = true
	}
	cols.Close()
	if err := cols.Err(); err != nil {
		return err
	}

	// Columns of fields, then the new column of a running conversion.
	renames := map[string]string{} // old column name -> new
	var statements []string
	rename := func(old string) string {
		if old == "" || systemColumns[old] || naming.IsStorageName(old) || !have[old] {
			return old
		}
		if n, ok := renames[old]; ok {
			return n
		}
		n := naming.ColumnName()
		for have[n] {
			n = naming.ColumnName()
		}
		have[n] = true
		renames[old] = n
		statements = append(statements, "ALTER TABLE "+qualified+" RENAME COLUMN "+pgx.Identifier{old}.Sanitize()+" TO "+pgx.Identifier{n}.Sanitize())
		return n
	}

	fieldRows, err := tx.Query(ctx, `SELECT id::text, physical_name FROM deskdb.fields WHERE table_id = $1 AND physical_name <> '' ORDER BY ordinal, id`, tableID)
	if err != nil {
		return err
	}
	type pair struct{ id, column string }
	var fields []pair
	for fieldRows.Next() {
		var p pair
		if err := fieldRows.Scan(&p.id, &p.column); err != nil {
			fieldRows.Close()
			return err
		}
		fields = append(fields, p)
	}
	fieldRows.Close()
	if err := fieldRows.Err(); err != nil {
		return err
	}
	convRows, err := tx.Query(ctx, `SELECT DISTINCT new_column FROM deskdb.field_conversions WHERE table_id = $1`, tableID)
	if err != nil {
		return err
	}
	var convColumns []string
	for convRows.Next() {
		var c string
		if err := convRows.Scan(&c); err != nil {
			convRows.Close()
			return err
		}
		convColumns = append(convColumns, c)
	}
	convRows.Close()
	if err := convRows.Err(); err != nil {
		return err
	}

	for _, f := range fields {
		rename(f.column)
	}
	for _, c := range convColumns {
		rename(c)
	}

	newTable := name
	if !naming.IsStorageName(name) {
		newTable = naming.TableName()
		statements = append(statements, "ALTER TABLE "+qualified+" RENAME TO "+pgx.Identifier{newTable}.Sanitize())
	}
	var pkey *string
	if err := tx.QueryRow(ctx, `SELECT conname FROM pg_constraint WHERE conrelid = $1 AND contype = 'p'`, *oid).Scan(&pkey); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if pkey != nil && *pkey != newTable+"_pkey" {
		statements = append(statements, "ALTER TABLE "+pgx.Identifier{schema, newTable}.Sanitize()+
			" RENAME CONSTRAINT "+pgx.Identifier{*pkey}.Sanitize()+" TO "+pgx.Identifier{newTable + "_pkey"}.Sanitize())
	}
	if len(statements) > 0 {
		if err := ExecAsBases(ctx, tx, statements...); err != nil {
			return err
		}
	}

	if newTable != name {
		if _, err := tx.Exec(ctx, `UPDATE deskdb.tables SET physical_name = $2 WHERE id = $1`, tableID, newTable); err != nil {
			return err
		}
	}
	for old, n := range renames {
		if _, err := tx.Exec(ctx, `UPDATE deskdb.fields SET physical_name = $3 WHERE table_id = $1 AND physical_name = $2`, tableID, old, n); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.field_conversions SET new_column = $3 WHERE table_id = $1 AND new_column = $2`, tableID, old, n); err != nil {
			return err
		}
	}
	return nil
}
