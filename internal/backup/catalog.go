package backup

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// querier is what the catalog readers need; a pgx transaction satisfies it.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func quoteIdent(parts ...string) string { return pgx.Identifier(parts).Sanitize() }

// ErrUnsupported is wrapped by the error that a backup returns when a base
// schema holds an object that this engine does not know how to restore. The
// backup stops instead of leaving it out.
var ErrUnsupported = errors.New("backup: unsupported object in a base schema")

func unsupported(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrUnsupported, fmt.Sprintf(format, args...))
}

// checkSupported fails when the schema holds anything beyond what DeskDB
// creates in a base schema: plain tables with their columns (defaults,
// identity and generated columns), primary key, unique, check, foreign key
// and exclusion constraints, indexes, enabled triggers, and the sequences of
// identity columns. Anything else, from views to comments to privileges,
// would be lost by a restore, so it is an error here.
func checkSupported(ctx context.Context, q querier, schema string) error {
	// One query per kind of object keeps the messages specific.
	checks := []struct {
		what string
		sql  string
	}{
		{"a relation that is not an ordinary table, index or identity sequence", `
			SELECT c.relname || ' (kind ' || c.relkind::text || ')'
			FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1
			  AND (c.relkind NOT IN ('r', 'i', 'S')
			       OR (c.relkind = 'S' AND NOT EXISTS (
			           SELECT 1 FROM pg_depend d
			           WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid
			             AND d.refclassid = 'pg_class'::regclass AND d.deptype = 'i')))`},
		{"a table with options this engine does not restore (unlogged, partitioned, inherited, typed, RLS, storage parameters, custom tablespace, privileges or replica identity)", `
			SELECT c.relname
			FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1 AND c.relkind = 'r'
			  AND (c.relpersistence <> 'p' OR c.relispartition OR c.relhassubclass OR c.reloftype <> 0
			       OR c.relrowsecurity OR c.relforcerowsecurity OR c.reloptions IS NOT NULL
			       OR c.reltablespace <> 0 OR c.relacl IS NOT NULL OR c.relreplident <> 'd'
			       OR EXISTS (SELECT 1 FROM pg_inherits i WHERE i.inhrelid = c.oid))`},
		{"an index with a tablespace, storage parameters or privileges", `
			SELECT c.relname
			FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1 AND c.relkind = 'i'
			  AND (c.reltablespace <> 0 OR c.relacl IS NOT NULL)`},
		{"an invalid index", `
			SELECT c.relname
			FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1 AND NOT i.indisvalid`},
		{"a function or procedure", `
			SELECT p.proname FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = $1`},
		{"a user-defined type", `
			SELECT t.typname FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
			WHERE n.nspname = $1
			  AND (t.typtype IN ('e', 'd', 'r', 'm')
			       OR (t.typtype = 'c' AND EXISTS (SELECT 1 FROM pg_class c WHERE c.oid = t.typrelid AND c.relkind = 'c')))`},
		{"a rewrite rule", `
			SELECT r.rulename FROM pg_rewrite r JOIN pg_class c ON c.oid = r.ev_class JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1`},
		{"a row-level security policy", `
			SELECT p.polname FROM pg_policy p JOIN pg_class c ON c.oid = p.polrelid JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1`},
		{"extended statistics", `
			SELECT s.stxname FROM pg_statistic_ext s JOIN pg_namespace n ON n.oid = s.stxnamespace WHERE n.nspname = $1`},
		{"a comment on an object", `
			SELECT d.objoid::text FROM pg_description d JOIN pg_class c ON c.oid = d.objoid AND d.classoid = 'pg_class'::regclass
			JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1`},
		{"a trigger that is not enabled", `
			SELECT t.tgname FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1 AND NOT t.tgisinternal AND t.tgenabled <> 'O'`},
		{"a constraint of a kind this engine does not restore", `
			SELECT k.conname FROM pg_constraint k JOIN pg_namespace n ON n.oid = k.connamespace
			WHERE n.nspname = $1 AND k.contype NOT IN ('p', 'u', 'f', 'c', 'x', 'n', 't')`},
		{"an identity sequence with non-default options", `
			SELECT s.seqrelid::regclass::text
			FROM pg_sequence s JOIN pg_class c ON c.oid = s.seqrelid JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1
			  AND (s.seqstart <> 1 OR s.seqincrement <> 1 OR s.seqmin <> 1 OR s.seqcache <> 1 OR s.seqcycle
			       OR s.seqmax <> CASE s.seqtypid WHEN 'int2'::regtype THEN 32767 WHEN 'int4'::regtype THEN 2147483647 ELSE 9223372036854775807 END)`},
	}
	for _, c := range checks {
		var found []string
		rows, err := q.Query(ctx, c.sql, schema)
		if err != nil {
			return fmt.Errorf("backup: inspect schema %s: %w", schema, err)
		}
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				rows.Close()
				return fmt.Errorf("backup: inspect schema %s: %w", schema, err)
			}
			found = append(found, name)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("backup: inspect schema %s: %w", schema, err)
		}
		if len(found) > 0 {
			return unsupported("schema %s has %s: %s", schema, c.what, strings.Join(found, ", "))
		}
	}
	return nil
}

// schemaExclusions are the parts of a base schema that a base archive leaves
// out: the new columns of running field conversions (table -> columns) and
// the triggers that note writes for them.
type schemaExclusions struct {
	columns            map[string]map[string]bool
	conversionTriggers bool
}

func (x schemaExclusions) column(table, column string) bool { return x.columns[table][column] }

// conversionFunction is the trigger function of a running field conversion
// (migration 0031).
const conversionFunction = "deskdb.conversion_note_write"

// runningConversions reads, in the backup's snapshot, the conversions that run
// on the tables of a base schema.
func runningConversions(ctx context.Context, q querier, schema string) (schemaExclusions, error) {
	x := schemaExclusions{columns: map[string]map[string]bool{}, conversionTriggers: true}
	rows, err := q.Query(ctx, `
		SELECT t.physical_name, fc.new_column
		FROM deskdb.field_conversions fc
		JOIN deskdb.tables t ON t.id = fc.table_id
		JOIN deskdb.bases b ON b.id = t.base_id
		WHERE b.schema_name = $1 AND fc.state = 'running'`, schema)
	if err != nil {
		return x, fmt.Errorf("backup: read running field conversions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var table, column string
		if err := rows.Scan(&table, &column); err != nil {
			return x, err
		}
		if x.columns[table] == nil {
			x.columns[table] = map[string]bool{}
		}
		x.columns[table][column] = true
	}
	return x, rows.Err()
}

// describeSchema reads the DDL of a base schema from the catalog. The caller
// has set search_path to pg_catalog, so every name the server prints is
// schema-qualified. ex names what to leave out.
func describeSchema(ctx context.Context, q querier, schema string, ex schemaExclusions) (SchemaDump, error) {
	if err := checkSupported(ctx, q, schema); err != nil {
		return SchemaDump{}, err
	}
	dump := SchemaDump{Name: schema}

	tableRows, err := q.Query(ctx, `
		SELECT c.oid::bigint, c.relname
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relkind = 'r' ORDER BY c.relname`, schema)
	if err != nil {
		return dump, fmt.Errorf("backup: list tables of %s: %w", schema, err)
	}
	type tableRef struct {
		oid  int64
		name string
	}
	var refs []tableRef
	for tableRows.Next() {
		var r tableRef
		if err := tableRows.Scan(&r.oid, &r.name); err != nil {
			tableRows.Close()
			return dump, err
		}
		refs = append(refs, r)
	}
	tableRows.Close()
	if err := tableRows.Err(); err != nil {
		return dump, err
	}

	for _, ref := range refs {
		t := TableDump{Name: ref.name}
		cols, err := describeColumns(ctx, q, schema, ref.oid)
		if err != nil {
			return dump, err
		}
		skip := []string{}
		for _, c := range cols {
			if ex.column(ref.name, c.Name) {
				skip = append(skip, c.Name)
				continue
			}
			t.Columns = append(t.Columns, c)
		}
		// Constraints and indexes that involve a left-out column go with it.
		if t.Constraints, err = describeObjects(ctx, q, `
			SELECT k.conname, pg_get_constraintdef(k.oid), k.contype::text
			FROM pg_constraint k
			WHERE k.conrelid = $1::oid AND k.contype IN ('p', 'u', 'f', 'c', 'x')
			  AND NOT EXISTS (SELECT 1 FROM pg_attribute a
			                  WHERE a.attrelid = k.conrelid AND a.attname = ANY($2::text[]) AND a.attnum = ANY(k.conkey))
			ORDER BY CASE k.contype WHEN 'p' THEN 0 WHEN 'u' THEN 1 WHEN 'x' THEN 2 WHEN 'c' THEN 3 ELSE 4 END, k.conname`, true, ref.oid, skip); err != nil {
			return dump, err
		}
		// An index that backs a constraint is created with the constraint.
		if t.Indexes, err = describeObjects(ctx, q, `
			SELECT c.relname, pg_get_indexdef(i.indexrelid), ''
			FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
			WHERE i.indrelid = $1::oid
			  AND NOT EXISTS (SELECT 1 FROM pg_depend d
			                  WHERE d.classid = 'pg_class'::regclass AND d.objid = i.indexrelid
			                    AND d.refclassid = 'pg_constraint'::regclass AND d.deptype = 'i')
			  AND NOT EXISTS (SELECT 1 FROM pg_attribute a
			                  WHERE a.attrelid = i.indrelid AND a.attname = ANY($2::text[])
			                    AND a.attnum = ANY(i.indkey::int2[]))
			ORDER BY c.relname`, false, ref.oid, skip); err != nil {
			return dump, err
		}
		if t.Triggers, err = describeObjects(ctx, q, `
			SELECT t.tgname, pg_get_triggerdef(t.oid), ''
			FROM pg_trigger t WHERE t.tgrelid = $1::oid AND NOT t.tgisinternal
			  AND NOT ($2::bool AND t.tgfoid IS NOT DISTINCT FROM to_regproc($3))
			ORDER BY t.tgname`, false, ref.oid, ex.conversionTriggers, conversionFunction); err != nil {
			return dump, err
		}
		dump.Tables = append(dump.Tables, t)
	}
	return dump, nil
}

func describeColumns(ctx context.Context, q querier, schema string, oid int64) ([]ColumnDump, error) {
	rows, err := q.Query(ctx, `
		SELECT a.attname, format_type(a.atttypid, a.atttypmod), a.attnotnull,
		       a.attidentity::text, a.attgenerated::text,
		       COALESCE(pg_get_expr(d.adbin, d.adrelid), ''),
		       CASE WHEN a.attcollation <> t.typcollation
		            THEN quote_ident(cn.nspname) || '.' || quote_ident(co.collname) ELSE '' END
		FROM pg_attribute a
		JOIN pg_type t ON t.oid = a.atttypid
		LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
		LEFT JOIN pg_collation co ON co.oid = a.attcollation AND a.attcollation <> t.typcollation
		LEFT JOIN pg_namespace cn ON cn.oid = co.collnamespace
		WHERE a.attrelid = $1::oid AND a.attnum > 0 AND NOT a.attisdropped
		ORDER BY a.attnum`, oid)
	if err != nil {
		return nil, fmt.Errorf("backup: read columns of %s: %w", schema, err)
	}
	defer rows.Close()
	var cols []ColumnDump
	for rows.Next() {
		var c ColumnDump
		var identity, generated, expr string
		if err := rows.Scan(&c.Name, &c.Type, &c.NotNull, &identity, &generated, &expr, &c.Collation); err != nil {
			return nil, err
		}
		switch identity {
		case "a":
			c.Identity = "ALWAYS"
		case "d":
			c.Identity = "BY DEFAULT"
		}
		switch generated {
		case "s":
			c.Generated, c.GeneratedKind = expr, "STORED"
		case "v":
			c.Generated, c.GeneratedKind = expr, "VIRTUAL"
		case "":
			c.Default = expr
		default:
			return nil, unsupported("column %s.%s has generated kind %q", schema, c.Name, generated)
		}
		cols = append(cols, c)
	}
	return cols, rows.Err()
}

func describeObjects(ctx context.Context, q querier, sql string, withType bool, args ...any) ([]ObjectDef, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("backup: read table objects: %w", err)
	}
	defer rows.Close()
	var out []ObjectDef
	for rows.Next() {
		var o ObjectDef
		var typ string
		if err := rows.Scan(&o.Name, &o.Def, &typ); err != nil {
			return nil, err
		}
		if withType {
			o.Type = typ
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// createTableSQL is the CREATE TABLE statement for a dumped table. Constraints,
// indexes and triggers come later, after the data is loaded.
func createTableSQL(schema string, t TableDump) string {
	var b strings.Builder
	b.WriteString("CREATE TABLE " + quoteIdent(schema, t.Name) + " (\n")
	for i, c := range t.Columns {
		if i > 0 {
			b.WriteString(",\n")
		}
		b.WriteString("\t" + quoteIdent(c.Name) + " " + c.Type)
		if c.Collation != "" {
			b.WriteString(" COLLATE " + c.Collation)
		}
		switch {
		case c.Identity != "":
			b.WriteString(" GENERATED " + c.Identity + " AS IDENTITY")
		case c.Generated != "":
			b.WriteString(" GENERATED ALWAYS AS (" + c.Generated + ") " + c.GeneratedKind)
		case c.Default != "":
			b.WriteString(" DEFAULT " + c.Default)
		}
		if c.NotNull {
			b.WriteString(" NOT NULL")
		}
	}
	b.WriteString("\n)")
	return b.String()
}

// copyColumns are the columns a COPY carries: every column that is not
// generated, because the server computes those.
func copyColumns(t TableDump) []string {
	var out []string
	for _, c := range t.Columns {
		if c.Generated == "" {
			out = append(out, c.Name)
		}
	}
	return out
}

func quoteList(cols []string) string {
	q := make([]string, len(cols))
	for i, c := range cols {
		q[i] = quoteIdent(c)
	}
	return strings.Join(q, ", ")
}

// retarget rewrites a definition that the server printed for schema from to
// the schema to. Index and trigger definitions name their table after " ON ",
// foreign keys name the referenced table after " REFERENCES ".
func retarget(def, from, to string) string {
	if from == to {
		return def
	}
	// The server quotes a name only when it has to, so both spellings occur.
	t := quoteIdent(to) + "."
	for _, f := range []string{from + ".", quoteIdent(from) + "."} {
		def = strings.Replace(def, " ON "+f, " ON "+t, 1)
		def = strings.ReplaceAll(def, " REFERENCES "+f, " REFERENCES "+t)
	}
	return def
}
