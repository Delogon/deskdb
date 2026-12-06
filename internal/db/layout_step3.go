package db

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// deskdbChosenName matches the names DeskDB gives the objects it creates on a
// base table itself. They never derive from what people call things, other
// code finds the objects by them, and layout step 3 leaves them alone:
//   - db_uniq_<field id>: the index of a unique field (internal/tables),
//   - di_<hash>: a managed index (internal/advisor, M7-D02),
//   - either of them with the _ccnew/_ccold suffix a REINDEX CONCURRENTLY
//     gives its copy (cleaned up by name in internal/admin),
//   - touch_updated and conv_<conversion id>: triggers (internal/tables).
var deskdbChosenName = regexp.MustCompile(`^(?:(?:db_uniq_[0-9a-f]{32}|di_[0-9a-f]{12})(?:_cc(?:new|old)[0-9]*)?|touch_updated|conv_[0-9a-f]{32})$`)

// ccnewName matches the copy of an index a REINDEX CONCURRENTLY makes.
var ccnewName = regexp.MustCompile(`_ccnew[0-9]*$`)

// layoutNeutralNames is layout step 3: no catalog name in a base schema
// carries what people call a table or a field.
//
// Step 2 renamed the tables and columns, and the primary keys. PostgreSQL
// names a few more objects after the table and column they were created on,
// and does not rename them when those are renamed: the sequence of an
// identity (auto-number) column, unique, exclusion, check, foreign key and,
// from PostgreSQL 18, not-null constraints with the indexes behind them, other
// indexes and triggers. A base table created before layout 2 keeps names like
// layoffs_2027_case_no_seq in pg_class and pg_constraint, which every role can
// read. This step gives each such object the name PostgreSQL would give it on
// the table's current (id) name, <table>_<column>_<suffix>, with a number when
// that is taken. Names DeskDB chose (deskdbChosenName) and names that already
// have that form are kept, so a second run changes nothing. For one base (a
// restore or fork from an older archive) it touches only that base's tables,
// in scope.Schema.
func layoutNeutralNames(ctx context.Context, tx pgx.Tx, scope LayoutScope) error {
	type tableRow struct{ schema, name string }
	query := `SELECT b.schema_name, t.physical_name FROM deskdb.tables t JOIN deskdb.bases b ON b.id = t.base_id`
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
		if err := rows.Scan(&t.schema, &t.name); err != nil {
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
		if err := neutralNamesOfTable(ctx, tx, t.schema, t.name); err != nil {
			return fmt.Errorf("table %s: %w", t.name, err)
		}
	}
	return nil
}

// maxDerivedName leaves room for a number within PostgreSQL's 63 bytes.
const maxDerivedName = 60

// derivedName is <table>[_<column>]_<suffix>, cut to maxDerivedName.
func derivedName(table, column, suffix string) string {
	n := table
	if column != "" {
		n += "_" + column
	}
	n += "_" + suffix
	if len(n) > maxDerivedName {
		n = n[:maxDerivedName]
	}
	return n
}

// hasDerivedForm reports whether name is base or base followed by a number.
func hasDerivedForm(name, base string) bool {
	if name == base {
		return true
	}
	rest, ok := strings.CutPrefix(name, base)
	if !ok || rest == "" {
		return false
	}
	_, err := strconv.ParseUint(rest, 10, 32)
	return err == nil
}

// pickName returns base, or base with the smallest number that is free.
func pickName(base string, taken ...map[string]bool) string {
	free := func(n string) bool {
		for _, t := range taken {
			if t[n] {
				return false
			}
		}
		return true
	}
	if free(base) {
		return base
	}
	for i := 1; ; i++ {
		if n := base + strconv.Itoa(i); free(n) {
			return n
		}
	}
}

// constraintSuffix is the suffix PostgreSQL gives a constraint of the type.
var constraintSuffix = map[string]string{"p": "pkey", "u": "key", "x": "excl", "f": "fkey", "c": "check", "n": "not_null"}

func neutralNamesOfTable(ctx context.Context, tx pgx.Tx, schema, table string) error {
	qualified := pgx.Identifier{schema, table}.Sanitize()
	var oid *uint32
	if err := tx.QueryRow(ctx, `SELECT to_regclass($1)::oid`, qualified).Scan(&oid); err != nil {
		return err
	}
	if oid == nil {
		return nil // no table in PostgreSQL: nothing to rename
	}

	columns := map[int16]string{}
	relations := map[string]bool{}   // relation names in the schema
	constraints := map[string]bool{} // constraint names of the table
	triggers := map[string]bool{}    // trigger names of the table
	if err := collect(ctx, tx, `SELECT attnum, attname FROM pg_attribute WHERE attrelid = $1 AND attnum > 0`, *oid, func(r pgx.Rows) error {
		var n int16
		var name string
		if err := r.Scan(&n, &name); err != nil {
			return err
		}
		columns[n] = name
		return nil
	}); err != nil {
		return err
	}
	for _, set := range []struct {
		names map[string]bool
		query string
	}{
		{relations, `SELECT relname FROM pg_class WHERE relnamespace = (SELECT relnamespace FROM pg_class WHERE oid = $1)`},
		{constraints, `SELECT conname FROM pg_constraint WHERE conrelid = $1`},
		{triggers, `SELECT tgname FROM pg_trigger WHERE tgrelid = $1`},
	} {
		if err := collect(ctx, tx, set.query, *oid, func(r pgx.Rows) error {
			var name string
			if err := r.Scan(&name); err != nil {
				return err
			}
			set.names[name] = true
			return nil
		}); err != nil {
			return err
		}
	}
	first := func(keys []int16) string {
		if len(keys) == 0 {
			return ""
		}
		return columns[keys[0]]
	}
	var statements []string
	retake := func(set map[string]bool, old, n string) {
		delete(set, old)
		set[n] = true
	}

	// Constraints; for a primary key, unique or exclusion constraint the
	// index behind it takes the new name too.
	type constraint struct {
		name, kind string
		keys       []int16
	}
	var cons []constraint
	if err := collect(ctx, tx, `SELECT conname, contype::text, coalesce(conkey, '{}') FROM pg_constraint WHERE conrelid = $1 ORDER BY conname`, *oid, func(r pgx.Rows) error {
		var c constraint
		if err := r.Scan(&c.name, &c.kind, &c.keys); err != nil {
			return err
		}
		cons = append(cons, c)
		return nil
	}); err != nil {
		return err
	}
	for _, c := range cons {
		suffix, ok := constraintSuffix[c.kind]
		if !ok || deskdbChosenName.MatchString(c.name) {
			continue
		}
		column := first(c.keys)
		if c.kind == "p" {
			column = ""
		}
		base := derivedName(table, column, suffix)
		if hasDerivedForm(c.name, base) {
			continue
		}
		n := pickName(base, constraints, relations)
		statements = append(statements, "ALTER TABLE "+qualified+" RENAME CONSTRAINT "+pgx.Identifier{c.name}.Sanitize()+" TO "+pgx.Identifier{n}.Sanitize())
		retake(constraints, c.name, n)
		if c.kind == "p" || c.kind == "u" || c.kind == "x" {
			retake(relations, c.name, n)
		}
	}

	// Indexes that back no constraint.
	type index struct {
		name  string
		keys  []int16
		valid bool
	}
	var indexes []index
	if err := collect(ctx, tx, `
		SELECT c.relname, string_to_array(i.indkey::text, ' ')::int2[], i.indisvalid
		FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
		WHERE i.indrelid = $1 AND NOT EXISTS (
			SELECT 1 FROM pg_constraint k WHERE k.conrelid = $1 AND k.conindid = i.indexrelid AND k.contype IN ('p', 'u', 'x'))
		ORDER BY c.relname`, *oid, func(r pgx.Rows) error {
		var x index
		if err := r.Scan(&x.name, &x.keys, &x.valid); err != nil {
			return err
		}
		indexes = append(indexes, x)
		return nil
	}); err != nil {
		return err
	}
	for _, x := range indexes {
		if deskdbChosenName.MatchString(x.name) {
			continue
		}
		column := ""
		if len(x.keys) > 0 && x.keys[0] != 0 { // 0: an expression
			column = columns[x.keys[0]]
		}
		suffix := "idx"
		if !x.valid && ccnewName.MatchString(x.name) {
			// A copy a cancelled REINDEX CONCURRENTLY left behind: keep the
			// suffix the clean-up finds it by.
			suffix = "idx_ccnew"
		}
		base := derivedName(table, column, suffix)
		if hasDerivedForm(x.name, base) {
			continue
		}
		n := pickName(base, relations)
		statements = append(statements, "ALTER INDEX "+pgx.Identifier{schema, x.name}.Sanitize()+" RENAME TO "+pgx.Identifier{n}.Sanitize())
		retake(relations, x.name, n)
	}

	// Sequences of identity and serial columns.
	type sequence struct {
		name   string
		column int16
	}
	var sequences []sequence
	if err := collect(ctx, tx, `
		SELECT c.relname, d.refobjsubid::int2
		FROM pg_depend d JOIN pg_class c ON c.oid = d.objid
		WHERE d.classid = 'pg_class'::regclass AND d.refclassid = 'pg_class'::regclass
		  AND d.refobjid = $1 AND d.deptype IN ('a', 'i') AND c.relkind = 'S'
		ORDER BY c.relname`, *oid, func(r pgx.Rows) error {
		var s sequence
		if err := r.Scan(&s.name, &s.column); err != nil {
			return err
		}
		sequences = append(sequences, s)
		return nil
	}); err != nil {
		return err
	}
	for _, s := range sequences {
		base := derivedName(table, columns[s.column], "seq")
		if hasDerivedForm(s.name, base) {
			continue
		}
		n := pickName(base, relations)
		statements = append(statements, "ALTER SEQUENCE "+pgx.Identifier{schema, s.name}.Sanitize()+" RENAME TO "+pgx.Identifier{n}.Sanitize())
		retake(relations, s.name, n)
	}

	// Triggers other than DeskDB's own and PostgreSQL's internal ones.
	var trigs []string
	if err := collect(ctx, tx, `SELECT tgname FROM pg_trigger WHERE tgrelid = $1 AND NOT tgisinternal ORDER BY tgname`, *oid, func(r pgx.Rows) error {
		var name string
		if err := r.Scan(&name); err != nil {
			return err
		}
		trigs = append(trigs, name)
		return nil
	}); err != nil {
		return err
	}
	for _, name := range trigs {
		base := derivedName(table, "", "trigger")
		if deskdbChosenName.MatchString(name) || hasDerivedForm(name, base) {
			continue
		}
		n := pickName(base, triggers)
		statements = append(statements, "ALTER TRIGGER "+pgx.Identifier{name}.Sanitize()+" ON "+qualified+" RENAME TO "+pgx.Identifier{n}.Sanitize())
		retake(triggers, name, n)
	}

	if len(statements) == 0 {
		return nil
	}
	return ExecAsBases(ctx, tx, statements...)
}

// collect runs query with the one argument and calls each for every row.
func collect(ctx context.Context, tx pgx.Tx, query string, arg any, each func(pgx.Rows) error) error {
	rows, err := tx.Query(ctx, query, arg)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := each(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}
