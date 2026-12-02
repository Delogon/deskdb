package integration

import (
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
)

// formFixture is a table with the fields these tests put on a form.
type formFixture struct {
	table  api.Table
	name   api.Field
	notes  api.Field
	urgent api.Field
	status api.Field
	view   api.View
}

// newFormFixture creates a table and a personal form view called Intake.
func newFormFixture(t *testing.T, admin *client, workspaceID uuid.UUID) formFixture {
	t.Helper()
	base := createBase(admin, workspaceID, "Projects")
	table := createTable(admin, base.ID, "Tasks")
	f := formFixture{
		table:  table,
		name:   primary(admin, table),
		notes:  fieldNamed(admin, table, "Notes"),
		status: fieldNamed(admin, table, "Status"),
		urgent: addField(admin, table.ID, "Urgent", "checkbox", nil),
	}
	admin.ok(http.MethodPost, url("tables", table.ID.String(), "views"), map[string]any{
		"name": "Intake", "kind": "form", "personal": true,
	}, &f.view)
	return f
}

// saveForm stores a form configuration and returns the answer.
func (f formFixture) saveForm(admin *client, config map[string]any) response {
	admin.t.Helper()
	return admin.send(http.MethodPatch, url("views", f.view.ID.String()), map[string]any{"config": config})
}

// submit sends one form submission and returns the answer.
func (f formFixture) submit(admin *client, values map[string]any) response {
	admin.t.Helper()
	return admin.send(http.MethodPost, url("tables", f.table.ID.String(), "records"), api.RecordsCreate{
		FormViewID: &f.view.ID, Records: []api.RecordInput{{Values: values}},
	})
}

// created reads the records a submission stored.
func (f formFixture) created(admin *client) []api.Record {
	admin.t.Helper()
	return query(admin, f.table.ID, api.RecordsQuery{}).Records
}

func TestFormConditionsCheckRequiredAndHiddenValues(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	f := newFormFixture(t, admin, ws.ID)
	config := map[string]any{"form": map[string]any{
		"fields": []any{
			map[string]any{"fieldId": f.name.ID, "required": true},
			map[string]any{"fieldId": f.urgent.ID},
			map[string]any{"fieldId": f.notes.ID, "required": true, "conditions": []any{
				map[string]any{"fieldId": f.urgent.ID, "operator": "is", "value": "true"},
			}},
			// A field the form hides explicitly.
			map[string]any{"fieldId": f.status.ID, "hidden": true},
		},
	}}
	f.saveForm(admin, config).wantStatus(http.StatusOK)

	// The notes are required only while the checkbox is ticked. Without it
	// they may be blank, and a value sent for them anyway is dropped.
	f.submit(admin, map[string]any{
		f.name.ID.String(): "First", f.notes.ID.String(): "Nobody saw this",
	}).wantStatus(http.StatusCreated)
	// A value for a hidden field is dropped rather than refused, because the
	// same field is shown to other respondents.
	f.submit(admin, map[string]any{
		f.name.ID.String(): "Second", f.status.ID.String(): "an-option-id",
	}).wantStatus(http.StatusCreated)
	created := f.created(admin)
	if len(created) != 2 {
		t.Fatalf("created %d records, want 2: %+v", len(created), created)
	}
	for _, record := range created {
		if value, ok := record.Values[f.notes.ID.String()]; ok && value != nil && value != "" {
			t.Fatalf("a hidden value was stored: %+v", record.Values)
		}
		if value, ok := record.Values[f.status.ID.String()]; ok && value != nil && value != "" {
			t.Fatalf("a value of a hidden select was stored: %+v", record.Values)
		}
	}

	// With the checkbox ticked the notes are required.
	f.submit(admin, map[string]any{
		f.name.ID.String(): "Third", f.urgent.ID.String(): true,
	}).refused(http.StatusUnprocessableEntity, "Enter a value for Notes")
	after := f.created(admin)
	if len(after) != 2 {
		t.Fatalf("a refused submission created a record: %+v", after)
	}

	// A value for a field the form does not list at all is still refused.
	f.submit(admin, map[string]any{
		f.name.ID.String(): "Fourth", uuid.NewString(): "not a field",
	}).refused(http.StatusUnprocessableEntity, "not shown")
}

func TestFormConditionsFollowValuesThroughRecordCreation(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	f := newFormFixture(t, admin, ws.ID)
	config := map[string]any{"form": map[string]any{
		"fields": []any{
			map[string]any{"fieldId": f.name.ID},
			map[string]any{"fieldId": f.urgent.ID},
			map[string]any{"fieldId": f.notes.ID, "conditions": []any{
				map[string]any{"fieldId": f.urgent.ID, "operator": "is", "value": "true"},
			}},
			map[string]any{"fieldId": f.status.ID, "required": true, "conditions": []any{
				map[string]any{"fieldId": f.notes.ID, "operator": "isNotEmpty"},
			}},
		},
	}}
	f.saveForm(admin, config).wantStatus(http.StatusOK)

	// Cascading: the notes stay hidden while the checkbox is off, so the
	// select that depends on them stays hidden and is not required.
	f.submit(admin, map[string]any{
		f.name.ID.String(): "No details", f.notes.ID.String(): "sent anyway",
		f.status.ID.String(): "sent anyway",
	}).wantStatus(http.StatusCreated)
	// Ticking the checkbox shows the notes; filling them in shows the select,
	// whose requirement then applies.
	f.submit(admin, map[string]any{
		f.name.ID.String(): "Details", f.urgent.ID.String(): true, f.notes.ID.String(): "More",
	}).refused(http.StatusUnprocessableEntity, "Enter a value for Status")
	records := f.created(admin)
	if len(records) != 1 {
		t.Fatalf("created %d records, want 1: %+v", len(records), records)
	}
	if value := records[0].Values[f.notes.ID.String()]; value != nil && value != "" {
		t.Fatalf("the hidden notes were stored: %+v", records[0].Values)
	}
}

func TestFormConditionsKeepRequiredFieldsWithDefaults(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	f := newFormFixture(t, admin, ws.ID)
	// A required field that has a default may be hidden: the record takes the
	// default instead.
	updateField(admin, f.urgent.ID, map[string]any{
		"required": true, "defaultValue": true,
	}).wantStatus(http.StatusOK)
	config := map[string]any{"form": map[string]any{
		"fields": []any{
			map[string]any{"fieldId": f.name.ID},
			map[string]any{"fieldId": f.urgent.ID, "hidden": true},
		},
	}}
	f.saveForm(admin, config).wantStatus(http.StatusOK)
	f.submit(admin, map[string]any{f.name.ID.String(): "No flag"}).wantStatus(http.StatusCreated)
	records := f.created(admin)
	if len(records) != 1 {
		t.Fatalf("created %d records, want 1: %+v", len(records), records)
	}
	if value := records[0].Values[f.urgent.ID.String()]; value != true {
		t.Fatalf("the default of a hidden required field = %v, want true", value)
	}
}

func TestFormConditionsFollowATableChangedAfterSaving(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	f := newFormFixture(t, admin, ws.ID)
	// The notes are optional and shown only for urgent records.
	config := map[string]any{"form": map[string]any{
		"fields": []any{
			map[string]any{"fieldId": f.name.ID},
			map[string]any{"fieldId": f.urgent.ID},
			map[string]any{"fieldId": f.notes.ID, "conditions": []any{
				map[string]any{"fieldId": f.urgent.ID, "operator": "is", "value": "true"},
			}},
		},
	}}
	f.saveForm(admin, config).wantStatus(http.StatusOK)
	// Then the table makes the notes required. The saved form is now one the
	// editor would refuse, so the contract must keep the notes shown.
	updateField(admin, f.notes.ID, map[string]any{"required": true}).wantStatus(http.StatusOK)

	// A submission without the notes is refused by the form, not by the
	// table, and creates no record.
	f.submit(admin, map[string]any{f.name.ID.String(): "No details"}).
		refused(http.StatusUnprocessableEntity, "Enter a value for Notes")
	if after := f.created(admin); len(after) != 0 {
		t.Fatalf("a refused submission created a record: %+v", after)
	}
	// A value for the notes is stored although the condition does not hold:
	// the respondent saw the field.
	f.submit(admin, map[string]any{
		f.name.ID.String(): "Details", f.notes.ID.String(): "Kept",
	}).wantStatus(http.StatusCreated)
	records := f.created(admin)
	if len(records) != 1 {
		t.Fatalf("created %d records, want 1: %+v", len(records), records)
	}
	if records[0].Values[f.notes.ID.String()] != "Kept" {
		t.Fatalf("the notes of a required field were dropped: %+v", records[0].Values)
	}
}

func TestFormEditorStoresAppearanceAndOrder(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	f := newFormFixture(t, admin, ws.ID)
	config := map[string]any{"form": map[string]any{
		"cover":  map[string]any{"imageUrl": "https://example.org/banner.png", "height": "large"},
		"theme":  "dark",
		"accent": "#AABBCC",
		"fields": []any{
			map[string]any{"fieldId": f.notes.ID, "label": " Details ", "help": " Longer, please ", "conditions": []any{
				map[string]any{"fieldId": f.urgent.ID, "operator": "is", "value": "true"},
			}},
			map[string]any{"fieldId": f.name.ID},
			map[string]any{"fieldId": f.urgent.ID},
			map[string]any{"fieldId": f.status.ID, "hidden": true},
		},
	}}
	f.saveForm(admin, config).wantStatus(http.StatusOK)

	var saved api.View
	for _, view := range getTable(admin, f.table.ID).Views {
		if view.ID == f.view.ID {
			saved = view
		}
	}
	form, ok := saved.Config.(map[string]any)["form"].(map[string]any)
	if !ok {
		t.Fatalf("the saved configuration has no form: %+v", saved.Config)
	}
	if form["theme"] != "dark" || form["accent"] != "#aabbcc" {
		t.Fatalf("theme = %v accent = %v", form["theme"], form["accent"])
	}
	cover, ok := form["cover"].(map[string]any)
	if !ok || cover["imageUrl"] != "https://example.org/banner.png" || cover["height"] != "large" {
		t.Fatalf("cover = %+v", form["cover"])
	}
	fields, ok := form["fields"].([]any)
	if !ok || len(fields) != 4 {
		t.Fatalf("fields = %+v", form["fields"])
	}
	first, ok := fields[0].(map[string]any)
	if !ok || first["fieldId"] != f.notes.ID.String() {
		t.Fatalf("the order was not saved: %+v", fields)
	}
	if first["label"] != "Details" || first["help"] != "Longer, please" {
		t.Fatalf("the label and help were not trimmed: %+v", first)
	}
}

func TestFormEditorRefusesImpossibleConfiguration(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	f := newFormFixture(t, admin, ws.ID)
	cases := map[string]struct {
		form map[string]any
		why  string
	}{
		"a hidden required field": {
			form: map[string]any{"fields": []any{
				map[string]any{"fieldId": f.name.ID},
				map[string]any{"fieldId": f.notes.ID, "required": true, "hidden": true},
			}},
			why: "hidden field cannot be required",
		},
		"conditions that loop": {
			form: map[string]any{"fields": []any{
				map[string]any{"fieldId": f.name.ID},
				map[string]any{"fieldId": f.notes.ID, "conditions": []any{
					map[string]any{"fieldId": f.status.ID, "operator": "isNotEmpty"},
				}},
				map[string]any{"fieldId": f.status.ID, "conditions": []any{
					map[string]any{"fieldId": f.notes.ID, "operator": "isNotEmpty"},
				}},
			}},
			why: "depend on each other",
		},
		"a condition on a field the form hides": {
			form: map[string]any{"fields": []any{
				map[string]any{"fieldId": f.name.ID},
				map[string]any{"fieldId": f.urgent.ID, "hidden": true},
				map[string]any{"fieldId": f.notes.ID, "conditions": []any{
					map[string]any{"fieldId": f.urgent.ID, "operator": "is", "value": "true"},
				}},
			}},
			why: "cannot compare a field that is hidden",
		},
		"a cover that is not a web address": {
			form: map[string]any{
				"cover":  map[string]any{"imageUrl": "file:///etc/passwd"},
				"fields": []any{map[string]any{"fieldId": f.name.ID}},
			},
			why: "http or https",
		},
		"a theme that does not exist": {
			form: map[string]any{"theme": "neon", "fields": []any{map[string]any{"fieldId": f.name.ID}}},
			why:  "form theme",
		},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			f.saveForm(admin, map[string]any{"form": test.form}).
				refused(http.StatusUnprocessableEntity, test.why)
		})
	}
	// The form still works with the configuration it had before.
	for _, view := range getTable(admin, f.table.ID).Views {
		if view.ID != f.view.ID {
			continue
		}
		form, _ := view.Config.(map[string]any)["form"]
		if form != nil {
			t.Fatalf("a refused configuration was saved: %+v", form)
		}
	}
	f.submit(admin, map[string]any{f.name.ID.String(): "Still works"}).wantStatus(http.StatusCreated)
}
