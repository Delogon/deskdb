package integration

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
)

// P4: a table's schema changes in one transaction, through REST and MCP.

func TestSchemaChangeIsAllOrNothing(t *testing.T) {
	f := newMCPSchemaFixture(t)
	ada := f.ada
	path := apiPrefix + "/tables/" + f.deals.ID.String() + "/schema-changes"
	var name, company api.Field
	for _, fl := range f.deals.Fields {
		switch fl.Name {
		case "Name":
			name = fl
		case "Company":
			company = fl
		}
	}

	// Two fields swap names, the table is renamed and a field is added.
	var res struct {
		Table   api.Table   `json:"table"`
		Changed []api.Field `json:"changed"`
		Added   []api.Field `json:"added"`
	}
	ada.ok(http.MethodPost, path, map[string]any{
		"name": "Opportunities",
		"changes": []any{
			map[string]any{"fieldId": name.ID, "name": "Company", "description": "Who"},
			map[string]any{"fieldId": company.ID, "name": "name"},
		},
		"adds": []any{map[string]any{"name": "Amount", "type": "number"}},
	}, &res)
	if res.Table.Name != "Opportunities" || len(res.Changed) != 2 || len(res.Added) != 1 ||
		res.Changed[0].Name != "Company" || res.Changed[1].Name != "name" || res.Added[0].Name != "Amount" {
		t.Fatalf("answer: %+v", res)
	}
	before := getTable(ada, f.deals.ID)

	// Every clash is named; nothing is written.
	r := ada.send(http.MethodPost, path, map[string]any{
		"name":    "companies",
		"changes": []any{map[string]any{"fieldId": name.ID, "name": "AMOUNT"}},
		"adds":    []any{map[string]any{"name": "Extra", "type": "text"}, map[string]any{"name": "extra", "type": "text"}},
	})
	if r.status != http.StatusConflict {
		t.Fatalf("clashes: status %d: %s", r.status, r.body)
	}
	for _, want := range []string{`\"AMOUNT\"`, `\"Companies\"`, "adds[1]"} {
		if !strings.Contains(string(r.body), want) {
			t.Errorf("clashes: %s lacks %s", r.body, want)
		}
	}

	// A later part fails: the rename and the changes before it are undone.
	r = ada.send(http.MethodPost, path, map[string]any{
		"name":    "Renamed",
		"changes": []any{map[string]any{"fieldId": name.ID, "description": "changed"}},
		"adds": []any{
			map[string]any{"name": "Fine", "type": "text"},
			map[string]any{"name": "Broken", "type": "formula", "options": map[string]any{"formula": "{No such field} + 1"}},
		},
	})
	if r.status < 400 || r.status >= 500 || !strings.Contains(string(r.body), "adds[1]") {
		t.Fatalf("a refused add: status %d: %s", r.status, r.body)
	}
	after := getTable(ada, f.deals.ID)
	if after.Name != before.Name || len(after.Fields) != len(before.Fields) {
		t.Errorf("a refused change wrote: %q with %d fields, want %q with %d", after.Name, len(after.Fields), before.Name, len(before.Fields))
	}
	for _, fl := range after.Fields {
		if fl.ID == name.ID && fl.Description != "Who" {
			t.Errorf("the description is %q", fl.Description)
		}
	}

	// MCP: the same refusal, worded for agents, and still nothing written.
	_, msg := f.schema.callRaw("deskdb_change_fields", map[string]any{
		"base": "CRM", "table": "Opportunities", "rename_table": "Deals2",
		"change":     []any{map[string]any{"field": "Company", "description": "x"}},
		"add_fields": []any{map[string]any{"name": "Good", "type": "text"}, map[string]any{"name": "Bad", "type": "formula", "formula": "{Nope} + 1"}},
	})
	if !strings.Contains(msg, "Adding the field 'Bad' (add_fields[1])") || !strings.Contains(msg, "Nothing was changed") || strings.Contains(msg, "Already done") {
		t.Errorf("mcp refusal: %q", msg)
	}
	if got := getTable(ada, f.deals.ID); got.Name != "Opportunities" || len(got.Fields) != len(before.Fields) {
		t.Errorf("a refused MCP call wrote: %q with %d fields", got.Name, len(got.Fields))
	}
	// Two fields swap names through MCP, as the clash check allows.
	res2 := data(f.schema.call("deskdb_change_fields", map[string]any{
		"base": "CRM", "table": "Opportunities",
		"change": []any{map[string]any{"field": "Company", "new_name": "name"}, map[string]any{"field": "name", "new_name": "Company"}},
	}))
	if len(res2["changed"].([]any)) != 2 {
		t.Errorf("swap: %v", res2)
	}
}
