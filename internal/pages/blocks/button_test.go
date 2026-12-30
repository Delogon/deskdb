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
