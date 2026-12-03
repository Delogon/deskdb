package tables

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
)

func TestPortableConfigLeavesOutWhatNamesAMember(t *testing.T) {
	owner := Field{ID: kernel.NewID(), Type: fieldtypes.Collaborator}
	code := Field{ID: kernel.NewID(), Type: fieldtypes.Text}
	budget := Field{ID: kernel.NewID(), Type: fieldtypes.Number}
	member := kernel.NewID()
	table := Table{Fields: []Field{owner, code, budget}}

	raw := json.RawMessage(`{
		"filter": {"operator": "and", "args": [
			{"operator": "eq", "fieldId": "` + owner.ID.String() + `", "value": "` + member.String() + `"},
			{"operator": "isNotEmpty", "fieldId": "` + code.ID.String() + `"}]},
		"colorRules": [
			{"color": "#fff", "fieldId": "` + owner.ID.String() + `"},
			{"color": "#000", "filter": {"operator": "gt", "fieldId": "` + budget.ID.String() + `", "value": 10}},
			{"color": "#bbb", "filter": {"operator": "and", "args": [
				{"operator": "eq", "fieldId": "` + owner.ID.String() + `", "value": "` + member.String() + `"},
				{"operator": "eq", "fieldId": "` + owner.ID.String() + `", "value": "` + uuid.New().String() + `"}]}}],
		"sorts": [{"fieldId": "` + code.ID.String() + `", "direction": "asc"}]}`)

	got, err := portableConfig(table, raw)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) == string(raw) || containsID(got, member) {
		t.Fatalf("the configuration still names the member: %s", got)
	}
	var cfg struct {
		Filter struct {
			Args []map[string]any `json:"args"`
		} `json:"filter"`
		ColorRules []map[string]any `json:"colorRules"`
		Sorts      []map[string]any `json:"sorts"`
	}
	if err := kernel.Unmarshal(got, &cfg); err != nil {
		t.Fatal(err)
	}
	// The clause on the text field stays, alone in its group.
	if len(cfg.Filter.Args) != 1 || cfg.Filter.Args[0]["fieldId"] != code.ID.String() {
		t.Fatalf("the portable clause was not kept: %s", got)
	}
	// A rule that compares a member is gone, with the rule whose filter
	// would be left empty; a rule on a number stays.
	if len(cfg.ColorRules) != 1 || cfg.ColorRules[0]["color"] != "#000" {
		t.Fatalf("the colour rules were not reduced to their portable ones: %s", got)
	}
	if len(cfg.Sorts) != 1 {
		t.Fatalf("the sort was changed: %s", got)
	}

	// A configuration with nothing of the sort comes back as it was.
	plain := json.RawMessage(`{"sorts": [{"fieldId": "` + code.ID.String() + `", "direction": "asc"}]}`)
	if same, err := portableConfig(table, plain); err != nil || string(same) != string(plain) {
		t.Fatalf("a configuration without members was changed: %s (%v)", same, err)
	}
}

func containsID(raw json.RawMessage, id uuid.UUID) bool {
	return strings.Contains(string(raw), id.String())
}

func TestOrderTemplateKeepsTheTemplateOrderWhereItCan(t *testing.T) {
	// Three fields that read others: a formula reading a lookup, a lookup
	// reading a link, and a link. The template lists them in the order
	// formula, link, lookup; the creation order must be link, lookup, formula.
	fields := []plannedField{
		{def: fieldDef("formula"), typ: nil, reads: []int{2}},
		{def: fieldDef("link")},
		{def: fieldDef("lookup"), reads: []int{1}},
	}
	plan := []plannedTable{{fields: fields}}
	nodes := []plannedNode{{table: 0, field: 0}, {table: 0, field: 1}, {table: 0, field: 2}}
	order, err := orderTemplate(plan, nodes)
	if err != nil {
		t.Fatal(err)
	}
	want := []plannedNode{{table: 0, field: 1}, {table: 0, field: 2}, {table: 0, field: 0}}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("got %v, want %v", order, want)
	}

	// Two fields that read each other cannot be stored at all.
	fields[0].reads, fields[1].reads = []int{1}, []int{0}
	if _, err := orderTemplate(plan, nodes[:2]); err == nil {
		t.Fatal("a loop was accepted")
	}
}

func fieldDef(name string) api.TemplateField {
	return api.TemplateField{Name: name}
}
