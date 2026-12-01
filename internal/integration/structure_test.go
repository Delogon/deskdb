package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"datenbank/internal/api"
)

// sameJSON reports whether two decoded values are the same JSON. A number is
// a number, however Go happened to decode it.
func sameJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func updateRecords(c *client, tableID uuid.UUID, patches ...api.RecordPatch) []api.Record {
	c.t.Helper()
	var stored []api.Record
	c.ok(http.MethodPatch, apiPrefix+"/tables/"+tableID.String()+"/records",
		api.RecordsUpdate{Records: patches}, &stored)
	return stored
}

// optionIDs maps the names of a select field's options to their ids.
func optionIDs(field api.Field) map[string]string {
	out := map[string]string{}
	for _, o := range field.Options.(map[string]any)["options"].([]any) {
		option := o.(map[string]any)
		out[option["name"].(string)] = option["id"].(string)
	}
	return out
}

func TestABaseIsARealSchemaWithReadableTables(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")

	// The base owns a schema with a short random name. The data lives outside
	// the server's own metadata and stays reachable with any PostgreSQL tool.
	schema := s.schemaOf(base.ID)
	if !strings.HasPrefix(schema, "b_") || len(schema) != len("b_")+10 {
		t.Fatalf("the schema of the base is %q", schema)
	}
	if !s.schemaExists(schema) {
		t.Fatalf("schema %s does not exist in PostgreSQL", schema)
	}

	// A new base starts with a real table: the system columns, and one
	// readable column for each field that stores something of its own.
	table := firstTable(admin, base.ID)
	full := getTable(admin, table.ID)
	if _, physical := s.physical(table.ID); physical != "table_1" {
		t.Fatalf("the first table is stored as %q", physical)
	}
	want := map[string]string{
		"id": "uuid", "created_at": "timestamp with time zone", "created_by": "uuid",
		"updated_at": "timestamp with time zone", "updated_by": "uuid",
		"name": "text", "notes": "text", "status": "text",
	}
	if got := sortedTypes(s.columns(table.ID)); !reflect.DeepEqual(got, sortedTypes(wantTypes(want))) {
		t.Fatalf("the table's columns are %v, want %v", got, sortedTypes(wantTypes(want)))
	}
	// The id is a UUIDv7 made by PostgreSQL itself.
	if got := s.columns(table.ID)["id"].Default; got != "uuidv7()" {
		t.Fatalf("ids default to %q, want uuidv7()", got)
	}

	// A write made straight in PostgreSQL is a record of the API's.
	_, physical := s.physical(table.ID)
	quoted := pgx.Identifier{schema, physical}.Sanitize()
	if _, err := s.pool.Exec(context.Background(),
		`INSERT INTO `+quoted+` (name, notes) VALUES ($1, $2)`, "Written in psql", "By hand"); err != nil {
		t.Fatalf("write with plain SQL: %v", err)
	}
	main := full.Fields[0].ID.String()
	page := query(admin, table.ID, api.RecordsQuery{})
	if len(page.Records) != 1 || page.Records[0].Values[main] != "Written in psql" {
		t.Fatalf("plain SQL left the records at %+v", page.Records)
	}

	// And a record changed through the API is changed in PostgreSQL.
	updateRecords(admin, table.ID, api.RecordPatch{
		ID: page.Records[0].ID, Values: map[string]any{main: "Edited in the grid"},
	})
	var name string
	if err := s.pool.QueryRow(context.Background(), `SELECT name FROM `+quoted+` WHERE id = $1`, page.Records[0].ID).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "Edited in the grid" {
		t.Fatalf("PostgreSQL holds %q", name)
	}
}

// wantTypes turns a column-to-type map into what columns returns.
func wantTypes(m map[string]string) map[string]column {
	out := make(map[string]column, len(m))
	for name, typ := range m {
		out[name] = column{Type: typ}
	}
	return out
}

// sortedTypes lists columns and their types in a fixed order, for comparing.
func sortedTypes(cols map[string]column) [][2]string {
	out := make([][2]string, 0, len(cols))
	for name, c := range cols {
		out = append(out, [2]string{name, c.Type})
	}
	slices.SortFunc(out, func(a, b [2]string) int { return strings.Compare(a[0], b[0]) })
	return out
}

func TestFieldNamesBecomeReadableColumns(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Contacts")

	for _, tc := range []struct {
		name, typ string
		options   any
		column    string
		dataType  string
	}{
		{name: "First name", typ: "text", column: "first_name", dataType: "text"},
		{name: "Größe", typ: "text", column: "groesse", dataType: "text"},
		{name: "École", typ: "text", column: "ecole", dataType: "text"},
		{name: "Priority", typ: "number", column: "priority", dataType: "bigint"},
		{name: "Amount", typ: "number", options: map[string]any{"format": "decimal"}, column: "amount", dataType: "numeric"},
		{name: "Done", typ: "checkbox", column: "done", dataType: "boolean"},
		{name: "Due", typ: "date", column: "due", dataType: "date"},
		{name: "At", typ: "dateTime", column: "at", dataType: "timestamp with time zone"},
		{name: "Tags", typ: "multiSelect", options: map[string]any{"options": []map[string]string{{"name": "Urgent"}}}, column: "tags", dataType: "ARRAY"},
		{name: "Row", typ: "autoNumber", column: "row", dataType: "bigint"},
		// Names that would clash with a system column get out of its way.
		{name: "id", typ: "text", column: "id_2", dataType: "text"},
		{name: "Created at", typ: "text", column: "created_at_2", dataType: "text"},
		// A name that starts with a digit gets a letter in front.
		{name: "2nd contact", typ: "text", column: "f_2nd_contact", dataType: "text"},
	} {
		field := addField(admin, table.ID, tc.name, tc.typ, tc.options)
		cols := s.columns(table.ID)
		col, has := cols[tc.column]
		switch {
		case !has:
			t.Errorf("the field %q has no column %q; the columns are %v", tc.name, tc.column, sortedTypes(cols))
		case col.Type != tc.dataType:
			t.Errorf("the column of %q is a %s, want a %s", tc.name, col.Type, tc.dataType)
		case field.Name != tc.name:
			t.Errorf("the field is called %q, want %q", field.Name, tc.name)
		}
	}
	// An auto-number is filled in by PostgreSQL, one per row, and never twice.
	if col := s.columns(table.ID)["row"]; !col.IsIdentity {
		t.Errorf("an auto-number column is not an identity column: %+v", col)
	}
	// A system field shows a column every table has and owns none. A table
	// has one of each kind, and no second one fits.
	if _, has := s.columns(table.ID)["created"]; has {
		t.Error("the created-time field owns a column")
	}
	admin.send(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/fields",
		map[string]string{"name": "Started", "type": "createdTime"}).
		refused(http.StatusConflict, "already has a createdTime field")

	// A field's column follows when the field is renamed. Its id stays.
	first := fieldNamed(admin, getTable(admin, table.ID), "First name")
	updateField(admin, first.ID, map[string]any{"name": "Given name"}).wantStatus(http.StatusOK)
	renamed := getTable(admin, table.ID)
	if got := fieldNamed(admin, renamed, "Given name"); got.ID != first.ID {
		t.Fatalf("renaming gave the field a new id: %s became %s", first.ID, got.ID)
	}
	cols := s.columns(table.ID)
	if _, old := cols["first_name"]; old {
		t.Error("the old column is still there after a rename")
	}
	if col, ok := cols["given_name"]; !ok || col.Type != "text" {
		t.Errorf("the renamed field is stored in %+v", col)
	}

	// Two fields cannot share a name, whatever their case.
	admin.send(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/fields",
		map[string]string{"name": "given NAME", "type": "text"}).refused(http.StatusConflict, "already exists")
}

func TestAFieldChangesTypeOnlyWhenNoValueIsLost(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Things")
	main := primary(admin, table).ID.String()
	decimal := map[string]any{"format": "decimal", "precision": 2}

	email := addField(admin, table.ID, "Email", "text", nil)
	amount := addField(admin, table.ID, "Amount", "number", decimal)
	whole := addField(admin, table.ID, "Count", "number", decimal)
	tooBig := addField(admin, table.ID, "Too big", "number", map[string]any{"format": "decimal", "precision": 0})
	done := addField(admin, table.ID, "Done", "checkbox", nil)
	records := addRecordsWith(admin, table.ID, []api.RecordInput{{
		Values: map[string]any{
			main:               "one",
			email.ID.String():  "not an address",
			amount.ID.String(): 1.5,
			whole.ID.String():  7,
			// Sent as it is written, not through a float.
			tooBig.ID.String(): json.RawMessage(`123456789012345678901`),
		},
	}})

	// A change that would lose a value is refused, and says how many.
	updateField(admin, email.ID, map[string]any{"type": "email"}).
		refused(http.StatusUnprocessableEntity, "1 values are not email addresses")
	updateField(admin, amount.ID, map[string]any{"options": map[string]any{"format": "integer"}}).
		refused(http.StatusUnprocessableEntity, "1 values are not whole numbers")
	updateField(admin, tooBig.ID, map[string]any{"options": map[string]any{"format": "integer"}}).
		refused(http.StatusUnprocessableEntity, "too large for one")
	// So is one from a type nothing else can hold.
	updateField(admin, done.ID, map[string]any{"type": "text"}).
		refused(http.StatusUnprocessableEntity, "would lose values")
	updateField(admin, email.ID, map[string]any{"type": "mood"}).
		refused(http.StatusUnprocessableEntity, "Unknown field type")
	// Nothing above changed anything.
	if got := fieldNamed(admin, getTable(admin, table.ID), "Email").Type; got != "text" {
		t.Fatalf("the Email field is now a %s", got)
	}
	for name, want := range map[string]string{"amount": "numeric", "count": "numeric", "too_big": "numeric", "done": "boolean"} {
		if got := s.columns(table.ID)[name].Type; got != want {
			t.Fatalf("the %s column is now a %s, want a %s", name, got, want)
		}
	}

	// The same change goes through once every value fits.
	updateRecords(admin, table.ID, api.RecordPatch{
		ID: records[0].ID, Values: map[string]any{email.ID.String(): "ada@example.org"},
	})
	updateField(admin, email.ID, map[string]any{"type": "email"}).wantStatus(http.StatusOK)
	if got := fieldNamed(admin, getTable(admin, table.ID), "Email").Type; got != "email" {
		t.Fatalf("the Email field is a %s", got)
	}
	// Text moves freely between the text types.
	updateField(admin, email.ID, map[string]any{"type": "longText"}).wantStatus(http.StatusOK)

	// A decimal column whose values are all whole becomes a whole-number column.
	updateField(admin, whole.ID, map[string]any{"options": map[string]any{"format": "integer"}}).wantStatus(http.StatusOK)
	if got := s.columns(table.ID)["count"].Type; got != "bigint" {
		t.Fatalf("the count column is a %s, want bigint", got)
	}
	// The other way round is always safe.
	updateField(admin, whole.ID, map[string]any{"options": decimal}).wantStatus(http.StatusOK)
	if got := s.columns(table.ID)["count"].Type; got != "numeric" {
		t.Fatalf("the count column is a %s, want numeric", got)
	}
}

func TestRemovingASelectOptionClearsItsValues(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tasks")
	main := primary(admin, table).ID.String()

	// A new table's Status field offers To do, In progress and Done.
	status := fieldNamed(admin, table, "Status")
	tags := addField(admin, table.ID, "Tags", "multiSelect", status.Options)
	ids := optionIDs(status)
	if len(ids) != 3 {
		t.Fatalf("the Status field offers %v", ids)
	}
	statusID, tagsID := status.ID.String(), tags.ID.String()
	addRecordsWith(admin, table.ID, []api.RecordInput{
		{Values: map[string]any{main: "one", statusID: ids["To do"], tagsID: []string{ids["To do"], ids["In progress"]}}},
		{Values: map[string]any{main: "two", statusID: ids["In progress"], tagsID: []string{ids["In progress"]}}},
		{Values: map[string]any{main: "three", statusID: ids["Done"]}},
	})

	// Taking "In progress" away empties it where it was the only value and
	// drops it where it was one of several.
	kept := []map[string]string{}
	for _, name := range []string{"To do", "Done"} {
		kept = append(kept, map[string]string{"id": ids[name], "name": name})
	}
	for _, field := range []api.Field{status, tags} {
		updateField(admin, field.ID, map[string]any{"options": map[string]any{"options": kept}}).wantStatus(http.StatusOK)
	}

	byName := map[string]api.Record{}
	for _, r := range query(admin, table.ID, api.RecordsQuery{}).Records {
		byName[r.Values[main].(string)] = r
	}
	if got := byName["one"].Values[statusID]; got != ids["To do"] {
		t.Errorf(`"one" has the status %v, want To do`, got)
	}
	if got := byName["three"].Values[statusID]; got != ids["Done"] {
		t.Errorf(`"three" has the status %v, want Done`, got)
	}
	if got, present := byName["two"].Values[statusID]; present {
		t.Errorf(`"two" has the status %v, want none`, got)
	}
	if got := stringList(byName["one"].Values[tagsID]); !reflect.DeepEqual(got, []string{ids["To do"]}) {
		t.Errorf(`"one" has the tags %v, want only To do`, got)
	}
	if got := stringList(byName["two"].Values[tagsID]); len(got) != 0 {
		t.Errorf(`"two" has the tags %v, want none`, got)
	}

	// That is what PostgreSQL holds as well.
	schema, physical := s.physical(table.ID)
	var statusValue *string
	var tagsValue []string
	if err := s.pool.QueryRow(context.Background(),
		`SELECT status, tags FROM `+pgx.Identifier{schema, physical}.Sanitize()+` WHERE id = $1`, byName["two"].ID).
		Scan(&statusValue, &tagsValue); err != nil {
		t.Fatal(err)
	}
	if statusValue != nil || len(tagsValue) != 0 {
		t.Fatalf(`PostgreSQL holds %v and %v for "two"`, statusValue, tagsValue)
	}
}

// stringList turns a decoded JSON array into a slice. Anything else is an
// empty list.
func stringList(v any) []string {
	items, _ := v.([]any)
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.(string))
	}
	return out
}

func TestViewsAreCheckedAgainstTheTable(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tasks")
	grid := table.Views[0]
	main := primary(admin, table)
	notes := fieldNamed(admin, table, "Notes")
	priority := addField(admin, table.ID, "Priority", "number", nil)
	byPriority := createView(admin, table.ID, "By priority")

	if views := getTable(admin, table.ID).Views; len(views) != 2 || views[0].ID != grid.ID || views[1].ID != byPriority.ID {
		t.Fatalf("the table's views are %+v", views)
	}

	// A configuration that names fields of the table is saved as sent.
	config := map[string]any{
		"columns": map[string]any{
			"order":  []any{priority.ID.String(), main.ID.String()},
			"hidden": []any{notes.ID.String()},
			"sizes":  map[string]any{priority.ID.String(): 120},
		},
		"sorts": []any{map[string]any{"fieldId": priority.ID.String(), "direction": "desc"}},
	}
	var saved api.View
	admin.ok(http.MethodPatch, apiPrefix+"/views/"+byPriority.ID.String(),
		map[string]any{"config": config}, &saved)
	if !sameJSON(saved.Config, config) {
		t.Fatalf("the view's configuration came back as %v, want %v", saved.Config, config)
	}
	if again := getTable(admin, table.ID).Views[1]; !sameJSON(again.Config, config) {
		t.Fatalf("the stored configuration is %v", again.Config)
	}

	// What names a field the table does not have is refused, as is a size out
	// of range, a direction that does not exist and a field sorted by twice.
	stranger := uuid.NewString()
	viewURL := apiPrefix + "/views/" + byPriority.ID.String()
	for _, bad := range []map[string]any{
		{"columns": map[string]any{"sizes": map[string]any{stranger: 120}}},
		{"sorts": []any{map[string]any{"fieldId": stranger, "direction": "asc"}}},
		{"columns": map[string]any{"sizes": map[string]any{priority.ID.String(): 10}}},
		{"sorts": []any{map[string]any{"fieldId": priority.ID.String(), "direction": "up"}}},
		{"sorts": []any{
			map[string]any{"fieldId": priority.ID.String()},
			map[string]any{"fieldId": priority.ID.String()},
		}},
	} {
		admin.send(http.MethodPatch, viewURL, map[string]any{"config": bad}).refused(http.StatusUnprocessableEntity, "")
	}

	// A field the table no longer has is dropped from the order rather than
	// held against the view: a deleted field must not make a view unusable.
	var trimmed api.View
	admin.ok(http.MethodPatch, viewURL, map[string]any{
		"config": map[string]any{"columns": map[string]any{"order": []any{stranger, main.ID.String()}}},
	}, &trimmed)
	columns := trimmed.Config.(map[string]any)["columns"].(map[string]any)
	if !sameJSON(columns["order"], []string{main.ID.String()}) {
		t.Fatalf("the column order is %v, want only the table's own field", columns["order"])
	}

	// A table always keeps at least one view.
	admin.send(http.MethodDelete, viewURL, nil).wantStatus(http.StatusNoContent)
	admin.send(http.MethodDelete, apiPrefix+"/views/"+grid.ID.String(), nil).
		refused(http.StatusUnprocessableEntity, "at least one view")
}

func TestTablesAndFieldsHaveAnOrder(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	started := firstTable(admin, base.ID)
	first := createTable(admin, base.ID, "First")
	second := createTable(admin, base.ID, "Second")
	if got := tableNames(listTables(admin, base.ID)); !reflect.DeepEqual(got, []string{"Table 1", "First", "Second"}) {
		t.Fatalf("the tables are %v", got)
	}

	// The order names every table exactly once.
	admin.ok(http.MethodPut, apiPrefix+"/bases/"+base.ID.String()+"/tables/order",
		map[string]any{"ids": []uuid.UUID{second.ID, first.ID, started.ID}}, nil)
	if got := tableNames(listTables(admin, base.ID)); !reflect.DeepEqual(got, []string{"Second", "First", "Table 1"}) {
		t.Fatalf("the tables are now %v", got)
	}
	admin.send(http.MethodPut, apiPrefix+"/bases/"+base.ID.String()+"/tables/order",
		map[string]any{"ids": []uuid.UUID{second.ID}}).refused(http.StatusUnprocessableEntity, "exactly once")

	// And the same for fields.
	table := getTable(admin, first.ID)
	priority := addField(admin, table.ID, "Priority", "number", nil)
	order := []uuid.UUID{priority.ID}
	for _, field := range table.Fields {
		order = append(order, field.ID)
	}
	var fields []api.Field
	admin.ok(http.MethodPut, apiPrefix+"/tables/"+table.ID.String()+"/fields/order",
		map[string]any{"ids": order}, &fields)
	if fields[0].ID != priority.ID || fields[0].Ordinal != 0 {
		t.Fatalf("the fields are now %+v", fields)
	}
	if got := getTable(admin, table.ID).Fields[0].ID; got != priority.ID {
		t.Fatal("the field order was not kept")
	}
}

func tableNames(tables []api.TableSummary) []string {
	out := make([]string, 0, len(tables))
	for _, t := range tables {
		out = append(out, t.Name)
	}
	return out
}

func TestCreateTableReturnsItsFieldsAndViews(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")

	var created api.Table
	admin.ok(http.MethodPost, apiPrefix+"/bases/"+base.ID.String()+"/tables",
		map[string]string{"name": "Items"}, &created)
	if len(created.Fields) == 0 {
		t.Fatalf("POST /tables returned no default fields: %+v", created)
	}
	if len(created.Views) == 0 {
		t.Fatalf("POST /tables returned no default view: %+v", created)
	}
	if created.CreatedAt.IsZero() {
		t.Fatalf("POST /tables returned a zero createdAt: %+v", created)
	}
}

func TestFieldConstraintsDuplicateAndTrash(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Inventory")
	table := createTable(admin, base.ID, "Items")

	// Add a required + unique SKU field and a field with a default value.
	var sku api.Field
	admin.ok(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/fields", map[string]any{
		"name": "SKU", "type": "text", "required": true, "unique": true,
	}, &sku)
	if !sku.Required || !sku.Unique {
		t.Fatalf("SKU constraints not persisted: %+v", sku)
	}

	var qty api.Field
	admin.ok(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/fields", map[string]any{
		"name": "Qty", "type": "number", "required": true, "defaultValue": 1,
	}, &qty)
	if !qty.Required || qty.DefaultValue == nil {
		t.Fatalf("Qty default/required not persisted: %+v", qty)
	}

	// Missing required SKU without default is refused.
	admin.send(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/records", api.RecordsCreate{
		Records: []api.RecordInput{{Values: map[string]any{}}},
	}).refused(http.StatusUnprocessableEntity, "SKU")

	// Creating with SKU succeeds and automatically populates Qty default = 1.
	recs := addRecordsWith(admin, table.ID, []api.RecordInput{
		{Values: map[string]any{sku.ID.String(): "ITEM-1"}},
	})
	if got := recs[0].Values[qty.ID.String()]; got != float64(1) {
		t.Fatalf("default Qty = %#v, want 1", got)
	}

	// Duplicate SKU on create returns 409 naming the field.
	admin.send(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/records", api.RecordsCreate{
		Records: []api.RecordInput{{Values: map[string]any{sku.ID.String(): "ITEM-1"}}},
	}).refused(http.StatusConflict, "SKU")

	// Clearing a required field on update is refused.
	admin.send(http.MethodPatch, apiPrefix+"/tables/"+table.ID.String()+"/records", api.RecordsUpdate{
		Records: []api.RecordPatch{{ID: recs[0].ID, Values: map[string]any{sku.ID.String(): nil}}},
	}).refused(http.StatusUnprocessableEntity, "SKU")

	// Updating a second record to collide on unique SKU returns 409.
	rec2 := addRecordsWith(admin, table.ID, []api.RecordInput{
		{Values: map[string]any{sku.ID.String(): "ITEM-2"}},
	})[0]
	admin.send(http.MethodPatch, apiPrefix+"/tables/"+table.ID.String()+"/records", api.RecordsUpdate{
		Records: []api.RecordPatch{{ID: rec2.ID, Values: map[string]any{sku.ID.String(): "ITEM-1"}}},
	}).refused(http.StatusConflict, "SKU")

	// Duplicate field with values copies values and unique constraint.
	var skuCopy api.Field
	admin.ok(http.MethodPost, apiPrefix+"/fields/"+sku.ID.String()+"/duplicate", map[string]any{
		"name": "SKU Copy", "copyValues": true,
	}, &skuCopy)
	if !skuCopy.Required || !skuCopy.Unique {
		t.Fatalf("duplicated field constraints = %+v", skuCopy)
	}
	page := query(admin, table.ID, api.RecordsQuery{})
	if len(page.Records) != 2 || page.Records[0].Values[skuCopy.ID.String()] != "ITEM-1" {
		t.Fatalf("duplicated values not copied: %+v", page.Records)
	}

	// Clear default value on Qty via PATCH.
	var updatedQty api.Field
	admin.ok(http.MethodPatch, apiPrefix+"/fields/"+qty.ID.String(), map[string]any{
		"clearDefault": true, "required": false,
	}, &updatedQty)
	if updatedQty.Required || updatedQty.DefaultValue != nil {
		t.Fatalf("clearDefault/required update failed: %+v", updatedQty)
	}

	// Trashing a unique field drops its unique index so inserts succeed, and restore recreates it.
	admin.ok(http.MethodDelete, apiPrefix+"/fields/"+skuCopy.ID.String(), nil, nil)
	addRecordsWith(admin, table.ID, []api.RecordInput{
		{Values: map[string]any{sku.ID.String(): "ITEM-3"}},
	})
	item := trashItem(admin, ws.ID, "field", skuCopy.ID)
	if r := restore(admin, item); r.status != http.StatusOK {
		t.Fatalf("restore unique field failed: %d %s", r.status, r.body)
	}
}
