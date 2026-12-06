package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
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

// sameColumns compares the description of two tables' columns. Storage names
// are random, so the columns of fields are compared as a multiset of shapes
// and the system columns by name.
func sameColumns(a, b map[string]column) bool {
	if len(a) != len(b) {
		return false
	}
	shapes := func(m map[string]column) (map[string]column, []string) {
		system, fields := map[string]column{}, []string{}
		for name, c := range m {
			if systemColumnNames[name] {
				system[name] = c
				continue
			}
			// An auto-number starts its own sequence, so only the type is compared.
			d := c.Default
			if c.IsIdentity {
				d = ""
			}
			fields = append(fields, fmt.Sprintf("%s|%v|%s", c.Type, c.IsIdentity, d))
		}
		slices.Sort(fields)
		return system, fields
	}
	sa, fa := shapes(a)
	sb, fb := shapes(b)
	return reflect.DeepEqual(sa, sb) && slices.Equal(fa, fb)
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

func TestDuplicatingATableWithRecordsCopiesItsLinksAndWhatTheyCompute(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	projects := createTable(admin, base.ID, "Projects")
	tasks := createTable(admin, base.ID, "Tasks")
	project := addField(admin, tasks.ID, "Project", "link", linkBody(projects.ID, "manyToMany", "clearReference"))
	// One to many: a task names one main project, and each project is the main
	// project of one task only.
	main := addField(admin, tasks.ID, "Main project", "link", linkBody(projects.ID, "oneToMany", "clearReference"))
	parent := addField(admin, tasks.ID, "Parent", "link", linkBody(tasks.ID, "", ""))
	points := addField(admin, tasks.ID, "Points", "number", map[string]any{"format": "integer"})
	score := addField(admin, tasks.ID, "Score", "formula", formulaBody("{Points} * 2"))
	parentScore := addField(admin, tasks.ID, "Parent score", "lookup", map[string]any{
		"linkFieldId": parent.ID, "targetFieldId": score.ID, "mode": "first",
	})
	parentPoints := addField(admin, tasks.ID, "Parent points", "rollup", map[string]any{
		"linkFieldId": parent.ID, "targetFieldId": points.ID, "mode": "sum",
	})
	projectNames := addField(admin, tasks.ID, "Project names", "lookup", map[string]any{
		"linkFieldId": project.ID, "targetFieldId": primary(admin, projects).ID, "mode": "join",
	})
	tasks = getTable(admin, tasks.ID)

	p := addRecords(admin, projects, "P1", "P2")
	created := addRecords(admin, tasks, "A", "B", "C")
	a, b, c := created[0], created[1], created[2]
	updateRecords(admin, tasks.ID,
		api.RecordPatch{ID: a.ID, Values: map[string]any{
			points.ID.String(): 1, project.ID.String(): []string{p[0].ID.String(), p[1].ID.String()},
			main.ID.String(): []string{p[0].ID.String()},
		}},
		api.RecordPatch{ID: b.ID, Values: map[string]any{points.ID.String(): 2, parent.ID.String(): []string{a.ID.String()}}},
		// Two parents, in this order: the copy has to keep it.
		api.RecordPatch{ID: c.ID, Values: map[string]any{
			points.ID.String(): 3, parent.ID.String(): []string{b.ID.String(), a.ID.String()},
		}},
	)
	// What the source computes, for the copy to compute the same.
	var sourceC, sourceA api.Record
	getRecord(admin, tasks.ID, c.ID).into(&sourceC)
	getRecord(admin, tasks.ID, a.ID).into(&sourceA)
	if sourceC.Values[parentPoints.ID.String()] != float64(3) || sourceC.Values[parentScore.ID.String()] != float64(4) ||
		sourceA.Values[projectNames.ID.String()] != "P1, P2" {
		t.Fatalf("the source computes %+v and %+v", sourceA.Values, sourceC.Values)
	}
	// A saved view that names a record of the table through the self-link.
	grid := tasks.Views[0]
	admin.send(http.MethodPatch, url("views", grid.ID.String()), map[string]any{
		"config": map[string]any{"filter": map[string]any{
			"fieldId": parent.ID, "operator": "eq", "value": a.ID.String(),
		}},
	}).wantStatus(http.StatusOK)

	copied := duplicateTable(admin, tasks.ID, "", true)
	byName := func(name string) api.Field { return fieldByName(t, copied, name) }
	copiedProject, copiedMain, copiedParent := byName("Project"), byName("Main project"), byName("Parent")
	copiedPoints, copiedScore := byName("Points"), byName("Score")
	copiedParentScore, copiedParentPoints, copiedProjectNames := byName("Parent score"), byName("Parent points"), byName("Project names")

	// A link to another table still points at that table; a self-link points
	// at the copy.
	if copiedProject.Link.TargetTableID != projects.ID || copiedMain.Link.TargetTableID != projects.ID ||
		copiedProject.Link.SelfLink || copiedMain.Link.SelfLink {
		t.Fatalf("the copied links to Projects are %+v and %+v", copiedProject.Link, copiedMain.Link)
	}
	if copiedParent.Link.TargetTableID != copied.ID || !copiedParent.Link.SelfLink {
		t.Fatalf("the copied self-link is %+v", copiedParent.Link)
	}
	// What a computed field reads is the copy's own field, and so is every
	// field named inside it, down to the formula a lookup carries.
	for _, f := range copied.Fields {
		raw, _ := json.Marshal(f.Options)
		for _, source := range tasks.Fields {
			if strings.Contains(string(raw), source.ID.String()) {
				t.Fatalf("the options of the copied %q still name the source's field %q: %s", f.Name, source.Name, raw)
			}
		}
	}
	if copiedParentScore.Lookup.LinkFieldID != copiedParent.ID || copiedParentScore.Lookup.TargetFieldID != copiedScore.ID ||
		copiedProjectNames.Lookup.LinkFieldID != copiedProject.ID {
		t.Fatalf("the copied computed fields read %+v and %+v", copiedParentScore.Lookup, copiedProjectNames.Lookup)
	}
	// A rollup keeps its references in its options.
	var copiedRollup fieldtypes.LookupOptions
	rawOptions, _ := json.Marshal(copiedParentPoints.Options)
	if err := kernel.Unmarshal(rawOptions, &copiedRollup); err != nil || copiedRollup.LinkFieldID != copiedParent.ID ||
		copiedRollup.TargetFieldID != copiedPoints.ID {
		t.Fatalf("the copied rollup reads %+v", copiedParentPoints.Options)
	}
	var copiedLookup fieldtypes.LookupOptions
	rawOptions, _ = json.Marshal(copiedParentScore.Options)
	if err := kernel.Unmarshal(rawOptions, &copiedLookup); err != nil {
		t.Fatalf("the options of the copied lookup are %+v", copiedParentScore.Options)
	}
	var embedded fieldtypes.FormulaOptions
	if err := kernel.Unmarshal(copiedLookup.TargetOptions, &embedded); err != nil {
		t.Fatalf("the target options of the copied lookup are %+v", copiedLookup.TargetOptions)
	}
	if !strings.Contains(embedded.Formula, "{"+copiedPoints.ID.String()+"}") || !sameJSON(embedded.FieldIDs, []uuid.UUID{copiedPoints.ID}) {
		t.Fatalf("the formula the copied lookup carries is %+v, want it to read the copied Points", embedded)
	}

	// The links of the copied records: to another table the same records, and
	// inside the table the copies, in the order they were written.
	rows := query(admin, copied.ID, api.RecordsQuery{})
	if len(rows.Records) != 3 || names(admin, copied, rows)[0] != "A" || names(admin, copied, rows)[2] != "C" {
		t.Fatalf("the copy holds %+v, want A, B and C in that order", rows.Records)
	}
	ac, bc, cc := rows.Records[0], rows.Records[1], rows.Records[2]
	if got := linked(t, ac, copiedProject); !slices.Equal(got, []uuid.UUID{p[0].ID, p[1].ID}) {
		t.Fatalf("the copy of A links to %v through Project, want the projects A links to", got)
	}
	if got := linked(t, ac, copiedMain); !slices.Equal(got, []uuid.UUID{p[0].ID}) {
		t.Fatalf("the copy of A links to %v through Main project", got)
	}
	if got := linked(t, bc, copiedParent); !slices.Equal(got, []uuid.UUID{ac.ID}) {
		t.Fatalf("the copy of B links to %v through Parent, want the copy of A %s", got, ac.ID)
	}
	if got := linked(t, cc, copiedParent); !slices.Equal(got, []uuid.UUID{bc.ID, ac.ID}) {
		t.Fatalf("the copy of C links to %v through Parent, want the copies of B and A in that order", got)
	}
	// The source is untouched, and none of the copy's edges names a source record.
	source := query(admin, tasks.ID, api.RecordsQuery{})
	if got := linked(t, source.Records[2], parent); !slices.Equal(got, []uuid.UUID{b.ID, a.ID}) {
		t.Fatalf("the source's C links to %v, want %v", got, []uuid.UUID{b.ID, a.ID})
	}
	copiedLinks := []uuid.UUID{copiedProject.ID, copiedMain.ID, copiedParent.ID}
	strays := s.count(`SELECT count(*) FROM deskdb.links
		WHERE field_id = ANY($1) AND (source_record_id = ANY($2) OR target_record_id = ANY($2))`,
		copiedLinks, []uuid.UUID{a.ID, b.ID, c.ID})
	if strays != 0 {
		t.Fatalf("%d edges of the copy name a record of the source", strays)
	}

	// The copied views name the copy's field and the copy of the record.
	copiedGrid := viewByName(t, copied.Views, grid.Name)
	var copiedFilter struct {
		Filter struct {
			FieldID uuid.UUID `json:"fieldId"`
			Value   string    `json:"value"`
		} `json:"filter"`
	}
	readFilter := func(view api.View) {
		t.Helper()
		raw, _ := json.Marshal(view.Config)
		if err := kernel.Unmarshal(raw, &copiedFilter); err != nil {
			t.Fatalf("the configuration of the view is %+v", view.Config)
		}
	}
	readFilter(copiedGrid)
	if copiedGrid.ID == grid.ID {
		t.Fatalf("the copied view is %+v", copiedGrid)
	}
	if copiedFilter.Filter.FieldID != copiedParent.ID || copiedFilter.Filter.Value != ac.ID.String() {
		t.Fatalf("the copied view's filter is %+v, want the copied link and the copy of A", copiedFilter.Filter)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.links WHERE field_id = $1 AND target_record_id = $2`, copiedParent.ID, bc.ID); n != 1 {
		t.Fatalf("the copy's links to the copy of B: %d", n)
	}

	// The computed fields of the copy compute from the copy's own records.
	value := func(record api.Record, field api.Field) any { return record.Values[field.ID.String()] }
	if value(ac, copiedScore) != float64(2) || value(bc, copiedParentScore) != float64(2) ||
		value(cc, copiedParentScore) != float64(4) || value(cc, copiedParentPoints) != float64(3) ||
		value(ac, copiedProjectNames) != "P1, P2" {
		t.Fatalf("the copy computes %+v, %+v, %+v, %+v and %+v", value(ac, copiedScore), value(bc, copiedParentScore),
			value(cc, copiedParentScore), value(cc, copiedParentPoints), value(ac, copiedProjectNames))
	}
	updateRecords(admin, copied.ID, api.RecordPatch{ID: ac.ID, Values: map[string]any{copiedPoints.ID.String(): 10}})
	updateRecords(admin, tasks.ID, api.RecordPatch{ID: a.ID, Values: map[string]any{points.ID.String(): 7}})
	copiedAgain := query(admin, copied.ID, api.RecordsQuery{})
	sourceAgain := query(admin, tasks.ID, api.RecordsQuery{})
	if got := value(copiedAgain.Records[1], copiedParentScore); got != float64(20) {
		t.Fatalf("the copy's B reads %v from the copy of A, want the copy's own 20", got)
	}
	if got := value(sourceAgain.Records[1], parentScore); got != float64(14) {
		t.Fatalf("the source's B reads %v from A, want 14", got)
	}
	if got := value(copiedAgain.Records[1], copiedParentScore); got == value(sourceAgain.Records[1], parentScore) {
		t.Fatal("the copy and the source compute the same from different records")
	}

	// The rule of a one-to-many link holds for the copy's field as it does
	// for the source's: each project is one record's main project.
	admin.send(http.MethodPatch, url("tables", copied.ID.String(), "records"), api.RecordsUpdate{Records: []api.RecordPatch{{
		ID: bc.ID, Values: map[string]any{copiedMain.ID.String(): []string{p[0].ID.String()}},
	}}}).refused(http.StatusConflict, "Main project")
	admin.send(http.MethodPatch, url("tables", tasks.ID.String(), "records"), api.RecordsUpdate{Records: []api.RecordPatch{{
		ID: b.ID, Values: map[string]any{main.ID.String(): []string{p[0].ID.String()}},
	}}}).refused(http.StatusConflict, "Main project")

	// The copy has a dependency graph of its own: its link cannot go while
	// its lookup reads it, and the copy of that lookup is the one named.
	admin.send(http.MethodDelete, url("fields", copiedParent.ID.String()), nil).refused(http.StatusConflict, "Parent score")
	if got := fieldImpact(admin, copiedParent.ID); got.Total != 2 || got.Direct[0].TableID != copied.ID {
		t.Fatalf("the impact of the copied link is %+v, want its two readers in the copy", got)
	}
	// Deleting a project clears the copy's links to it as it does the source's,
	// since both point at the same record.
	deleteRecords(admin, projects.ID, p[0].ID)
	copiedAfter := query(admin, copied.ID, api.RecordsQuery{})
	sourceAfter := query(admin, tasks.ID, api.RecordsQuery{})
	if got := linked(t, copiedAfter.Records[0], copiedProject); !slices.Equal(got, []uuid.UUID{p[1].ID}) {
		t.Fatalf("after the delete the copy of A links to %v through Project", got)
	}
	if got := linked(t, sourceAfter.Records[0], project); !slices.Equal(got, []uuid.UUID{p[1].ID}) {
		t.Fatalf("after the delete A links to %v through Project", got)
	}
	if _, ok := copiedAfter.Records[0].Values[copiedMain.ID.String()]; ok {
		t.Fatal("the copy of A still names the deleted project as its main project")
	}
	if got := value(copiedAfter.Records[0], copiedProjectNames); got != "P2" {
		t.Fatalf("the copy's project names are %v, want P2", got)
	}

	// A structure-only copy has no records, so nothing of a record is
	// rewritten: its view still names the record the source's view names.
	structure := duplicateTable(admin, tasks.ID, "", false)
	structureGrid := viewByName(t, structure.Views, grid.Name)
	readFilter(structureGrid)
	if copiedFilter.Filter.Value != a.ID.String() {
		t.Fatalf("a structure-only copy's filter names %q, want the source's record", copiedFilter.Filter.Value)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.links l JOIN deskdb.fields f ON f.id = l.field_id
		WHERE f.table_id = $1`, structure.ID); n != 0 {
		t.Fatalf("a structure-only copy holds %d links", n)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'table.duplicate' AND workspace_id = $1`, ws.ID); n != 2 {
		t.Fatalf("the audit log holds %d duplications, want 2", n)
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
