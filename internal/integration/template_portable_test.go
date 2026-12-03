package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
)

// templateFixture is a base with everything a template carries, built through
// the API the way a user builds it: two tables that link to each other, a
// lookup, a rollup, a formula that reads another formula, selects with their
// options and a default, a unique field, a collaborator field, views of four
// kinds with a form that is published, a personal view, and records.
type templateFixture struct {
	base          api.Base
	projects      api.Table
	tasks         api.Table
	projectsGrid  api.View
	grid          api.View
	board         api.View
	intake        api.View
	private       api.View
	adminID       uuid.UUID
	projectRecord map[string]api.Record
	taskRecord    map[string]api.Record
}

// newTemplateFixture builds the base the template tests export.
func newTemplateFixture(t *testing.T, admin *client, workspaceID uuid.UUID) templateFixture {
	t.Helper()
	f := templateFixture{projectRecord: map[string]api.Record{}, taskRecord: map[string]api.Record{}}
	f.adminID = admin.session().User.ID
	f.base = createBase(admin, workspaceID, "Projects")
	// The table a new base starts with becomes Projects.
	admin.ok(http.MethodPatch, url("tables", firstTable(admin, f.base.ID).ID.String()), map[string]any{"name": "Projects"}, nil)
	f.projects = getTable(admin, firstTable(admin, f.base.ID).ID)
	f.tasks = createTable(admin, f.base.ID, "Tasks")

	// Projects. A new table comes with a Status select; its options are
	// replaced, and the field gets a default.
	admin.send(http.MethodPatch, url("fields", fieldNamed(admin, f.projects, "Status").ID.String()), map[string]any{
		"options": map[string]any{"options": []map[string]any{{"name": "Active", "color": "#3b82f6"}, {"name": "Done", "color": "#22c55e"}}},
	}).wantStatus(http.StatusOK)
	status := fieldNamed(admin, getTable(admin, f.projects.ID), "Status")
	activeID := selectOptionID(t, status, "Active")
	updateField(admin, status.ID, map[string]any{"defaultValue": activeID}).wantStatus(http.StatusOK)
	budget := addField(admin, f.projects.ID, "Budget", "number", map[string]any{"format": "decimal", "precision": 2})
	code := addField(admin, f.projects.ID, "Code", "text", nil)
	updateField(admin, code.ID, map[string]any{"unique": true}).wantStatus(http.StatusOK)
	owner := addField(admin, f.projects.ID, "Owner", "collaborator", nil)
	updateField(admin, owner.ID, map[string]any{"defaultValue": f.adminID.String()}).wantStatus(http.StatusOK)
	tasksLink := addField(admin, f.projects.ID, "Tasks", "link", map[string]any{
		"targetTableId": f.tasks.ID.String(), "relation": "manyToMany", "deleteBehavior": "clearReference",
	})
	addField(admin, f.projects.ID, "Task count", "rollup", map[string]any{
		"linkFieldId": tasksLink.ID, "targetFieldId": primary(admin, getTable(admin, f.tasks.ID)).ID, "mode": "count",
	})

	// Tasks. The formula Double reads Score, which reads Priority.
	projectLink := addField(admin, f.tasks.ID, "Project", "link", map[string]any{
		"targetTableId": f.projects.ID.String(), "relation": "manyToMany",
	})
	priority := addField(admin, f.tasks.ID, "Priority", "number", map[string]any{"format": "integer"})
	done := addField(admin, f.tasks.ID, "Done", "checkbox", nil)
	admin.send(http.MethodPatch, url("fields", fieldNamed(admin, f.tasks, "Status").ID.String()), map[string]any{
		"options": map[string]any{"options": []map[string]any{{"name": "To do"}, {"name": "Doing"}}},
	}).wantStatus(http.StatusOK)
	taskStatus := fieldNamed(admin, getTable(admin, f.tasks.ID), "Status")
	doingID := selectOptionID(t, taskStatus, "Doing")
	addField(admin, f.tasks.ID, "Project budget", "lookup", map[string]any{
		"linkFieldId": projectLink.ID, "targetFieldId": budget.ID, "mode": "first",
	})
	addField(admin, f.tasks.ID, "Score", "formula", map[string]any{"formula": "{Priority} * 2 + 1"})
	addField(admin, f.tasks.ID, "Double", "formula", map[string]any{"formula": "{Score} + {Priority}"})

	// Views.
	f.projects = getTable(admin, f.projects.ID)
	f.tasks = getTable(admin, f.tasks.ID)
	f.projectsGrid = viewByName(t, f.projects.Views, "Grid")
	admin.send(http.MethodPatch, url("views", f.projectsGrid.ID.String()), map[string]any{"config": map[string]any{
		// One clause names a member of the workspace, which a template
		// must not carry; the other stays.
		"filter": map[string]any{"operator": "and", "args": []map[string]any{
			{"operator": "eq", "fieldId": owner.ID, "value": f.adminID.String()},
			{"operator": "isNotEmpty", "fieldId": code.ID},
		}},
		"colorRules": []map[string]any{
			{"color": "#fef3c7", "filter": map[string]any{"operator": "eq", "fieldId": owner.ID, "value": f.adminID.String()}},
			{"color": "#dbeafe", "filter": map[string]any{"operator": "isNotEmpty", "fieldId": budget.ID}},
		},
	}}).wantStatus(http.StatusOK)
	f.grid = viewByName(t, f.tasks.Views, "Grid")
	admin.send(http.MethodPatch, url("views", f.grid.ID.String()), map[string]any{"config": map[string]any{
		"sorts":  []map[string]any{{"fieldId": priority.ID, "direction": "desc"}},
		"groups": []map[string]any{{"fieldId": taskStatus.ID}},
		"filter": map[string]any{"operator": "and", "args": []map[string]any{{"operator": "isEmpty", "fieldId": done.ID}}},
		"columns": map[string]any{
			"order":  []string{primary(admin, f.tasks).ID.String(), projectLink.ID.String(), priority.ID.String()},
			"hidden": []string{fieldNamed(admin, f.tasks, "Notes").ID.String()},
		},
	}}).wantStatus(http.StatusOK)
	admin.ok(http.MethodPost, url("tables", f.tasks.ID.String(), "views"), map[string]any{"name": "Board", "kind": "kanban"}, &f.board)
	admin.send(http.MethodPatch, url("views", f.board.ID.String()), map[string]any{
		"config": map[string]any{"kanban": map[string]any{"stackFieldId": taskStatus.ID}},
		"locked": true,
	}).wantStatus(http.StatusOK)
	admin.ok(http.MethodPost, url("tables", f.tasks.ID.String(), "views"), map[string]any{"name": "Intake", "kind": "form"}, &f.intake)
	admin.send(http.MethodPatch, url("views", f.intake.ID.String()), map[string]any{"config": map[string]any{"form": map[string]any{
		"theme":  "dark",
		"accent": "#112233",
		"fields": []map[string]any{
			{"fieldId": primary(admin, f.tasks).ID, "required": true},
			{"fieldId": taskStatus.ID},
			{"fieldId": fieldNamed(admin, f.tasks, "Notes").ID, "conditions": []map[string]any{{"fieldId": taskStatus.ID, "operator": "is", "value": doingID}}},
			{"fieldId": priority.ID, "hidden": true},
		},
	}}}).wantStatus(http.StatusOK)
	admin.ok(http.MethodPost, url("tables", f.tasks.ID.String(), "views"), map[string]any{"name": "Private", "kind": "list", "personal": true}, &f.private)
	var link struct {
		Path string `json:"path"`
	}
	admin.ok(http.MethodPost, url("views", f.intake.ID.String(), "form-link"), map[string]any{}, &link)

	// Records, with links between the tables.
	name := primary(admin, f.projects).ID.String()
	f.projectRecord["Apollo"] = addRecordsWith(admin, f.projects.ID, []api.RecordInput{{Values: map[string]any{
		name: "Apollo", budget.ID.String(): 1000, status.ID.String(): activeID, code.ID.String(): "AP-1",
	}}})[0]
	f.projectRecord["Borealis"] = addRecordsWith(admin, f.projects.ID, []api.RecordInput{{Values: map[string]any{
		name: "Borealis", budget.ID.String(): 250.5, status.ID.String(): activeID, code.ID.String(): "BO-2",
		owner.ID.String(): f.adminID.String(),
	}}})[0]
	name = primary(admin, f.tasks).ID.String()
	apollo, borealis := f.projectRecord["Apollo"].ID.String(), f.projectRecord["Borealis"].ID.String()
	f.taskRecord["Design"] = addRecordsWith(admin, f.tasks.ID, []api.RecordInput{{Values: map[string]any{
		name: "Design", projectLink.ID.String(): []string{apollo}, priority.ID.String(): 3,
	}}})[0]
	f.taskRecord["Build"] = addRecordsWith(admin, f.tasks.ID, []api.RecordInput{{Values: map[string]any{
		name: "Build", projectLink.ID.String(): []string{apollo, borealis}, priority.ID.String(): 1, taskStatus.ID.String(): doingID,
		fieldNamed(admin, f.tasks, "Notes").ID.String(): apollo,
	}}})[0]
	f.taskRecord["Ship"] = addRecordsWith(admin, f.tasks.ID, []api.RecordInput{{Values: map[string]any{
		name: "Ship", projectLink.ID.String(): []string{borealis}, priority.ID.String(): 9, done.ID.String(): true,
	}}})[0]
	f.projects = getTable(admin, f.projects.ID)
	f.tasks = getTable(admin, f.tasks.ID)
	return f
}

// selectOptionID returns the id of a select option by name.
func selectOptionID(t *testing.T, field api.Field, name string) string {
	t.Helper()
	for _, option := range field.Options.(map[string]any)["options"].([]any) {
		item := option.(map[string]any)
		if item["name"] == name {
			return item["id"].(string)
		}
	}
	t.Fatalf("the field %q has no option %q", field.Name, name)
	return ""
}

// exportTemplate asks for the document of a base.
func exportTemplate(c *client, baseID uuid.UUID, includeRecords bool) (api.Template, string, http.Header) {
	c.t.Helper()
	path := url("bases", baseID.String(), "template")
	if includeRecords {
		path += "?includeRecords=true"
	}
	r := c.send(http.MethodGet, path, nil)
	r.wantStatus(http.StatusOK)
	var doc api.Template
	r.into(&doc)
	return doc, string(r.body), r.header
}

// importOK creates a base from a document that must be accepted.
func importOK(c *client, workspaceID uuid.UUID, body any) api.Base {
	c.t.Helper()
	var base api.Base
	r := importTemplate(c, workspaceID, body)
	if r.status != http.StatusCreated {
		c.t.Fatalf("import: status %d, want %d: %s", r.status, http.StatusCreated, r.body)
	}
	r.into(&base)
	return base
}

// importTemplate sends a document to the import endpoint.
func importTemplate(c *client, workspaceID uuid.UUID, body any) response {
	c.t.Helper()
	return c.send(http.MethodPost, url("workspaces", workspaceID.String(), "bases", "import"), body)
}

// fieldsByName maps the fields of a table by name.
func fieldsByName(table api.Table) map[string]api.Field {
	out := map[string]api.Field{}
	for _, f := range table.Fields {
		out[f.Name] = f
	}
	return out
}

// idMap says which identifiers of a copy stand for those of the source: the
// tables, and their fields by name. A reference may cross tables, as a link
// does, so every table of the base goes in.
func idMap(source, target []api.Table) map[string]string {
	ids := map[string]string{}
	for i := range source {
		ids[source[i].ID.String()] = target[i].ID.String()
		from, to := fieldsByName(source[i]), fieldsByName(target[i])
		for name, f := range from {
			if g, ok := to[name]; ok {
				ids[f.ID.String()] = g.ID.String()
			}
		}
	}
	return ids
}

// rewrite returns a JSON document with every identifier in ids replaced,
// as a key, as a value, and inside a text such as a formula.
func rewrite(value any, ids map[string]string) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			if mapped, ok := ids[key]; ok {
				key = mapped
			}
			out[key] = rewrite(item, ids)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = rewrite(item, ids)
		}
		return out
	case string:
		out := v
		for from, to := range ids {
			out = strings.ReplaceAll(out, from, to)
		}
		return out
	}
	return value
}

// docIDs says which identifiers of the copy stand for those of the document:
// its tables, and their fields by name.
func docIDs(doc []api.TemplateTable, target []api.Table) map[string]string {
	ids := map[string]string{}
	for i := range doc {
		ids[doc[i].ID.String()] = target[i].ID.String()
		names := map[string]uuid.UUID{}
		for _, f := range target[i].Fields {
			names[f.Name] = f.ID
		}
		for _, f := range doc[i].Fields {
			if id, ok := names[f.Name]; ok {
				ids[f.ID.String()] = id.String()
			}
		}
	}
	return ids
}

// portableValues describes a record by field name, the way a template does:
// without files, members and computed values, and with each link given as
// the primary values of the records it names.
func portableValues(c *client, table api.Table, record api.Record) map[string]any {
	c.t.Helper()
	out := map[string]any{}
	for _, f := range table.Fields {
		if f.Type == "collaborator" || f.Type == "attachment" || f.ReadOnly {
			continue
		}
		value, ok := record.Values[f.ID.String()]
		if !ok {
			continue
		}
		if f.Type == "link" {
			target := getTable(c, f.Link.TargetTableID)
			names := recordNames(c, target)
			linked := []string{}
			for _, id := range value.([]any) {
				linked = append(linked, names[fmt.Sprint(id)])
			}
			out[f.Name] = linked
			continue
		}
		out[f.Name] = value
	}
	return out
}

// recordNames maps the id of every record of a table to its primary value.
func recordNames(c *client, table api.Table) map[string]string {
	c.t.Helper()
	out := map[string]string{}
	main := primary(c, table).ID.String()
	for _, r := range query(c, table.ID, api.RecordsQuery{}).Records {
		name, _ := r.Values[main].(string)
		out[r.ID.String()] = name
	}
	return out
}

// recordNamed finds the record of a table by its primary value.
func recordNamed(c *client, table api.Table, name string) api.Record {
	c.t.Helper()
	main := primary(c, table).ID.String()
	for _, r := range query(c, table.ID, api.RecordsQuery{}).Records {
		if value, _ := r.Values[main].(string); value == name {
			return r
		}
	}
	c.t.Fatalf("%s has no record %q", table.Name, name)
	return api.Record{}
}

func TestTemplateRoundTrip(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	f := newTemplateFixture(t, admin, ws.ID)

	// Without records: the structure alone, and the flag says so.
	doc, _, _ := exportTemplate(admin, f.base.ID, false)
	if doc.Version != 1 || doc.IncludesRecords || doc.Name != "Projects" {
		t.Fatalf("unexpected document header: %+v", doc)
	}
	if len(doc.Tables) != 2 || doc.Tables[0].Name != "Projects" || doc.Tables[1].Name != "Tasks" {
		t.Fatalf("unexpected tables: %+v", doc.Tables)
	}
	for _, table := range doc.Tables {
		if len(table.Records) != 0 {
			t.Fatalf("%s carries records although none were asked for", table.Name)
		}
	}

	// With records: everything a template carries, and nothing it must not.
	doc, raw, header := exportTemplate(admin, f.base.ID, true)
	if !doc.IncludesRecords || len(doc.Tables[1].Records) != 3 || len(doc.Tables[0].Records) != 2 {
		t.Fatalf("records missing from the document: %+v", doc.Tables)
	}
	if got := header.Get("Content-Disposition"); !strings.Contains(got, "Projects.deskdb-template.json") {
		t.Fatalf("Content-Disposition %q does not name the file", got)
	}
	if strings.Contains(raw, f.adminID.String()) {
		t.Fatal("the document names a member of the workspace")
	}
	if strings.Contains(raw, "token") || strings.Contains(raw, "/forms/") {
		t.Fatal("the document carries a publication link")
	}
	projects, tasks := doc.Tables[0], doc.Tables[1]
	if len(projects.Views) != 1 || len(tasks.Views) != 3 {
		t.Fatalf("shared views are missing or a personal view is exported: %d, %d", len(projects.Views), len(tasks.Views))
	}
	for _, v := range tasks.Views {
		if v.Name == "Private" {
			t.Fatal("a personal view is in the document")
		}
	}
	exported := map[string]api.TemplateField{}
	for _, field := range projects.Fields {
		exported[field.Name] = field
	}
	if len(exported["Owner"].DefaultValue) != 0 {
		t.Fatalf("the default of a collaborator field is exported: %s", exported["Owner"].DefaultValue)
	}
	if want := `"` + selectOptionID(t, fieldNamed(admin, f.projects, "Status"), "Active") + `"`; string(exported["Status"].DefaultValue) != want {
		t.Fatalf("the default of a select field is %s, want %s", exported["Status"].DefaultValue, want)
	}
	var gridConfig map[string]any
	if err := json.Unmarshal(projects.Views[0].Config, &gridConfig); err != nil {
		t.Fatal(err)
	}
	if filter, ok := gridConfig["filter"].(map[string]any); !ok || len(filter["args"].([]any)) != 1 {
		t.Fatalf("the filter of the Projects grid is not reduced to its portable clauses: %v", gridConfig["filter"])
	}
	if filter := gridConfig["filter"].(map[string]any); filter["args"].([]any)[0].(map[string]any)["fieldId"] != fieldNamed(admin, f.projects, "Code").ID.String() {
		t.Fatalf("the wrong clause of the filter was kept: %v", gridConfig["filter"])
	}
	if rules := gridConfig["colorRules"].([]any); len(rules) != 1 {
		t.Fatalf("the colour rules are not reduced to their portable ones: %v", gridConfig["colorRules"])
	}
	for _, record := range tasks.Records {
		if _, ok := record.Values[fieldNamed(admin, f.tasks, "Project").ID.String()]; !ok {
			t.Fatalf("the record %s has no link value: %v", record.ID, record.Values)
		}
		if _, ok := record.Values[fieldNamed(admin, f.tasks, "Project budget").ID.String()]; ok {
			t.Fatal("a computed value is exported")
		}
	}
	for _, record := range projects.Records {
		if _, ok := record.Values[fieldNamed(admin, f.projects, "Owner").ID.String()]; ok {
			t.Fatal("a member is exported as a value")
		}
	}

	// Import, with the records, under the name of the request.
	schemasBefore := s.count(`SELECT count(*) FROM pg_namespace WHERE nspname LIKE 'b\_%'`)
	copyBase := importOK(admin, ws.ID, map[string]any{"template": doc, "name": "Copy", "includeRecords": true})
	if copyBase.Name != "Copy" || copyBase.WorkspaceID != ws.ID || copyBase.ID == f.base.ID {
		t.Fatalf("unexpected imported base: %+v", copyBase)
	}
	if s.count(`SELECT count(*) FROM pg_namespace WHERE nspname LIKE 'b\_%'`) != schemasBefore+1 {
		t.Fatal("the import did not create exactly one schema")
	}
	copies := listTables(admin, copyBase.ID)
	if len(copies) != 2 || copies[0].Name != "Projects" || copies[1].Name != "Tasks" {
		t.Fatalf("unexpected tables of the copy: %+v", copies)
	}
	source := []api.Table{getTable(admin, f.projects.ID), getTable(admin, f.tasks.ID)}
	target := []api.Table{getTable(admin, copies[0].ID), getTable(admin, copies[1].ID)}
	sourceIDs := map[uuid.UUID]bool{}
	for index, pair := range [][2]api.Table{{source[0], target[0]}, {source[1], target[1]}} {
		a, b := pair[0], pair[1]

		// Fields: the same, in the same order, every reference pointing at
		// the copy's own fields.
		if len(a.Fields) != len(b.Fields) {
			t.Fatalf("%s: %d fields, want %d", b.Name, len(b.Fields), len(a.Fields))
		}
		ids := idMap(source, target)
		for i := range a.Fields {
			x, y := a.Fields[i], b.Fields[i]
			sourceIDs[x.ID] = true
			if x.Name != y.Name || x.Type != y.Type || x.IsPrimary != y.IsPrimary || x.Required != y.Required || x.Unique != y.Unique || x.ReadOnly != y.ReadOnly {
				t.Fatalf("%s: field %d is %s (%s), want %s (%s)", b.Name, i, y.Name, y.Type, x.Name, x.Type)
			}
			if x.ID == y.ID {
				t.Fatalf("%s: the field %s kept the identifier of the source", b.Name, x.Name)
			}
			if want := rewrite(x.Options, ids); !reflect.DeepEqual(want, y.Options) {
				t.Fatalf("%s: options of %s differ:\n got %v\nwant %v", b.Name, x.Name, y.Options, want)
			}
			if x.Type == "collaborator" {
				// The default names a member, which no template carries.
				if y.DefaultValue != nil {
					t.Fatalf("%s: the copy of %s has a default: %v", b.Name, x.Name, y.DefaultValue)
				}
				continue
			}
			if want := rewrite(x.DefaultValue, ids); !reflect.DeepEqual(want, y.DefaultValue) {
				t.Fatalf("%s: default of %s differs: got %v, want %v", b.Name, x.Name, y.DefaultValue, want)
			}
		}

		// Views: those of the document, in order, with the same configuration
		// in terms of the copy's fields.
		exported := doc.Tables[index]
		if len(b.Views) != len(exported.Views) {
			t.Fatalf("%s: %d views, want %d", b.Name, len(b.Views), len(exported.Views))
		}
		for i, v := range exported.Views {
			w := b.Views[i]
			sourceIDs[v.ID] = true
			if v.Name != w.Name || v.Kind != w.Kind || v.Locked != w.Locked || w.Personal || v.ID == w.ID {
				t.Fatalf("%s: view %d is %s (%s, locked %v), want %s (%s, locked %v)", b.Name, i, w.Name, w.Kind, w.Locked, v.Name, v.Kind, v.Locked)
			}
			var config any
			if err := json.Unmarshal(v.Config, &config); err != nil {
				t.Fatal(err)
			}
			if want := rewrite(config, docIDs(doc.Tables, target)); !reflect.DeepEqual(want, w.Config) {
				t.Fatalf("%s: configuration of %s differs:\n got %v\nwant %v", b.Name, v.Name, w.Config, want)
			}
		}

		// Records: the same, by field name, the links included.
		main := primary(admin, a).ID.String()
		for _, r := range query(admin, a.ID, api.RecordsQuery{}).Records {
			name, _ := r.Values[main].(string)
			x, y := recordNamed(admin, a, name), recordNamed(admin, b, name)
			sourceIDs[x.ID] = true
			if x.ID == y.ID {
				t.Fatalf("%s: the record %q kept the identifier of the source", b.Name, name)
			}
			if want, got := portableValues(admin, a, x), portableValues(admin, b, y); !reflect.DeepEqual(want, got) {
				t.Fatalf("%s: record %q differs:\n got %v\nwant %v", b.Name, name, got, want)
			}
			// Computed fields compute the same from the copy's own records.
			for _, field := range a.Fields {
				switch field.Type {
				case "formula", "lookup", "rollup":
				default:
					continue
				}
				got, want := y.Values[fieldsByName(b)[field.Name].ID.String()], r.Values[field.ID.String()]
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("%s: record %q: %s is %v, want %v", b.Name, name, field.Name, got, want)
				}
			}
		}
	}
	// Every identifier of the copy is new.
	for _, table := range target {
		if sourceIDs[table.ID] {
			t.Fatal("a table of the copy has the identifier of a table of the source")
		}
		for _, field := range table.Fields {
			if sourceIDs[field.ID] {
				t.Fatalf("the field %s of the copy has the identifier of a field of the source", field.Name)
			}
		}
		for _, v := range table.Views {
			if sourceIDs[v.ID] {
				t.Fatalf("the view %s of the copy has the identifier of a view of the source", v.Name)
			}
		}
		for _, r := range query(admin, table.ID, api.RecordsQuery{}).Records {
			if sourceIDs[r.ID] {
				t.Fatal("a record of the copy has the identifier of a record of the source")
			}
		}
	}
	// The form of the copy is not published.
	if n := s.count(`SELECT count(*) FROM deskdb.form_links l
		JOIN deskdb.views v ON v.id = l.view_id JOIN deskdb.tables t ON t.id = v.table_id
		WHERE t.base_id = $1`, copyBase.ID); n != 0 {
		t.Fatalf("the copy has %d published forms", n)
	}

	// The same document again, without the records and under the name of
	// the document: a second base, empty, called as the source was.
	third := importOK(admin, ws.ID, map[string]any{"template": doc})
	if third.Name != "Projects" {
		t.Fatalf("the base is called %q, want the name of the document", third.Name)
	}
	thirdTables := listTables(admin, third.ID)
	if n := len(query(admin, thirdTables[1].ID, api.RecordsQuery{}).Records); n != 0 {
		t.Fatalf("the base without records has %d tasks", n)
	}
	if sourceIDs[thirdTables[0].ID] || sourceIDs[thirdTables[1].ID] || thirdTables[0].ID == target[0].ID {
		t.Fatal("the third base reuses a table identifier")
	}
	if a, b := getTable(admin, target[1].ID), getTable(admin, thirdTables[1].ID); !reflect.DeepEqual(
		rewrite(a.Views[0].Config, idMap(target, []api.Table{getTable(admin, thirdTables[0].ID), b})), b.Views[0].Config) {
		t.Fatalf("the third base's grid differs from the copy's: %v vs %v", b.Views[0].Config, a.Views[0].Config)
	}

	// Exporting the copy gives the document of the source, identifiers
	// apart: a template is stable over round trips.
	again, _, _ := exportTemplate(admin, copyBase.ID, true)
	if len(again.Tables) != 2 || len(again.Tables[1].Views) != 3 || len(again.Tables[1].Records) != 3 || len(again.Tables[0].Records) != 2 {
		t.Fatalf("re-export differs: %+v", again)
	}
	fourth := importOK(admin, ws.ID, map[string]any{"template": again, "includeRecords": true})
	if n := len(query(admin, listTables(admin, fourth.ID)[1].ID, api.RecordsQuery{}).Records); n != 3 {
		t.Fatalf("the re-imported base has %d tasks, want 3", n)
	}
}

func TestTemplateRoundTripWithTableScopedRecordIDs(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Shared record IDs")
	source := getTable(admin, firstTable(admin, base.ID).ID)
	left := createTable(admin, base.ID, "Left")
	right := createTable(admin, base.ID, "Right")
	leftLink := addField(admin, source.ID, "Left record", "link", linkBody(left.ID, "", ""))
	rightLink := addField(admin, source.ID, "Right record", "link", linkBody(right.ID, "", ""))
	shared := uuid.New()
	for _, target := range []api.Table{left, right} {
		addRecordsWith(admin, target.ID, []api.RecordInput{{ID: &shared, Values: map[string]any{
			primary(admin, target).ID.String(): target.Name,
		}}})
	}
	other := addRecords(admin, left, "Other left record")[0]
	addRecordsWith(admin, source.ID, []api.RecordInput{{Values: map[string]any{
		primary(admin, source).ID.String(): "Link to both tables",
		leftLink.ID.String():               []uuid.UUID{other.ID, shared},
		rightLink.ID.String():              []uuid.UUID{shared},
	}}})
	updateField(admin, leftLink.ID, map[string]any{"required": true}).wantStatus(http.StatusOK)
	updateField(admin, rightLink.ID, map[string]any{"required": true}).wantStatus(http.StatusOK)
	leftFilter := api.Filter{Operator: "eq", FieldID: &leftLink.ID, Value: shared.String()}
	rightFilter := api.Filter{Operator: "eq", FieldID: &rightLink.ID, Value: shared.String()}
	grid := viewByName(t, source.Views, "Grid")
	admin.send(http.MethodPatch, url("views", grid.ID.String()), map[string]any{"config": api.RecordsQuery{
		Filter:     &api.Filter{Operator: "and", Args: []api.Filter{leftFilter, rightFilter}},
		ColorRules: []api.GridColorRule{{Color: "#fef3c7", Filter: &rightFilter}},
	}}).wantStatus(http.StatusOK)

	doc, _, _ := exportTemplate(admin, base.ID, true)
	imported := importOK(admin, ws.ID, map[string]any{"template": doc, "includeRecords": true})
	var sourceRecord api.Record
	targetIDs := map[string]uuid.UUID{}
	var copySource api.Table
	for _, summary := range listTables(admin, imported.ID) {
		table := getTable(admin, summary.ID)
		records := query(admin, table.ID, api.RecordsQuery{}).Records
		if table.Name == source.Name {
			if len(records) != 1 {
				t.Fatalf("imported source has %d records, want 1", len(records))
			}
			copySource, sourceRecord = table, records[0]
			continue
		}
		for _, record := range records {
			name := record.Values[primary(admin, table).ID.String()].(string)
			targetIDs[name] = record.ID
		}
	}
	leftID, rightID := targetIDs["Left"], targetIDs["Right"]
	otherID := targetIDs["Other left record"]
	if leftID == uuid.Nil || rightID == uuid.Nil || otherID == uuid.Nil || leftID == rightID || leftID == shared || rightID == shared {
		t.Fatalf("imported targets must have distinct fresh ids, got %v", targetIDs)
	}
	leftCopy, rightCopy := fieldNamed(admin, copySource, leftLink.Name), fieldNamed(admin, copySource, rightLink.Name)
	if !leftCopy.Required || !rightCopy.Required {
		t.Fatal("import lost the required settings of the link fields")
	}
	if got := linked(t, sourceRecord, leftCopy); !slices.Equal(got, []uuid.UUID{otherID, leftID}) {
		t.Fatalf("imported left links are %v, want [%v %v]", got, otherID, leftID)
	}
	if got := linked(t, sourceRecord, rightCopy); !slices.Equal(got, []uuid.UUID{rightID}) {
		t.Fatalf("imported right links are %v, want [%v]", got, rightID)
	}
	copyGrid := viewByName(t, copySource.Views, "Grid")
	raw, err := json.Marshal(copyGrid.Config)
	if err != nil {
		t.Fatal(err)
	}
	var viewQuery api.RecordsQuery
	if err := json.Unmarshal(raw, &viewQuery); err != nil {
		t.Fatal(err)
	}
	matches := query(admin, copySource.ID, viewQuery).Records
	if len(matches) != 1 || matches[0].ID != sourceRecord.ID || matches[0].RowColor != "#fef3c7" {
		t.Fatalf("imported link filters and colour rule returned %+v", matches)
	}
}

func TestTemplateImportRefusesWhatItCannotInstall(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	f := newTemplateFixture(t, admin, ws.ID)
	doc, _, _ := exportTemplate(admin, f.base.ID, true)
	missing := uuid.New()

	// edit returns a deep copy of the document with damage applied to it.
	edit := func(damage func(doc *api.Template)) api.Template {
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		var copy api.Template
		if err := json.Unmarshal(raw, &copy); err != nil {
			t.Fatal(err)
		}
		damage(&copy)
		return copy
	}
	// config changes the stored configuration of a view of the document.
	config := func(view *api.TemplateView, change func(cfg map[string]any)) {
		var cfg map[string]any
		if err := json.Unmarshal(view.Config, &cfg); err != nil {
			t.Fatal(err)
		}
		change(cfg)
		raw, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		view.Config = raw
	}
	task := func(name string) func(d *api.Template) *api.TemplateField {
		return func(d *api.Template) *api.TemplateField { return fieldIn(t, d, 1, name) }
	}
	setOptions := func(field *api.TemplateField, change func(options map[string]any)) {
		var options map[string]any
		_ = json.Unmarshal(field.Options, &options)
		change(options)
		field.Options, _ = json.Marshal(options)
	}
	setFormula := func(field *api.TemplateField, source string) {
		setOptions(field, func(options map[string]any) { options["formula"] = source })
	}

	cases := []struct {
		name, about string
		damage      func(doc *api.Template)
	}{
		{"a newer version", "version 2", func(d *api.Template) { d.Version = 2 }},
		{"no tables", "no tables", func(d *api.Template) { d.Tables = nil }},
		{"a table without fields", "has no fields", func(d *api.Template) {
			d.Tables = d.Tables[:1]
			d.Tables[0].Fields = nil
		}},
		{"an unknown field type", "unknown type", func(d *api.Template) { task("Priority")(d).Type = "hologram" }},
		{"a link to a table outside the template", "not in the template", func(d *api.Template) {
			setOptions(fieldIn(t, d, 0, "Tasks"), func(options map[string]any) { options["targetTableId"] = missing.String() })
		}},
		{"a lookup whose link is not a link", "link field of the same table", func(d *api.Template) {
			setOptions(task("Project budget")(d), func(options map[string]any) {
				options["linkFieldId"] = task("Priority")(d).ID.String()
			})
		}},
		{"a lookup of a field outside the linked table", "not in the table its link", func(d *api.Template) {
			setOptions(task("Project budget")(d), func(options map[string]any) {
				options["targetFieldId"] = task("Priority")(d).ID.String()
			})
		}},
		{"a formula reading a missing field", "references a field", func(d *api.Template) {
			setFormula(task("Score")(d), "{"+missing.String()+"} * 2")
		}},
		{"a formula reading itself", "cannot depend on itself", func(d *api.Template) {
			setFormula(task("Score")(d), "{Score} * 2")
		}},
		{"two formulas reading each other", "depend on itself", func(d *api.Template) {
			setFormula(task("Score")(d), "{Double}")
			setFormula(task("Double")(d), "{Score}")
		}},
		{"a view sorting by a missing field", "does not have", func(d *api.Template) {
			config(&d.Tables[1].Views[0], func(cfg map[string]any) {
				cfg["sorts"].([]any)[0].(map[string]any)["fieldId"] = missing.String()
			})
		}},
		{"a view listing a column of a missing field", "does not have", func(d *api.Template) {
			config(&d.Tables[1].Views[0], func(cfg map[string]any) {
				cfg["columns"].(map[string]any)["order"].([]any)[0] = missing.String()
			})
		}},
		{"a kanban stacking by a number", "Kanban stacks", func(d *api.Template) {
			config(&d.Tables[1].Views[1], func(cfg map[string]any) {
				cfg["kanban"].(map[string]any)["stackFieldId"] = task("Priority")(d).ID.String()
			})
		}},
		{"a form field that is computed", "input fields", func(d *api.Template) {
			config(&d.Tables[1].Views[2], func(cfg map[string]any) {
				cfg["form"].(map[string]any)["fields"].([]any)[2].(map[string]any)["fieldId"] = task("Score")(d).ID.String()
			})
		}},
		{"a record linking outside the template", "not in the template", func(d *api.Template) {
			key := task("Project")(d).ID.String()
			d.Tables[1].Records[0].Values[key], _ = json.Marshal([]string{missing.String()})
		}},
		{"a record linking to a record from the wrong table", "not in the template", func(d *api.Template) {
			key := task("Project")(d).ID.String()
			d.Tables[1].Records[0].Values[key], _ = json.Marshal([]uuid.UUID{d.Tables[1].Records[0].ID})
		}},
		{"a record with duplicate links", "cannot name the same record twice", func(d *api.Template) {
			key := task("Project")(d).ID.String()
			id := d.Tables[0].Records[0].ID
			d.Tables[1].Records[0].Values[key], _ = json.Marshal([]uuid.UUID{id, id})
		}},
		{"a record missing a required link", "is required", func(d *api.Template) {
			link := task("Project")(d)
			link.Required = true
			d.Tables[1].Views = d.Tables[1].Views[:2]
			delete(d.Tables[1].Records[0].Values, link.ID.String())
		}},
		{"a record with an empty required link", "is required", func(d *api.Template) {
			link := task("Project")(d)
			link.Required = true
			d.Tables[1].Views = d.Tables[1].Views[:2]
			d.Tables[1].Records[0].Values[link.ID.String()] = json.RawMessage(`[]`)
		}},
		{"two records in one table with one identifier", "same identifier", func(d *api.Template) {
			d.Tables[0].Records[1].ID = d.Tables[0].Records[0].ID
		}},
		{"a record with a value for a member", "cannot carry", func(d *api.Template) {
			d.Tables[0].Records[0].Values[fieldIn(t, d, 0, "Owner").ID.String()], _ = json.Marshal(f.adminID.String())
		}},
		{"a record with a value for a missing field", "not in the table", func(d *api.Template) {
			d.Tables[0].Records[0].Values[missing.String()], _ = json.Marshal("x")
		}},
		{"two fields with one identifier", "same identifier", func(d *api.Template) {
			d.Tables[1].Fields[2].ID = d.Tables[1].Fields[1].ID
		}},
		{"two fields with one name", "same name", func(d *api.Template) {
			d.Tables[1].Fields[2].Name = d.Tables[1].Fields[1].Name
		}},
	}
	basesBefore := s.count(`SELECT count(*) FROM deskdb.bases`)
	tablesBefore := s.count(`SELECT count(*) FROM deskdb.tables`)
	fieldsBefore := s.count(`SELECT count(*) FROM deskdb.fields`)
	viewsBefore := s.count(`SELECT count(*) FROM deskdb.views`)
	schemasBefore := s.count(`SELECT count(*) FROM pg_namespace WHERE nspname LIKE 'b\_%'`)
	for _, tc := range cases {
		doc := edit(tc.damage)
		r := importTemplate(admin, ws.ID, map[string]any{"template": doc, "name": "Refused", "includeRecords": true})
		if r.status != http.StatusUnprocessableEntity {
			t.Errorf("%s: status %d, want %d: %s", tc.name, r.status, http.StatusUnprocessableEntity, r.body)
		} else if !strings.Contains(string(r.body), tc.about) {
			t.Errorf("%s: the answer says %q, want it to mention %q", tc.name, strings.TrimSpace(string(r.body)), tc.about)
		}
		if got := s.count(`SELECT count(*) FROM deskdb.bases`); got != basesBefore {
			t.Fatalf("a refused import left a base behind: %d bases, want %d", got, basesBefore)
		}
	}
	// Nothing of the refused imports is left: no table, field, view or schema.
	if s.count(`SELECT count(*) FROM deskdb.tables`) != tablesBefore || s.count(`SELECT count(*) FROM deskdb.fields`) != fieldsBefore ||
		s.count(`SELECT count(*) FROM deskdb.views`) != viewsBefore || s.count(`SELECT count(*) FROM pg_namespace WHERE nspname LIKE 'b\_%'`) != schemasBefore {
		t.Fatal("a refused import left tables, fields, views or a schema behind")
	}
	if n := len(listBases(admin, ws.ID)); n != 1 {
		t.Fatalf("the workspace lists %d bases, want 1", n)
	}
}

// fieldIn finds a field of a table of a document by name.
func fieldIn(t *testing.T, doc *api.Template, table int, name string) *api.TemplateField {
	for i := range doc.Tables[table].Fields {
		if doc.Tables[table].Fields[i].Name == name {
			return &doc.Tables[table].Fields[i]
		}
	}
	t.Fatalf("the document has no field %q", name)
	return nil
}

func TestTemplateExportAndImportNeedMembership(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	f := newTemplateFixture(t, admin, ws.ID)
	doc, _, _ := exportTemplate(admin, f.base.ID, true)

	stranger := s.stranger("stranger@example.org", "Stranger")
	stranger.send(http.MethodGet, url("bases", f.base.ID.String(), "template"), nil).wantStatus(http.StatusNotFound)
	importTemplate(stranger, ws.ID, map[string]any{"template": doc}).wantStatus(http.StatusNotFound)
	anonymous := s.browser()
	anonymous.send(http.MethodGet, url("bases", f.base.ID.String(), "template"), nil).wantStatus(http.StatusUnauthorized)
	importTemplate(anonymous, ws.ID, map[string]any{"template": doc}).wantStatus(http.StatusUnauthorized)
	stranger.send(http.MethodGet, url("bases", uuid.New().String(), "template"), nil).wantStatus(http.StatusNotFound)
	if n := len(listBases(admin, ws.ID)); n != 1 {
		t.Fatalf("the workspace lists %d bases, want 1", n)
	}
}
