package blocks_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/pages"
	"github.com/Delogon/deskdb/internal/pages/blocks"
	"github.com/Delogon/deskdb/internal/tables"
)

func TestButtonChecks(t *testing.T) {
	table, field, created, automation := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	schema := &pages.Schema{
		Tables: map[uuid.UUID]tables.Table{table: {ID: table, Name: "Tasks", Fields: []tables.Field{
			{ID: field, TableID: table, Name: "Status", Type: fieldtypes.Text},
			{ID: created, TableID: table, Name: "Made", Type: fieldtypes.CreatedTime},
		}}},
		Automations: map[uuid.UUID]bool{automation: true},
	}
	set := []blocks.ButtonValue{{FieldID: field, Value: map[string]any{"var": "word"}}}
	type act = blocks.ButtonAction
	for name, c := range map[string]struct {
		props blocks.ButtonProps
		want  []string
	}{
		"create": {blocks.ButtonProps{Label: "New", TableID: &table, Action: act{Type: "create_record", Values: set}}, nil},
		"update": {blocks.ButtonProps{Label: "Done", Style: "danger", TableID: &table, Record: "task",
			Action: act{Type: "update_record", Values: set}}, nil},
		"open the record": {blocks.ButtonProps{Label: "Open", TableID: &table, Record: "task",
			Action: act{Type: "open", OpenRecord: true}}, nil},
		"set":   {blocks.ButtonProps{Label: "All", Action: act{Type: "set_variable", Variable: "word"}}, nil},
		"run":   {blocks.ButtonProps{Label: "Run", Action: act{Type: "run_automation", AutomationID: &automation}}, nil},
		"empty": {blocks.ButtonProps{}, []string{pages.CodeInvalid}},
		"no record": {blocks.ButtonProps{Label: "Done", TableID: &table, Action: act{Type: "update_record", Values: set}},
			[]string{pages.CodeInvalid}},
		"computed field": {blocks.ButtonProps{Label: "New", TableID: &table,
			Action: act{Type: "create_record", Values: []blocks.ButtonValue{{FieldID: created}}}}, []string{pages.CodeFieldType}},
		"unknown variable": {blocks.ButtonProps{Label: "New", TableID: &table, Action: act{Type: "create_record",
			Values: []blocks.ButtonValue{{FieldID: field, Value: map[string]any{"var": "nothing"}}}}},
			[]string{pages.CodeVarUndefined}},
		"set me":      {blocks.ButtonProps{Label: "Me", Action: act{Type: "set_variable", Variable: "me"}}, []string{pages.CodeInvalid}},
		"two targets": {blocks.ButtonProps{Label: "Go", Action: act{Type: "open"}}, []string{pages.CodeInvalid}},
		"foreign setting": {blocks.ButtonProps{Label: "Run", Action: act{Type: "run_automation", AutomationID: &automation, Variable: "word"}},
			[]string{pages.CodeInvalid}},
		"unknown automation": {blocks.ButtonProps{Label: "Run", Action: act{Type: "run_automation", AutomationID: &field}},
			[]string{pages.CodeUnknownAuto}},
	} {
		raw, err := json.Marshal(c.props)
		if err != nil {
			t.Fatal(err)
		}
		doc := pages.Document{Version: 1,
			Variables: []pages.Variable{{Name: "task", Type: "record", TableID: &table}, {Name: "word", Type: "text"}},
			Blocks:    []pages.Block{{ID: "b1", Type: "button", W: 2, H: 1, Props: raw}},
		}
		var got []string
		for _, p := range pages.Validate(doc, schema) {
			got = append(got, p.Code)
		}
		slices.Sort(got)
		if got = slices.Compact(got); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v: %+v", name, got, c.want, pages.Validate(doc, schema))
		}
	}
}

// Fixed values are checked against their field, and variables against what the
// field takes.
func TestButtonValuesFitTheirFields(t *testing.T) {
	table, other := uuid.New(), uuid.New()
	id := map[string]uuid.UUID{}
	var fields []tables.Field
	for name, f := range map[string]tables.Field{
		"status": {Type: fieldtypes.SingleSelect, Options: json.RawMessage(`{"options":[{"id":"optdone01","name":"Done"}]}`)},
		"tags":   {Type: fieldtypes.MultiSelect, Options: json.RawMessage(`{"options":[{"id":"opturgent","name":"Urgent"}]}`)},
		"due":    {Type: fieldtypes.Date}, "at": {Type: fieldtypes.DateTime}, "n": {Type: fieldtypes.Number},
		"who": {Type: fieldtypes.Collaborator}, "files": {Type: fieldtypes.Attachment},
		"link": {Type: fieldtypes.Link, Options: json.RawMessage(`{"targetTableId":"` + other.String() + `"}`)},
	} {
		id[name] = uuid.New()
		f.ID, f.TableID, f.Name = id[name], table, name
		fields = append(fields, f)
	}
	schema := &pages.Schema{Tables: map[uuid.UUID]tables.Table{
		table: {ID: table, Name: "Tasks", Fields: fields}, other: {ID: other, Name: "Other"},
	}}
	status := id["status"]
	variables := []pages.Variable{
		{Name: "pick", Type: "select", TableID: &table, FieldID: &status},
		{Name: "word", Type: "text"}, {Name: "num", Type: "number"},
		{Name: "rec", Type: "record", TableID: &other}, {Name: "mine", Type: "record", TableID: &table},
	}
	v := func(name string) any { return map[string]any{"var": name} }
	for _, c := range []struct {
		field string
		value any
		want  string
	}{
		{"status", "optdone01", ""}, {"status", "nope", pages.CodeBadValue}, {"status", v("pick"), ""},
		{"status", v("word"), pages.CodeVarType}, {"tags", []any{"opturgent"}, ""}, {"tags", "opturgent", pages.CodeBadValue},
		{"tags", v("pick"), pages.CodeVarType}, {"due", "2026-01-31", ""}, {"due", "tomorrow", pages.CodeBadValue},
		{"due", v("today"), ""}, {"due", v("now"), pages.CodeVarType}, {"at", v("now"), ""}, {"at", v("today"), pages.CodeVarType},
		{"n", 2, ""}, {"n", "many", pages.CodeBadValue}, {"n", v("num"), ""}, {"n", nil, ""},
		{"who", v("me"), ""}, {"who", uuid.Nil.String(), pages.CodeBadValue}, {"who", "Eve", pages.CodeBadValue},
		{"link", []any{uuid.NewString()}, ""}, {"link", v("rec"), ""}, {"link", v("mine"), pages.CodeVarType},
		{"files", nil, pages.CodeFieldType},
	} {
		raw, err := json.Marshal(blocks.ButtonProps{Label: "New", TableID: &table, Action: blocks.ButtonAction{
			Type: "create_record", Values: []blocks.ButtonValue{{FieldID: id[c.field], Value: c.value}}}})
		if err != nil {
			t.Fatal(err)
		}
		problems := pages.Validate(pages.Document{Version: 1, Variables: variables,
			Blocks: []pages.Block{{ID: "b1", Type: "button", W: 2, H: 1, Props: raw}}}, schema)
		got := ""
		if len(problems) > 0 {
			got = problems[0].Code
		}
		if got != c.want {
			t.Errorf("%s = %v: %q, want %q: %+v", c.field, c.value, got, c.want, problems)
		}
	}

	// What set_variable writes has the variable's type.
	for _, c := range []struct {
		variable string
		value    any
		want     string
	}{
		{"pick", "optdone01", ""}, {"pick", "nope", pages.CodeBadValue}, {"num", 3, ""}, {"num", "three", pages.CodeBadValue},
		{"num", v("num"), ""}, {"num", v("word"), pages.CodeVarType}, {"rec", v("mine"), pages.CodeVarType},
		{"rec", uuid.Nil.String(), pages.CodeBadValue}, {"word", nil, ""},
	} {
		raw, err := json.Marshal(blocks.ButtonProps{Label: "Set",
			Action: blocks.ButtonAction{Type: "set_variable", Variable: c.variable, Value: c.value}})
		if err != nil {
			t.Fatal(err)
		}
		problems := pages.Validate(pages.Document{Version: 1, Variables: variables,
			Blocks: []pages.Block{{ID: "b1", Type: "button", W: 2, H: 1, Props: raw}}}, schema)
		got := ""
		if len(problems) > 0 {
			got = problems[0].Code
		}
		if got != c.want {
			t.Errorf("set %s to %v: %q, want %q: %+v", c.variable, c.value, got, c.want, problems)
		}
	}
}
