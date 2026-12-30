package templates

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/pages"
	"github.com/Delogon/deskdb/internal/tables"
)

// made is what creating the planned tables gives.
func made(specs []tables.NewTable) []tables.Table {
	var out []tables.Table
	for _, spec := range specs {
		t := tables.Table{ID: spec.ID, Name: spec.Name, Storage: spec.Storage}
		for _, f := range spec.Fields {
			t.Fields = append(t.Fields, tables.Field{ID: f.ID, TableID: spec.ID, Name: f.Name, Type: f.Type,
				Options: f.Options, IsPrimary: f.IsPrimary, Required: f.Required})
		}
		out = append(out, t)
	}
	return out
}

func valid(t *testing.T, name string, doc pages.Document, list []tables.Table) {
	t.Helper()
	schema := &pages.Schema{Tables: map[uuid.UUID]tables.Table{}}
	for _, table := range list {
		schema.Tables[table.ID] = table
	}
	for _, p := range pages.Validate(doc, schema) {
		t.Errorf("%s: %s", name, p.Message)
	}
}

// Every template is a valid page over the tables it creates, in both
// languages, and finds them again.
func TestEveryTemplateValidatesOverItsOwnTables(t *testing.T) {
	for _, tmpl := range all {
		for _, language := range []string{English, German} {
			fit := matchTemplate(tmpl, nil, nil)
			specs, err := plan(tmpl, &fit, nil, language)
			if err != nil {
				t.Fatal(err)
			}
			list := made(specs)
			valid(t, tmpl.id+" "+language, document(tmpl, fit, list, language), list)

			again := matchTemplate(tmpl, list, nil)
			if !again.Complete {
				t.Errorf("%s %s: does not fit what it created: %v", tmpl.id, language, again.Missing)
				continue
			}
			for key, id := range fit.Tables {
				if again.Tables[key] != id {
					t.Errorf("%s %s: %s took another table", tmpl.id, language, key)
				}
			}
			for key, id := range fit.Fields {
				if again.Fields[key] != id {
					t.Errorf("%s %s: %s took another field", tmpl.id, language, key)
				}
			}
		}
	}
}

func field(name string, typ fieldtypes.ID, options ...string) tables.Field {
	f := tables.Field{ID: uuid.New(), Name: name, Type: typ}
	if len(options) > 0 {
		var o fieldtypes.SelectOptions
		for i, n := range options {
			o = append(o, fieldtypes.SelectOption{ID: "option000" + string(rune('a'+i)), Name: n})
		}
		f.Options, _ = json.Marshal(map[string]any{"options": o})
	}
	return f
}

func table(name string, fields ...tables.Field) tables.Table {
	fields[0].IsPrimary = true
	return tables.Table{ID: uuid.New(), Name: name, Fields: fields}
}

func complete(list []tables.Table) []string {
	var out []string
	for _, fit := range Match(list) {
		if fit.Complete {
			out = append(out, fit.Template)
		}
	}
	return out
}

func TestMatch(t *testing.T) {
	text := func(n string) tables.Field { return field(n, fieldtypes.Text) }
	// Other names than the templates', and only what each one needs.
	work := table("Work", text("Title"), field("State", fieldtypes.SingleSelect, "Open", "Closed"),
		field("Who", fieldtypes.Collaborator), field("When", fieldtypes.DateTime))
	stock := table("Parts", text("Part"), field("Stock level", fieldtypes.Number))
	prices := table("Prices", text("Part"), field("Price", fieldtypes.Number))
	people := table("Crew", text("Who"), field("Mail address", fieldtypes.Text))
	series := table("Sensors", field("At", fieldtypes.DateTime), field("Room", fieldtypes.Text), field("Degrees", fieldtypes.Number))
	series.Storage = tables.Storage{Kind: tables.StorageTimeSeries, TimeFieldID: &series.Fields[0].ID,
		SeriesFieldIDs: []uuid.UUID{series.Fields[1].ID}}
	deals := table("Opportunities", text("Title"), field("Pipeline stage", fieldtypes.SingleSelect, "New", "Won"), field("Close", fieldtypes.Date))

	for name, c := range map[string]struct {
		list []tables.Table
		want []string
	}{
		"nothing":             {nil, nil},
		"tasks":               {[]tables.Table{work}, []string{TaskTracker}},
		"a price is no stock": {[]tables.Table{prices}, nil},
		"stock":               {[]tables.Table{prices, stock}, []string{Inventory}},
		"people":              {[]tables.Table{people}, []string{TeamDirectory}},
		"deals alone":         {[]tables.Table{deals}, nil},
		"deals and contacts":  {[]tables.Table{deals, people}, []string{CRM, TeamDirectory}},
		"series":              {[]tables.Table{series}, []string{TimeSeries}},
	} {
		if got := complete(c.list); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}

	// The table that says what it is comes first.
	tasks := work
	tasks.ID, tasks.Name = uuid.New(), "Tasks"
	if got := Match([]tables.Table{work, tasks})[0].Tables["tasks"]; got != tasks.ID {
		t.Errorf("tasks: %v", got)
	}
	// A pinned table that lacks a field is not replaced by another.
	tmpl, _ := find(TaskTracker)
	if fit := matchTemplate(tmpl, []tables.Table{work, stock}, map[string]uuid.UUID{"tasks": stock.ID}); fit.Complete {
		t.Errorf("pinned: %+v", fit)
	}
}

func TestFreeNames(t *testing.T) {
	taken := tableNames([]tables.Table{{Name: "tasks"}, {Name: "Tasks 2"}})
	if got := free(taken, "Tasks"); got != "Tasks 3" {
		t.Error(got)
	}
}
