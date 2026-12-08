package integration

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/cli"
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

// schema apply sends the new fields of an existing table as one batch: a
// refused field leaves the table as it was and every step of it is listed.
func TestCLISchemaApplySendsOneBatchPerTable(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	dst := createBase(ada, ws.ID, "Dst")
	tasks := createTable(ada, dst.ID, "Tasks")
	e := s.cli(t, cliToken(t, ada, accessWrite, ws.ID))
	path := filepath.Join(t.TempDir(), "dst.json")
	e.run("schema", "pull", "Dst", "-o", path).ok(t)
	var file cli.SchemaFile
	raw, _ := os.ReadFile(path)
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	write := func(fields ...cli.SchemaField) {
		t.Helper()
		f := file
		f.Tables = append([]cli.SchemaTable(nil), file.Tables...)
		for i := range f.Tables {
			if f.Tables[i].Name == "Tasks" {
				f.Tables[i].Fields = append(append([]cli.SchemaField(nil), f.Tables[i].Fields...), fields...)
			}
		}
		data, _ := json.Marshal(f)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write(cli.SchemaField{Name: "Good", Type: "text"},
		cli.SchemaField{Name: "Bad", Type: "formula", Options: map[string]any{"formula": "{Nope} + 1"}})
	r := e.run("schema", "apply", "Dst", path)
	if r.code == 0 || !strings.Contains(r.stdout, "Refused by the server") ||
		!strings.Contains(r.stdout, "+ field Tasks.Good") || !strings.Contains(r.stdout, "+ field Tasks.Bad") {
		t.Fatalf("a refused batch: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if n := len(getTable(ada, tasks.ID).Fields); n != len(tasks.Fields) {
		t.Fatalf("a refused batch added fields: %d, want %d", n, len(tasks.Fields))
	}

	write(cli.SchemaField{Name: "Good", Type: "text"}, cli.SchemaField{Name: "Count", Type: "number"})
	r = e.run("schema", "apply", "Dst", path).ok(t)
	if strings.Contains(r.stdout, "Refused") {
		t.Fatalf("apply:\n%s", r.stdout)
	}
	got := getTable(ada, tasks.ID)
	if len(got.Fields) != len(tasks.Fields)+2 || got.Fields[len(got.Fields)-2].Name != "Good" || got.Fields[len(got.Fields)-1].Name != "Count" {
		t.Errorf("fields after apply: %+v", got.Fields)
	}
}
