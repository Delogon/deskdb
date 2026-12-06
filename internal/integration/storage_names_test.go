package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/tables"
)

var (
	tableIDName  = regexp.MustCompile(`^t_[0-9a-f]{16}$`)
	columnIDName = regexp.MustCompile(`^f_[0-9a-f]{16}$`)
)

var systemColumnNames = map[string]bool{"id": true, "created_at": true, "created_by": true, "updated_at": true, "updated_by": true}

// storageNamesOf returns the PostgreSQL names of every table of the schema and
// their columns, read from the catalog.
func storageNamesOf(t testing.TB, pool *pgxpool.Pool, schema string) (tablesFound, columnsFound []string) {
	t.Helper()
	rows, err := pool.Query(context.Background(), `
		SELECT c.relname, '' FROM pg_class c WHERE c.relnamespace = $1::regnamespace AND c.relkind = 'r'
		UNION ALL
		SELECT c.relname, a.attname FROM pg_class c JOIN pg_attribute a ON a.attrelid = c.oid
		WHERE c.relnamespace = $1::regnamespace AND c.relkind = 'r' AND a.attnum > 0 AND NOT a.attisdropped
		ORDER BY 1, 2`, schema)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var table, column string
		if err := rows.Scan(&table, &column); err != nil {
			t.Fatal(err)
		}
		if column == "" {
			tablesFound = append(tablesFound, table)
		} else {
			columnsFound = append(columnsFound, table+"."+column)
		}
	}
	return tablesFound, columnsFound
}

// wantIDNames fails unless every table and every non-system column of the
// schema, and the primary key's index, has the id form.
func wantIDNames(t testing.TB, pool *pgxpool.Pool, schema string) {
	t.Helper()
	tbls, cols := storageNamesOf(t, pool, schema)
	if len(tbls) == 0 {
		t.Fatalf("schema %s has no tables", schema)
	}
	for _, name := range tbls {
		if !tableIDName.MatchString(name) {
			t.Errorf("table %s.%s does not have an id name", schema, name)
		}
		var pkey string
		if err := pool.QueryRow(context.Background(), `SELECT conname FROM pg_constraint WHERE conrelid = $1::regclass AND contype = 'p'`,
			pgx.Identifier{schema, name}.Sanitize()).Scan(&pkey); err != nil || pkey != name+"_pkey" {
			t.Errorf("the primary key of %s is %q (%v), want %s_pkey", name, pkey, err, name)
		}
	}
	for _, c := range cols {
		column := c[strings.IndexByte(c, '.')+1:]
		if !systemColumnNames[column] && !columnIDName.MatchString(column) {
			t.Errorf("column %s.%s does not have an id name", schema, c)
		}
	}
	// The same in the metadata: what deskdb.* records is what PostgreSQL has.
	var mismatched int
	if err := pool.QueryRow(context.Background(), `
		SELECT (SELECT count(*) FROM deskdb.tables t JOIN deskdb.bases b ON b.id = t.base_id
		        WHERE b.schema_name = $1 AND to_regclass(quote_ident($1) || '.' || quote_ident(t.physical_name)) IS NULL)
		     + (SELECT count(*) FROM deskdb.fields f JOIN deskdb.tables t ON t.id = f.table_id JOIN deskdb.bases b ON b.id = t.base_id
		        WHERE b.schema_name = $1 AND f.physical_name <> '' AND NOT EXISTS (
		          SELECT 1 FROM pg_attribute a WHERE a.attrelid = to_regclass(quote_ident($1) || '.' || quote_ident(t.physical_name))
		            AND a.attname = f.physical_name AND NOT a.attisdropped))`, schema).Scan(&mismatched); err != nil {
		t.Fatal(err)
	}
	if mismatched != 0 {
		t.Errorf("%d tables or fields of deskdb.* name something PostgreSQL does not have", mismatched)
	}
	for _, n := range catalogNamesOf(t, pool, schema) {
		if !neutralCatalogName.MatchString(n[strings.IndexByte(n, ' ')+1:]) {
			t.Errorf("%s in %s does not have a neutral name", n, schema)
		}
	}
}

// neutralCatalogName is what a name in a base schema may look like: an id
// name, a name PostgreSQL derives from id names and system columns, or a name
// DeskDB chooses itself (unique field index, managed index, triggers).
var neutralCatalogName = regexp.MustCompile(`^(?:_?t_[0-9a-f]{16}` +
	`|t_[0-9a-f]{16}(?:_(?:f_[0-9a-f]{16}|id|created_at|created_by|updated_at|updated_by))?_(?:pkey|key|excl|fkey|check|not_null|idx|seq|trigger)[0-9]*` +
	`|db_uniq_[0-9a-f]{32}|di_[0-9a-f]{12}|touch_updated|conv_[0-9a-f]{32})$`)

// catalogNamesOf lists every name the catalog holds for objects of the
// schema, as "<catalog> <name>": relations of every kind (tables, indexes,
// sequences), types, constraints and non-internal triggers.
func catalogNamesOf(t testing.TB, pool *pgxpool.Pool, schema string) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `
		SELECT 'pg_class/' || relkind::text || ' ' || relname FROM pg_class WHERE relnamespace = $1::regnamespace
		UNION ALL SELECT 'pg_type ' || typname FROM pg_type WHERE typnamespace = $1::regnamespace
		UNION ALL SELECT 'pg_constraint/' || contype::text || ' ' || conname FROM pg_constraint WHERE connamespace = $1::regnamespace
		UNION ALL SELECT 'pg_trigger ' || g.tgname FROM pg_trigger g JOIN pg_class c ON c.oid = g.tgrelid
		          WHERE c.relnamespace = $1::regnamespace AND NOT g.tgisinternal
		ORDER BY 1`, schema)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return out
}

var nonWord = regexp.MustCompile(`[^a-z0-9]+`)

// makeReadable turns the database into what layout 1 wrote: every table and
// column named after what people call it, the primary key index named by
// PostgreSQL after the table, and the stored layout set to 1. It uses raw DDL
// and does not use the code under test.
func makeReadable(t testing.TB, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	type tbl struct{ id, schema, physical, name string }
	rows, err := pool.Query(ctx, `SELECT t.id::text, b.schema_name, t.physical_name, t.name FROM deskdb.tables t
		JOIN deskdb.bases b ON b.id = t.base_id ORDER BY t.created_at, t.id`)
	if err != nil {
		t.Fatal(err)
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (tbl, error) {
		var x tbl
		return x, r.Scan(&x.id, &x.schema, &x.physical, &x.name)
	})
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{}
	for _, x := range all {
		readable := strings.Trim(nonWord.ReplaceAllString(strings.ToLower(x.name), "_"), "_")
		for n := 2; used[x.schema+"."+readable]; n++ {
			readable = fmt.Sprintf("%s_%d", strings.TrimSuffix(readable, fmt.Sprintf("_%d", n-1)), n)
		}
		used[x.schema+"."+readable] = true
		old := pgx.Identifier{x.schema, x.physical}.Sanitize()
		stmts, meta := []string{}, []string{}
		// Columns of live and trashed fields, and of a running conversion.
		frows, err := pool.Query(ctx, `SELECT id::text, physical_name, name FROM deskdb.fields WHERE table_id = $1 AND physical_name <> '' ORDER BY ordinal, id`, x.id)
		if err != nil {
			t.Fatal(err)
		}
		type fld struct{ id, physical, name string }
		fields, err := pgx.CollectRows(frows, func(r pgx.CollectableRow) (fld, error) {
			var f fld
			return f, r.Scan(&f.id, &f.physical, &f.name)
		})
		if err != nil {
			t.Fatal(err)
		}
		cols := map[string]bool{"id": true, "created_at": true, "created_by": true, "updated_at": true, "updated_by": true}
		for _, f := range fields {
			if systemColumnNames[f.physical] {
				continue
			}
			col := "col_" + strings.Trim(nonWord.ReplaceAllString(strings.ToLower(f.name), "_"), "_")
			for n := 2; cols[col]; n++ {
				col = fmt.Sprintf("col_%s_%d", strings.Trim(nonWord.ReplaceAllString(strings.ToLower(f.name), "_"), "_"), n)
			}
			cols[col] = true
			stmts = append(stmts, "ALTER TABLE "+old+" RENAME COLUMN "+pgx.Identifier{f.physical}.Sanitize()+" TO "+pgx.Identifier{col}.Sanitize())
			meta = append(meta, fmt.Sprintf("UPDATE deskdb.fields SET physical_name = %s WHERE table_id = '%s' AND physical_name = %s",
				quoteLit(col), x.id, quoteLit(f.physical)))
			meta = append(meta, fmt.Sprintf("UPDATE deskdb.field_conversions SET new_column = %s WHERE table_id = '%s' AND new_column = %s",
				quoteLit(col), x.id, quoteLit(f.physical)))
		}
		stmts = append(stmts,
			"ALTER TABLE "+old+" RENAME TO "+pgx.Identifier{readable}.Sanitize(),
			"ALTER TABLE "+pgx.Identifier{x.schema, readable}.Sanitize()+" RENAME CONSTRAINT "+pgx.Identifier{x.physical + "_pkey"}.Sanitize()+" TO "+pgx.Identifier{readable + "_pkey"}.Sanitize())
		meta = append(meta, fmt.Sprintf("UPDATE deskdb.tables SET physical_name = %s WHERE id = '%s'", quoteLit(readable), x.id))
		if err := db.ExecAsBases(ctx, pool, stmts...); err != nil {
			t.Fatalf("make %s readable: %v", x.name, err)
		}
		// What PostgreSQL named after the table and column when layout 1
		// created them: identity sequences, unique and not-null constraints
		// (and the unique constraints' indexes).
		derivedReadable(t, pool, x.schema, readable)
		for _, m := range meta {
			if _, err := pool.Exec(ctx, m); err != nil {
				t.Fatalf("record the readable names of %s: %v", x.name, err)
			}
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE deskdb.instance_meta SET value = '1' WHERE key = 'layout_version'`); err != nil {
		t.Fatal(err)
	}
}

// derivedReadable renames the sequences and the unique and not-null
// constraints of the table to what PostgreSQL calls them on the table's and
// columns' current names, as for a table created with those names.
func derivedReadable(t testing.TB, pool *pgxpool.Pool, schema, table string) {
	t.Helper()
	ctx := context.Background()
	qualified := pgx.Identifier{schema, table}.Sanitize()
	rows, err := pool.Query(ctx, `
		SELECT 'ALTER SEQUENCE ' || quote_ident($2) || '.' || quote_ident(s.relname) || ' RENAME TO ' || quote_ident($3 || '_' || a.attname || '_seq')
		FROM pg_depend d JOIN pg_class s ON s.oid = d.objid
		JOIN pg_attribute a ON a.attrelid = d.refobjid AND a.attnum = d.refobjsubid
		WHERE d.classid = 'pg_class'::regclass AND d.refobjid = $1::regclass AND d.deptype IN ('a', 'i') AND s.relkind = 'S'
		UNION ALL
		SELECT 'ALTER TABLE ' || $1 || ' RENAME CONSTRAINT ' || quote_ident(k.conname) || ' TO ' ||
		       quote_ident($3 || '_' || a.attname || CASE k.contype WHEN 'u' THEN '_key' ELSE '_not_null' END)
		FROM pg_constraint k JOIN pg_attribute a ON a.attrelid = k.conrelid AND a.attnum = k.conkey[1]
		WHERE k.conrelid = $1::regclass AND k.contype IN ('u', 'n')`, qualified, schema, table)
	if err != nil {
		t.Fatal(err)
	}
	stmts, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if err := db.ExecAsBases(ctx, pool, stmts...); err != nil {
		t.Fatalf("give %s readable derived names: %v", table, err)
	}
}

func quoteLit(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func TestNewTablesAndFieldsHaveIDNamesAndRenamesKeepThem(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Layoffs 2027")
	status := addField(admin, table.ID, "HIV status", "text", nil)
	count := addField(admin, table.ID, "Count", "number", nil)
	admin.ok(http.MethodPatch, url("fields", status.ID.String()), map[string]bool{"unique": true}, nil)
	recs := addRecordsWith(admin, table.ID, []api.RecordInput{{Values: map[string]any{status.ID.String(): "x", count.ID.String(): 4}}})

	wantIDNames(t, s.pool, s.schemaOf(base.ID))
	_, physicalBefore := s.physical(table.ID)
	var columnBefore string
	if err := s.pool.QueryRow(context.Background(), `SELECT physical_name FROM deskdb.fields WHERE id = $1`, status.ID).Scan(&columnBefore); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{physicalBefore, columnBefore} {
		if strings.Contains(name, "layoffs") || strings.Contains(name, "hiv") {
			t.Fatalf("a storage name carries a human name: %s", name)
		}
	}

	// A rename changes the label only.
	admin.send(http.MethodPatch, apiPrefix+"/tables/"+table.ID.String(), map[string]string{"name": "Staff 2028"}).wantStatus(http.StatusOK)
	updateField(admin, status.ID, map[string]any{"name": "Condition"}).wantStatus(http.StatusOK)
	_, physicalAfter := s.physical(table.ID)
	var columnAfter string
	if err := s.pool.QueryRow(context.Background(), `SELECT physical_name FROM deskdb.fields WHERE id = $1`, status.ID).Scan(&columnAfter); err != nil {
		t.Fatal(err)
	}
	if physicalAfter != physicalBefore || columnAfter != columnBefore {
		t.Fatalf("a rename changed the storage names: %s.%s became %s.%s", physicalBefore, columnBefore, physicalAfter, columnAfter)
	}
	got := recordsOf(admin, table.ID)
	if len(got) != 1 || got[0].ID != recs[0].ID || !strings.Contains(fmt.Sprint(got[0].Values), "x") {
		t.Fatalf("records after the renames: %+v", got)
	}
	if getTable(admin, table.ID).Name != "Staff 2028" || fieldNamed(admin, getTable(admin, table.ID), "Condition").ID != status.ID {
		t.Fatal("the names were not stored")
	}
	// The unique rule still holds on the renamed field.
	admin.send(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/records",
		map[string]any{"records": []api.RecordInput{{Values: map[string]any{status.ID.String(): "x"}}}}).wantStatus(http.StatusConflict)
	// A duplicate table gets names of its own.
	var dup api.Table
	admin.ok(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/duplicate", map[string]any{"name": "Copy", "includeRecords": true}, &dup)
	wantIDNames(t, s.pool, s.schemaOf(base.ID))
	if _, p := s.physical(dup.ID); p == physicalBefore {
		t.Fatal("the duplicate shares a storage name")
	}
}

// fingerprint is what must be the same before and after the layout step.
type storageFingerprint struct {
	Records    map[string]string
	Links      int
	History    int
	Trash      int
	Uniques    int
	TableCount int
}

func fingerprintOf(t testing.TB, in *snapInstance, tableIDs ...uuid.UUID) storageFingerprint {
	t.Helper()
	f := storageFingerprint{Records: map[string]string{}}
	for _, id := range tableIDs {
		b, err := json.Marshal(recordsOf(in.admin, id))
		if err != nil {
			t.Fatal(err)
		}
		f.Records[id.String()] = string(b)
	}
	f.Links = in.s.count(`SELECT count(*) FROM deskdb.links`)
	f.History = in.s.count(`SELECT count(*) FROM deskdb.record_history`)
	f.Trash = in.s.count(`SELECT count(*) FROM deskdb.trash`)
	f.Uniques = in.s.count(`SELECT count(*) FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
		WHERE c.relname LIKE 'db\_uniq\_%' AND i.indisunique AND i.indisvalid`)
	f.TableCount = in.s.count(`SELECT count(*) FROM deskdb.tables`)
	return f
}

// oldLayoutInstance builds a base with data, links, history, a unique field,
// a trashed table, a trashed field and a trashed record, and rewrites its
// storage to the readable names layout 1 used.
func oldLayoutInstance(t *testing.T) (in *snapInstance, extra, scratch api.Field, extraTable api.Table, deleted api.Record) {
	in = buildSnapInstance(t)
	admin := in.admin
	extraTable = createTable(admin, in.base.ID, "Layoffs 2027")
	addField(admin, extraTable.ID, "HIV status", "text", nil)
	addField(admin, extraTable.ID, "Case no", "autoNumber", nil)
	addField(admin, in.tasks.ID, "Ticket no", "autoNumber", nil)
	extra = addField(admin, in.tasks.ID, "Extra notes", "text", nil)
	scratch = addField(admin, in.tasks.ID, "Scratch", "text", nil)
	deleted = addRecords(admin, in.tasks, "Doomed")[0]
	updateRecords(admin, in.tasks.ID, api.RecordPatch{ID: in.records[1].ID, Values: map[string]any{extra.ID.String(): "edited"}})
	deleteRecords(admin, in.tasks.ID, deleted.ID)
	admin.send(http.MethodDelete, apiPrefix+"/fields/"+scratch.ID.String(), nil).wantStatus(http.StatusNoContent)
	admin.send(http.MethodDelete, apiPrefix+"/tables/"+extraTable.ID.String(), nil).wantStatus(http.StatusNoContent)
	return in, extra, scratch, extraTable, deleted
}

func TestLayoutStepConvertsReadableNames(t *testing.T) {
	in, extra, scratch, extraTable, deleted := oldLayoutInstance(t)
	ctx := context.Background()
	admin, pool := in.admin, in.s.pool
	schema := in.s.schemaOf(in.base.ID)
	want := fingerprintOf(t, in, in.tasks.ID, in.people.ID)
	if want.Links == 0 || want.History == 0 || want.Trash < 3 || want.Uniques == 0 {
		t.Fatalf("the fixture is too thin: %+v", want)
	}

	makeReadable(t, pool)
	_, cols := storageNamesOf(t, pool, schema)
	if !slices_contains(cols, "col_extra_notes") && !hasSuffixIn(cols, ".col_extra_notes") {
		t.Fatalf("the fixture is not readable: %v", cols)
	}
	if layout, _ := db.StoredLayout(ctx, pool); layout != 1 {
		t.Fatalf("layout %d", layout)
	}
	wantCatalogName(t, pool, schema, "layoffs_2027_col_case_no_seq", "tasks_col_ticket_no_key")

	from, to, err := db.UpgradeLayout(ctx, pool)
	if err != nil || from != 1 || to != db.LayoutVersion {
		t.Fatalf("upgrade layout: %d -> %d, %v", from, to, err)
	}
	wantIDNames(t, pool, schema)
	if got := fingerprintOf(t, in, in.tasks.ID, in.people.ID); !reflect.DeepEqual(got, want) {
		t.Fatalf("the data changed:\n got %+v\nwant %+v", got, want)
	}

	// A second run changes nothing.
	tbls1, cols1 := storageNamesOf(t, pool, schema)
	meta1 := metadataNames(t, pool)
	catalog1 := catalogNamesOf(t, pool, schema)
	from, to, err = db.UpgradeLayout(ctx, pool)
	if err != nil || from != db.LayoutVersion || to != db.LayoutVersion {
		t.Fatalf("second run: %d -> %d, %v", from, to, err)
	}
	// The step itself, run again over converted data, is a no-op too.
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return db.UpgradeBaseLayout(ctx, tx, 1, db.LayoutScope{})
	}); err != nil {
		t.Fatalf("the step on converted data: %v", err)
	}
	tbls2, cols2 := storageNamesOf(t, pool, schema)
	if !reflect.DeepEqual(tbls1, tbls2) || !reflect.DeepEqual(cols1, cols2) || !reflect.DeepEqual(meta1, metadataNames(t, pool)) ||
		!reflect.DeepEqual(catalog1, catalogNamesOf(t, pool, schema)) {
		t.Fatal("a second run changed names")
	}

	// The unique index still enforces its rule, new writes work, history grows.
	admin.send(http.MethodPost, apiPrefix+"/tables/"+in.tasks.ID.String()+"/records",
		map[string]any{"records": []api.RecordInput{{Values: map[string]any{in.main: "dup", in.code.ID.String(): "A-1"}}}}).wantStatus(http.StatusConflict)
	historyBefore := in.s.count(`SELECT count(*) FROM deskdb.record_history`)
	updateRecords(admin, in.tasks.ID, api.RecordPatch{ID: in.records[0].ID, Values: map[string]any{in.points.ID.String(): 9, extra.ID.String(): "after"}})
	if in.s.count(`SELECT count(*) FROM deskdb.record_history`) <= historyBefore {
		t.Fatal("no history after the upgrade")
	}

	// The trash still restores: a record, a field with its values and a table.
	restore(admin, trashItem(admin, in.ws.ID, "record", deleted.ID)).wantStatus(http.StatusOK)
	restore(admin, trashItem(admin, in.ws.ID, "field", scratch.ID)).wantStatus(http.StatusOK)
	restore(admin, trashItem(admin, in.ws.ID, "table", extraTable.ID)).wantStatus(http.StatusOK)
	found := false
	for _, r := range recordsOf(admin, in.tasks.ID) {
		found = found || r.ID == deleted.ID
	}
	if !found {
		t.Fatal("the trashed record did not come back")
	}
	if got := fieldNamed(admin, getTable(admin, in.tasks.ID), "Scratch"); got.ID != scratch.ID {
		t.Fatal("the trashed field did not come back")
	}
	if len(getTable(admin, extraTable.ID).Fields) < 2 {
		t.Fatal("the trashed table lost its fields")
	}
	// A purge drops the renamed column.
	admin.send(http.MethodDelete, apiPrefix+"/fields/"+scratch.ID.String(), nil).wantStatus(http.StatusNoContent)
	purge(admin, trashItem(admin, in.ws.ID, "field", scratch.ID)).wantStatus(http.StatusNoContent)
	wantIDNames(t, pool, schema)
}

// wantCatalogName fails unless the schema holds every one of names (as a
// relation or a constraint): the fixture really has the readable names.
func wantCatalogName(t testing.TB, pool *pgxpool.Pool, schema string, names ...string) {
	t.Helper()
	have := map[string]bool{}
	for _, n := range catalogNamesOf(t, pool, schema) {
		have[n[strings.IndexByte(n, ' ')+1:]] = true
	}
	for _, n := range names {
		if !have[n] {
			t.Fatalf("the fixture has no %s in %s: %v", n, schema, catalogNamesOf(t, pool, schema))
		}
	}
}

// An install (or a base archive) that ran layout step 2 before step 3 existed
// has id names for its tables and columns, and readable names on what
// PostgreSQL named after them. Step 3 renames those and nothing DeskDB named
// itself, once (M6 review OP1).
func TestLayoutStep3NeutralisesDerivedNames(t *testing.T) {
	in := buildSnapInstance(t)
	ctx := context.Background()
	admin, pool := in.admin, in.s.pool
	schema := in.s.schemaOf(in.base.ID)
	layoffs := createTable(admin, in.base.ID, "Layoffs 2027")
	status := addField(admin, layoffs.ID, "HIV status", "text", nil)
	admin.ok(http.MethodPatch, url("fields", status.ID.String()), map[string]bool{"unique": true}, nil)
	caseNo := addField(admin, layoffs.ID, "Case no", "autoNumber", nil)
	addRecordsWith(admin, layoffs.ID, []api.RecordInput{{Values: map[string]any{status.ID.String(): "a"}}})
	_, table := in.s.physical(layoffs.ID)
	qualified := pgx.Identifier{schema, table}.Sanitize()
	statusCol, caseCol := in.s.columnOf(status), in.s.columnOf(caseNo)

	// A managed index (M7-D02) is named by DeskDB and must keep its name.
	const managed = "di_0123456789ab"
	if err := db.ExecAsBases(ctx, pool,
		"CREATE INDEX "+managed+" ON "+qualified+" ("+pgx.Identifier{statusCol}.Sanitize()+")",
		// What step 2 left of a table created at layout 1.
		"ALTER SEQUENCE "+pgx.Identifier{schema, table + "_" + caseCol + "_seq"}.Sanitize()+" RENAME TO layoffs_2027_case_no_seq",
		"ALTER TABLE "+qualified+" RENAME CONSTRAINT "+pgx.Identifier{table + "_" + caseCol + "_key"}.Sanitize()+" TO layoffs_2027_case_no_key",
		"CREATE INDEX layoffs_2027_hiv_status_idx ON "+qualified+" (lower("+pgx.Identifier{statusCol}.Sanitize()+"))",
		"ALTER TABLE "+qualified+" ADD CONSTRAINT layoffs_2027_hiv_status_check CHECK (length("+pgx.Identifier{statusCol}.Sanitize()+") < 1000)",
		"CREATE TRIGGER layoffs_2027_touch BEFORE UPDATE ON "+qualified+" FOR EACH ROW EXECUTE FUNCTION deskdb.touch_updated()",
	); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE deskdb.instance_meta SET value = '2' WHERE key = 'layout_version'`); err != nil {
		t.Fatal(err)
	}
	readable := []string{"layoffs_2027_case_no_seq", "layoffs_2027_case_no_key", "layoffs_2027_hiv_status_idx", "layoffs_2027_hiv_status_check", "layoffs_2027_touch"}
	wantCatalogName(t, pool, schema, readable...)
	eng := in.s.engine(in.dataDir)
	path, res := writeArchive(t, eng, backup.OneBase(in.base.ID))
	if res.Manifest.Layout() != 2 {
		t.Fatalf("the archive records layout %d", res.Manifest.Layout())
	}

	from, to, err := db.UpgradeLayout(ctx, pool)
	if err != nil || from != 2 || to != db.LayoutVersion {
		t.Fatalf("upgrade layout: %d -> %d, %v", from, to, err)
	}
	wantIDNames(t, pool, schema)
	wantCatalogName(t, pool, schema, managed, tables.UniqueIndexName(status.ID), "touch_updated")
	catalog := catalogNamesOf(t, pool, schema)
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return db.UpgradeBaseLayout(ctx, tx, 2, db.LayoutScope{Base: in.base.ID, Schema: schema})
	}); err != nil {
		t.Fatalf("step 3 again: %v", err)
	}
	if got := catalogNamesOf(t, pool, schema); !reflect.DeepEqual(got, catalog) {
		t.Fatalf("a second run changed names:\n got %v\nwant %v", got, catalog)
	}
	// The renamed objects still work: the sequence numbers, the rules hold.
	more := addRecordsWith(admin, layoffs.ID, []api.RecordInput{{Values: map[string]any{status.ID.String(): "b"}}})
	if v := fmt.Sprint(more[0].Values[caseNo.ID.String()]); v != "2" {
		t.Fatalf("the next case number is %s", v)
	}
	admin.send(http.MethodPost, apiPrefix+"/tables/"+layoffs.ID.String()+"/records",
		map[string]any{"records": []api.RecordInput{{Values: map[string]any{status.ID.String(): "a"}}}}).wantStatus(http.StatusConflict)

	// The base archive written at layout 2 comes back neutral as well.
	if _, err := pool.Exec(ctx, `DROP SCHEMA "`+schema+`" CASCADE`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM deskdb.bases WHERE id = $1`, in.base.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{Metadata: true}); err != nil {
		t.Fatalf("restore of a layout 2 archive: %v", err)
	}
	wantIDNames(t, pool, schema)
	wantCatalogName(t, pool, schema, managed)
	if _, err := eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{
		Fork: &backup.ForkOptions{Workspace: in.ws.ID}, TargetSchema: "b_layout2fork"}); err != nil {
		t.Fatalf("fork of a layout 2 archive: %v", err)
	}
	wantIDNames(t, pool, "b_layout2fork")
}

func slices_contains(list []string, s string) bool { return hasSuffixIn(list, "."+s) }

func hasSuffixIn(list []string, suffix string) bool {
	for _, x := range list {
		if strings.HasSuffix(x, suffix) {
			return true
		}
	}
	return false
}

// metadataNames lists every storage name deskdb.* records.
func metadataNames(t testing.TB, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `
		SELECT 'table ' || id || ' ' || physical_name FROM deskdb.tables
		UNION ALL SELECT 'field ' || id || ' ' || physical_name FROM deskdb.fields
		UNION ALL SELECT 'conversion ' || id || ' ' || new_column FROM deskdb.field_conversions ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestLayoutStepConvertsARunningConversionColumn(t *testing.T) {
	in := buildSnapInstance(t)
	ctx := context.Background()
	// A conversion in flight: its new column is named in field_conversions.
	sch, tb := in.s.physical(in.tasks.ID)
	if _, err := in.s.pool.Exec(ctx, `ALTER TABLE `+pgx.Identifier{sch, tb}.Sanitize()+` ADD COLUMN half_built text`); err != nil {
		t.Fatal(err)
	}
	var ws uuid.UUID
	if err := in.s.pool.QueryRow(ctx, `SELECT workspace_id FROM deskdb.bases WHERE id = $1`, in.base.ID).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	if _, err := in.s.pool.Exec(ctx, `
		INSERT INTO deskdb.field_conversions (id, field_id, table_id, workspace_id, target_type, new_column)
		VALUES ($1, $2, $3, $4, 'text', 'half_built')`, uuid.New(), in.code.ID, in.tasks.ID, ws); err != nil {
		t.Fatalf("insert conversion: %v", err)
	}
	makeReadable(t, in.s.pool)
	if _, _, err := db.UpgradeLayout(ctx, in.s.pool); err != nil {
		t.Fatal(err)
	}
	var newColumn string
	if err := in.s.pool.QueryRow(ctx, `SELECT new_column FROM deskdb.field_conversions WHERE table_id = $1`, in.tasks.ID).Scan(&newColumn); err != nil {
		t.Fatal(err)
	}
	if !columnIDName.MatchString(newColumn) {
		t.Fatalf("the column of the running conversion is %q", newColumn)
	}
	_, tbNow := in.s.physical(in.tasks.ID)
	if n := in.s.count(`SELECT count(*) FROM pg_attribute WHERE attrelid = $1::regclass AND attname = $2 AND NOT attisdropped`,
		pgx.Identifier{sch, tbNow}.Sanitize(), newColumn); n != 1 {
		t.Fatalf("the half-built column was not renamed to %s", newColumn)
	}
}

func TestOldBaseArchivesRestoreAndConvert(t *testing.T) {
	in, _, _, _, _ := oldLayoutInstance(t)
	ctx := context.Background()
	pool := in.s.pool
	schema := in.s.schemaOf(in.base.ID)
	want := fingerprintOf(t, in, in.tasks.ID, in.people.ID)

	// An archive written by layout 1: readable names, layout 1 in the manifest.
	makeReadable(t, pool)
	eng := in.s.engine(in.dataDir)
	path, res := writeArchive(t, eng, backup.OneBase(in.base.ID))
	if res.Manifest.Layout() != 1 {
		t.Fatalf("the archive records layout %d", res.Manifest.Layout())
	}
	wantCatalogName(t, pool, schema, "layoffs_2027_col_case_no_seq", "tasks_col_ticket_no_key")
	if _, _, err := db.UpgradeLayout(ctx, pool); err != nil {
		t.Fatal(err)
	}
	wantIDNames(t, pool, schema)

	// A fork of the old archive is a new base whose names are id names.
	fres, err := eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{
		Fork: &backup.ForkOptions{Workspace: in.ws.ID}, TargetSchema: "b_oldfork"})
	if err != nil {
		t.Fatalf("fork of an old archive: %v", err)
	}
	wantIDNames(t, pool, "b_oldfork")
	forkNames := map[string]bool{}
	for _, n := range metadataNames(t, pool) {
		forkNames[n] = true
	}
	var forkTasks uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM deskdb.tables WHERE base_id = $1 AND name = 'Tasks'`, fres.BaseID).Scan(&forkTasks); err != nil {
		t.Fatal(err)
	}
	if got := recordsOf(in.admin, forkTasks); len(got) != len(recordsOf(in.admin, in.tasks.ID)) {
		t.Fatalf("the fork has %d tasks", len(got))
	}
	if n := in.s.count(`SELECT count(*) FROM deskdb.links l JOIN deskdb.fields f ON f.id = l.field_id JOIN deskdb.tables t ON t.id = f.table_id WHERE t.base_id = $1`, fres.BaseID); n == 0 {
		t.Fatal("the fork lost its links")
	}
	// The fork and the source share no storage name beyond chance: both are random.
	_, srcTable := in.s.physical(in.tasks.ID)
	_, forkTable := in.s.physical(forkTasks)
	if srcTable == forkTable {
		t.Fatal("the fork reused the source's storage name")
	}

	// The base is destroyed and restored in place from the old archive.
	if _, err := pool.Exec(ctx, `DROP SCHEMA "`+schema+`" CASCADE`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM deskdb.bases WHERE id = $1`, in.base.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{Metadata: true}); err != nil {
		t.Fatalf("restore of an old archive: %v", err)
	}
	wantIDNames(t, pool, schema)
	s2 := startOn(t, pool, in.dataDir)
	c := s2.signIn(adminEmail)
	in2 := *in
	in2.admin = c
	in2.s = s2
	got := fingerprintOf(t, &in2, in.tasks.ID, in.people.ID)
	if !reflect.DeepEqual(got.Records, want.Records) || got.Uniques < want.Uniques {
		t.Fatalf("the restored base differs:\n got %+v\nwant %+v", got, want)
	}
	addRecords(c, in.tasks, "After the old restore")
}

// columnOf is the PostgreSQL column that holds a field's values.
func (s *server) columnOf(field api.Field) string {
	s.t.Helper()
	var name string
	if err := s.pool.QueryRow(context.Background(), `SELECT physical_name FROM deskdb.fields WHERE id = $1`, field.ID).Scan(&name); err != nil {
		s.t.Fatalf("find the column of %s: %v", field.Name, err)
	}
	return name
}

// colOf is the quoted PostgreSQL column of the live field a table has under a
// name, for raw SQL in tests.
func (s *server) colOf(tableID uuid.UUID, fieldName string) string {
	s.t.Helper()
	var name string
	if err := s.pool.QueryRow(context.Background(),
		`SELECT physical_name FROM deskdb.fields WHERE table_id = $1 AND name = $2 AND deleted_at IS NULL`, tableID, fieldName).Scan(&name); err != nil {
		s.t.Fatalf("find the column of %q: %v", fieldName, err)
	}
	return pgx.Identifier{name}.Sanitize()
}
