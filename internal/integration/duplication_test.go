package integration

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/kernel"
)

// duplicateTable asks the server to copy a table. name may be empty.
func duplicateTable(c *client, tableID uuid.UUID, name string, includeRecords bool) api.Table {
	c.t.Helper()
	var created api.Table
	body := map[string]any{"includeRecords": includeRecords}
	if name != "" {
		body["name"] = name
	}
	c.ok(http.MethodPost, url("tables", tableID.String(), "duplicate"), body, &created)
	return getTable(c, created.ID)
}

// fieldByName finds a field of a table by name, and fails when there is none.
func fieldByName(t *testing.T, table api.Table, name string) api.Field {
	t.Helper()
	for _, f := range table.Fields {
		if f.Name == name {
			return f
		}
	}
	t.Fatalf("the table has no field %q", name)
	return api.Field{}
}

// viewByName finds a view of a table by name.
func viewByName(t *testing.T, views []api.View, name string) api.View {
	t.Helper()
	for _, v := range views {
		if v.Name == name {
			return v
		}
	}
	t.Fatalf("the table has no view %q", name)
	return api.View{}
}

// recordValues reads the values a user set on a record, by field name, so two
// tables with the same fields can be compared whatever their field ids are.
// Attachments are left out because a copy holds files of its own, and so are
// the read-only fields a copy fills in for itself.
func recordValues(c *client, table api.Table, record api.Record) map[string]any {
	c.t.Helper()
	out := make(map[string]any, len(table.Fields))
	for _, f := range table.Fields {
		if f.Type == "attachment" || f.ReadOnly {
			continue
		}
		if value, ok := record.Values[f.ID.String()]; ok {
			out[f.Name] = value
		}
	}
	return out
}

func TestDuplicatingATableCopiesItsStructureAndViews(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	source := createTable(admin, base.ID, "Tasks")
	state := addField(admin, source.ID, "State", "singleSelect", map[string]any{
		"options": []map[string]any{{"name": "To do", "color": "#a3a3a3"}},
	})
	priority := addField(admin, source.ID, "Priority", "number", map[string]any{"format": "integer"})
	email := addField(admin, source.ID, "Owner email", "email", nil)
	if r := updateField(admin, email.ID, map[string]any{"description": "Who asks", "required": true}); r.status != http.StatusOK {
		t.Fatalf("marking the field required failed: %s", r.body)
	}
	source = getTable(admin, source.ID)

	// A shared view that refers to fields, and a personal view of the admin.
	grid := source.Views[0]
	config := map[string]any{
		"columns": map[string]any{
			"order":  []string{state.ID.String(), priority.ID.String()},
			"hidden": []string{email.ID.String()},
			"sizes":  map[string]int{priority.ID.String(): 120},
		},
		"sorts": []map[string]any{{"fieldId": priority.ID.String(), "direction": "desc"}},
		"groups": []map[string]any{
			{"fieldId": state.ID.String(), "direction": "asc"},
		},
		"filter": map[string]any{
			"operator": "and",
			"args":     []map[string]any{{"fieldId": priority.ID.String(), "operator": "gte", "value": 1}},
		},
	}
	if r := admin.send(http.MethodPatch, url("views", grid.ID.String()), map[string]any{"config": config, "locked": true}); r.status != http.StatusOK {
		t.Fatalf("configuring the view failed: %s", r.body)
	}
	var personal api.View
	admin.ok(http.MethodPost, url("tables", source.ID.String(), "views"),
		map[string]any{"name": "Mine", "kind": "list", "personal": true}, &personal)

	duplicate := duplicateTable(admin, source.ID, "", false)
	if duplicate.Name != "Tasks copy" {
		t.Fatalf("the copy is called %q, want the source name plus copy", duplicate.Name)
	}
	if duplicate.ID == source.ID || duplicate.BaseID != source.BaseID {
		t.Fatalf("the copy is %+v", duplicate)
	}
	if len(duplicate.Fields) != len(source.Fields) {
		t.Fatalf("the copy has %d fields, the source %d", len(duplicate.Fields), len(source.Fields))
	}
	// Every field is a new one with the same name, type, options and rules.
	for _, want := range source.Fields {
		got := fieldByName(t, duplicate, want.Name)
		if got.ID == want.ID {
			t.Fatalf("the copy reuses the field id of %q", want.Name)
		}
		if got.Type != want.Type || got.IsPrimary != want.IsPrimary ||
			got.Required != want.Required || got.Unique != want.Unique ||
			got.Description != want.Description || !sameJSON(got.Options, want.Options) ||
			!sameJSON(got.DefaultValue, want.DefaultValue) {
			t.Fatalf("the copy of %q is %+v, the source %+v", want.Name, got, want)
		}
	}
	// The copy is a real table with the same columns, and it holds no records.
	schema, physical := s.physical(duplicate.ID)
	if physical == source.Name || !s.schemaExists(schema) {
		t.Fatalf("the copy is stored as %s.%s", schema, physical)
	}
	if got, want := s.columns(duplicate.ID), s.columns(source.ID); !sameColumns(got, want) {
		t.Fatalf("the columns of the copy are %v, the source %v", sortedTypes(got), sortedTypes(want))
	}
	if n := s.count(`SELECT count(*) FROM "` + schema + `"."` + physical + `"`); n != 0 {
		t.Fatalf("a structure-only copy holds %d records", n)
	}

	// The views are copied, and their configuration points at the copy's own
	// fields rather than at the source's.
	copiedGrid := viewByName(t, duplicate.Views, grid.Name)
	if copiedGrid.ID == grid.ID || copiedGrid.Kind != grid.Kind || !copiedGrid.Locked {
		t.Fatalf("the copied view is %+v", copiedGrid)
	}
	newPriority := fieldByName(t, duplicate, "Priority")
	newStatus := fieldByName(t, duplicate, "State")
	newEmail := fieldByName(t, duplicate, "Owner email")
	wantConfig := map[string]any{
		"columns": map[string]any{
			"order":  []string{newStatus.ID.String(), newPriority.ID.String()},
			"hidden": []string{newEmail.ID.String()},
			"sizes":  map[string]int{newPriority.ID.String(): 120},
		},
		"sorts": []map[string]any{{"fieldId": newPriority.ID.String(), "direction": "desc"}},
		"groups": []map[string]any{
			{"fieldId": newStatus.ID.String(), "direction": "asc"},
		},
		"filter": map[string]any{
			"operator": "and",
			"args":     []map[string]any{{"fieldId": newPriority.ID.String(), "operator": "gte", "value": 1}},
		},
	}
	if !sameJSON(copiedGrid.Config, wantConfig) {
		t.Fatalf("the copied view is configured %+v, want %+v", copiedGrid.Config, wantConfig)
	}
	copiedPersonal := viewByName(t, duplicate.Views, personal.Name)
	if !copiedPersonal.Personal || copiedPersonal.Kind != personal.Kind {
		t.Fatalf("the copied personal view is %+v", copiedPersonal)
	}

	// A second copy takes a free name, and an explicit name is used as given.
	if again := duplicateTable(admin, source.ID, "", false); again.Name != "Tasks copy 2" {
		t.Fatalf("the second copy is called %q", again.Name)
	}
	if named := duplicateTable(admin, source.ID, "Archive", false); named.Name != "Archive" {
		t.Fatalf("the named copy is called %q", named.Name)
	}

	// The new tables are listed in the base, after the ones that were there.
	tables := listTables(admin, base.ID)
	names := make([]string, 0, len(tables))
	for _, table := range tables {
		names = append(names, table.Name)
	}
	if !slices.Equal(names, []string{"Table 1", "Tasks", "Tasks copy", "Tasks copy 2", "Archive"}) {
		t.Fatalf("the base holds %v", names)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'table.duplicate'`); n != 3 {
		t.Fatalf("the audit log holds %d duplications, want 3", n)
	}
}

// sameColumns compares the description of two tables' columns.
func sameColumns(a, b map[string]column) bool {
	if len(a) != len(b) {
		return false
	}
	for name, want := range b {
		got, ok := a[name]
		if !ok {
			return false
		}
		// An auto-number starts its own sequence, so only the type is compared.
		if got.Type != want.Type || got.IsIdentity != want.IsIdentity {
			return false
		}
		if !want.IsIdentity && got.Default != want.Default {
			return false
		}
	}
	return true
}

func TestDuplicatingATableWithRecordsKeepsTheirValues(t *testing.T) {
	dir := t.TempDir()
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.DataDir = dir
		cfg.Attachments.MaxBytes = 8192
	})
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tasks")
	estimate := addField(admin, table.ID, "Estimate", "number", map[string]any{"format": "decimal"})
	done := addField(admin, table.ID, "Done", "checkbox", nil)
	due := addField(admin, table.ID, "Due", "date", nil)
	addField(admin, table.ID, "Ticket", "autoNumber", nil)
	files := addField(admin, table.ID, "Files", "attachment", nil)
	var key api.Field
	admin.ok(http.MethodPost, url("tables", table.ID.String(), "fields"), map[string]any{
		"name": "Key", "type": "text", "required": true, "unique": true,
	}, &key)
	table = getTable(admin, table.ID)

	main := primary(admin, table)
	first := addRecordsWith(admin, table.ID, []api.RecordInput{
		{Values: map[string]any{
			main.ID.String(): "First", estimate.ID.String(): 2.5, done.ID.String(): true,
			due.ID.String(): "2026-01-02", key.ID.String(): "ONE",
		}},
		{Values: map[string]any{main.ID.String(): "Second", estimate.ID.String(): 3, key.ID.String(): "TWO"}},
	})
	upload := uploadAttachment(admin, url("tables", table.ID.String(), "records", first[0].ID.String(),
		"fields", files.ID.String(), "attachments"), "notes.txt", []byte("hello"))
	upload.wantStatus(http.StatusCreated)
	var stored api.Attachment
	upload.into(&stored)

	// One record is deleted, so the copy cannot simply repeat the numbers its
	// source has left.
	deleteRecords(admin, table.ID, first[1].ID)
	addRecordsWith(admin, table.ID, []api.RecordInput{
		{Values: map[string]any{main.ID.String(): "Third", key.ID.String(): "THREE"}},
	})

	copyOfTable := duplicateTable(admin, table.ID, "Backup", true)
	if got := query(admin, copyOfTable.ID, api.RecordsQuery{}); len(got.Records) != 2 {
		t.Fatalf("the copy holds %d records, want 2", len(got.Records))
	}
	source := query(admin, table.ID, api.RecordsQuery{})
	copied := query(admin, copyOfTable.ID, api.RecordsQuery{})
	ids := map[uuid.UUID]bool{}
	for i, want := range source.Records {
		got := copied.Records[i]
		if got.ID == want.ID || ids[got.ID] {
			t.Fatalf("the copied record reuses the id %s", got.ID)
		}
		ids[got.ID] = true
		if !sameJSON(recordValues(admin, copyOfTable, got), recordValues(admin, table, want)) {
			t.Fatalf("the copy of record %d is %+v, the source %+v", i, got, want)
		}
		// A copied row is not a change: it keeps when it was created and when
		// it was last changed before the copy.
		if !got.CreatedAt.Equal(want.CreatedAt) || !got.UpdatedAt.Equal(want.UpdatedAt) {
			t.Fatalf("the copy of record %d was created %s and changed %s, the source %s and %s",
				i, got.CreatedAt, got.UpdatedAt, want.CreatedAt, want.UpdatedAt)
		}
	}
	// Auto-numbers are handed out afresh, so the copy numbers its records from
	// one while its source, after a deletion, starts at two.
	copiedNumber := fieldByName(t, copyOfTable, "Ticket")
	numbers := make([]string, 0, 2)
	for _, record := range copied.Records {
		numbers = append(numbers, fmt.Sprint(record.Values[copiedNumber.ID.String()]))
	}
	if !slices.Equal(numbers, []string{"1", "2"}) {
		t.Fatalf("the copy numbered its records %v", numbers)
	}

	// The rules of the fields came along: a value the Key already holds is
	// refused as a duplicate, and a record without one as incomplete.
	copiedKey := fieldByName(t, copyOfTable, "Key")
	copiedMain := primary(admin, copyOfTable).ID.String()
	if !copiedKey.Required || !copiedKey.Unique {
		t.Fatalf("the copy of the Key field is %+v", copiedKey)
	}
	admin.send(http.MethodPost, url("tables", copyOfTable.ID.String(), "records"), api.RecordsCreate{
		Records: []api.RecordInput{{Values: map[string]any{
			copiedMain: "Again", copiedKey.ID.String(): "ONE",
		}}},
	}).refused(http.StatusConflict, "Key")
	admin.send(http.MethodPost, url("tables", copyOfTable.ID.String(), "records"), api.RecordsCreate{
		Records: []api.RecordInput{{Values: map[string]any{copiedMain: "Without a key"}}},
	}).refused(http.StatusUnprocessableEntity, "Key")

	// The attachment is a file of its own: the copy references a new id, and
	// removing it from the copy leaves the original record's file in place.
	copiedFiles := fieldByName(t, copyOfTable, "Files")
	copiedList, _ := copied.Records[0].Values[copiedFiles.ID.String()].([]any)
	if len(copiedList) != 1 {
		t.Fatalf("the copy holds %v in its attachment field", copied.Records[0].Values[copiedFiles.ID.String()])
	}
	copiedFile := copiedList[0].(map[string]any)
	if copiedFile["id"] == stored.ID.String() || copiedFile["name"] != stored.Name {
		t.Fatalf("the copied attachment is %+v, the source %+v", copiedFile, stored)
	}
	copiedID := uuid.MustParse(copiedFile["id"].(string))
	blobExists := func(workspaceID, attachmentID uuid.UUID) bool {
		_, err := os.Stat(filepath.Join(dir, "attachments", workspaceID.String(), attachmentID.String()))
		return err == nil
	}
	if !blobExists(ws.ID, copiedID) || copiedID == stored.ID {
		t.Fatalf("the copy did not store its own bytes of the file")
	}
	admin.send(http.MethodDelete, url("tables", copyOfTable.ID.String(), "records",
		copied.Records[0].ID.String(), "fields", copiedFiles.ID.String(), "attachments", copiedID.String()), nil).
		wantStatus(http.StatusNoContent)
	if !blobExists(ws.ID, stored.ID) {
		t.Fatal("removing the file from the copy deleted the source record's file")
	}
	var reread api.Record
	getRecord(admin, table.ID, first[0].ID).into(&reread)
	if values, _ := reread.Values[files.ID.String()].([]any); len(values) != 1 {
		t.Fatalf("the source record lost its file: %+v", reread.Values)
	}
}

func TestDuplicatingATableWithAMissingFileLeavesNothingBehind(t *testing.T) {
	dir := t.TempDir()
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.DataDir = dir
		cfg.Attachments.MaxBytes = 8192
	})
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tasks")
	files := addField(admin, table.ID, "Files", "attachment", nil)
	table = getTable(admin, table.ID)
	created := addRecords(admin, table, "With a file")[0]
	var stored api.Attachment
	uploadAttachment(admin, url("tables", table.ID.String(), "records", created.ID.String(),
		"fields", files.ID.String(), "attachments"), "notes.txt", []byte("hello")).into(&stored)

	// The bytes are gone from storage but the record still names them.
	path := filepath.Join(dir, "attachments", ws.ID.String(), stored.ID.String())
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	before := listTables(admin, base.ID)
	beforeTables := s.count(`
		SELECT count(*) FROM information_schema.tables
		WHERE table_schema = (SELECT schema_name FROM deskdb.bases WHERE id = $1)`, base.ID)
	admin.send(http.MethodPost, url("tables", table.ID.String(), "duplicate"),
		map[string]any{"includeRecords": true}).refused(http.StatusUnprocessableEntity, "attachment")

	// Neither the table nor its rows nor a stored copy of anything is left.
	if after := listTables(admin, base.ID); len(after) != len(before) {
		t.Fatalf("the base holds %d tables after the failed copy, want %d", len(after), len(before))
	}
	if after := s.count(`
		SELECT count(*) FROM information_schema.tables
		WHERE table_schema = (SELECT schema_name FROM deskdb.bases WHERE id = $1)`, base.ID); after != beforeTables {
		t.Fatalf("the base's schema holds %d tables after the failed copy, want %d", after, beforeTables)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "attachments", ws.ID.String()))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("%d files were left behind by the failed copy", len(entries))
	}
}

func TestDuplicatingATableNeedsAccessToItsWorkspace(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tasks")
	stranger := s.stranger("outsider@example.org", "Outsider")

	stranger.send(http.MethodPost, url("tables", table.ID.String(), "duplicate"), map[string]any{}).
		refused(http.StatusNotFound, "workspace")
	admin.send(http.MethodPost, url("tables", uuid.New().String(), "duplicate"), map[string]any{}).
		refused(http.StatusNotFound, "table")
	// A name that is not usable is refused, and changes nothing.
	before := listTables(admin, base.ID)
	admin.send(http.MethodPost, url("tables", table.ID.String(), "duplicate"),
		map[string]any{"name": strings.Repeat("x", 121)}).refused(http.StatusUnprocessableEntity, "120")
	if got := listTables(admin, base.ID); len(got) != len(before) {
		t.Fatalf("the base holds %d tables, want %d", len(got), len(before))
	}
}

func TestTheBaseOverviewListsTablesViewsAndTrash(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	start := firstTable(admin, base.ID)
	tasks := createTable(admin, base.ID, "Tasks")
	notes := createTable(admin, base.ID, "Notes")
	var personal api.View
	admin.ok(http.MethodPost, url("tables", tasks.ID.String(), "views"),
		map[string]any{"name": "Mine", "kind": "list", "personal": true}, &personal)

	// A table in the trash, and a view of a live table in the trash.
	admin.send(http.MethodDelete, url("tables", notes.ID.String()), nil).wantStatus(http.StatusNoContent)
	admin.send(http.MethodDelete, url("views", personal.ID.String()), nil).wantStatus(http.StatusNoContent)

	var overview api.BaseOverview
	admin.ok(http.MethodGet, url("bases", base.ID.String(), "overview"), nil, &overview)
	if overview.Base.ID != base.ID || overview.Base.Name != "Projects" {
		t.Fatalf("the overview describes the base as %+v", overview.Base)
	}
	if len(overview.Tables) != 2 || overview.Tables[0].ID != start.ID || overview.Tables[1].ID != tasks.ID {
		t.Fatalf("the overview lists %+v", overview.Tables)
	}
	if len(overview.Tables[1].Views) != 1 || overview.Tables[1].Views[0].Name != "Grid" {
		t.Fatalf("the overview lists the views %+v", overview.Tables[1].Views)
	}
	kinds := make([]string, 0, len(overview.Trash))
	for _, item := range overview.Trash {
		kinds = append(kinds, item.Kind+":"+item.Label)
	}
	slices.Sort(kinds)
	if !slices.Equal(kinds, []string{"table:Notes", "view:Mine"}) {
		t.Fatalf("the overview's trash holds %v", kinds)
	}

	// Restoring from the overview brings both back.
	for _, item := range overview.Trash {
		restore(admin, item).wantStatus(http.StatusOK)
	}
	admin.ok(http.MethodGet, url("bases", base.ID.String(), "overview"), nil, &overview)
	if len(overview.Tables) != 3 || len(overview.Trash) != 0 {
		t.Fatalf("after restoring, the overview lists %+v with trash %+v", overview.Tables, overview.Trash)
	}

	// Only members of the workspace see it, and only for a base that exists.
	outsider := s.stranger("outsider@example.org", "Outsider")
	outsider.send(http.MethodGet, url("bases", base.ID.String(), "overview"), nil).
		refused(http.StatusNotFound, "workspace")
	admin.send(http.MethodGet, url("bases", uuid.New().String(), "overview"), nil).
		refused(http.StatusNotFound, "base")
}

func TestADuplicatedTableKeepsPersonalViewsPrivate(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	const editorEmail = "editor@example.org"
	editor := s.stranger(editorEmail, "Editor")
	if _, err := s.pool.Exec(t.Context(), `
		INSERT INTO deskdb.memberships (workspace_id, user_id, role)
		SELECT $1, id, 'editor' FROM deskdb.users WHERE email = $2`, ws.ID, editorEmail); err != nil {
		t.Fatal(err)
	}
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tasks")

	// Both users keep a personal view of the table.
	var adminView, editorView api.View
	admin.ok(http.MethodPost, url("tables", table.ID.String(), "views"),
		map[string]any{"name": "Admin notes", "personal": true}, &adminView)
	editor.ok(http.MethodPost, url("tables", table.ID.String(), "views"),
		map[string]any{"name": "Editor notes", "personal": true}, &editorView)

	copied := duplicateTable(admin, table.ID, "", false)
	names := make([]string, 0, len(copied.Views))
	for _, view := range copied.Views {
		names = append(names, view.Name)
	}
	if !slices.Equal(names, []string{"Grid", "Admin notes"}) {
		t.Fatalf("the copy's views are %v, want the shared view and the views of the user who copied", names)
	}
	// The editor sees the copied shared view, and none of the admin's.
	byEditor := getTable(editor, copied.ID)
	if len(byEditor.Views) != 1 || byEditor.Views[0].Name != "Grid" || byEditor.Views[0].Personal {
		t.Fatalf("the editor sees %+v in the copy", byEditor.Views)
	}
	// So does the overview, for each of them.
	viewsOf := func(c *client, tableID uuid.UUID) []string {
		var overview api.BaseOverview
		c.ok(http.MethodGet, url("bases", base.ID.String(), "overview"), nil, &overview)
		for _, table := range overview.Tables {
			if table.ID != tableID {
				continue
			}
			names := make([]string, 0, len(table.Views))
			for _, view := range table.Views {
				names = append(names, view.Name)
			}
			return names
		}
		return nil
	}
	if got := viewsOf(admin, copied.ID); !slices.Equal(got, []string{"Grid", "Admin notes"}) {
		t.Fatalf("the admin's overview lists %v in the copy", got)
	}
	if got := viewsOf(editor, copied.ID); !slices.Equal(got, []string{"Grid"}) {
		t.Fatalf("the editor's overview lists %v in the copy", got)
	}
}
