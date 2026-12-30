package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/toolschema"
)

// M6-A06: the read tools of contracts section 4.
func TestReadToolsAreRegisteredAsReadOnly(t *testing.T) {
	want := []string{
		"deskdb_aggregate", "deskdb_check_expression", "deskdb_describe_base", "deskdb_get_record",
		"deskdb_list_bases", "deskdb_query_records", "deskdb_record_history", "deskdb_search",
	}
	byName := map[string]Tool{}
	for _, tool := range Registry() {
		byName[tool.Name] = tool
	}
	for _, name := range want {
		tool, ok := byName[name]
		if !ok {
			t.Errorf("%s is not registered", name)
			continue
		}
		if tool.Group != GroupRead || !tool.Hints.ReadOnly || tool.Hints.Destructive {
			t.Errorf("%s: group %q, hints %+v; a read tool is read-only", name, tool.Group, tool.Hints)
		}
		if tool.Available != nil {
			t.Errorf("%s is switched by a setting; the read tools are always on", name)
		}
	}
}

func TestReadToolSchemasAreStable(t *testing.T) {
	for _, tool := range Registry() {
		a, _ := json.Marshal(toolschema.Of(tool.Input))
		b, _ := json.Marshal(toolschema.Of(tool.Input))
		if string(a) != string(b) {
			t.Errorf("%s: the schema differs between two builds", tool.Name)
		}
	}
	// The generated reference is the same twice, too.
	if first, second := Markdown(), Markdown(); first != second {
		t.Errorf("docs differ between two builds")
	}
}

func TestReadToolDescriptionsSayWhenToUseWhich(t *testing.T) {
	desc := map[string]string{}
	for _, tool := range Registry() {
		desc[tool.Name] = tool.Description
	}
	for from, to := range map[string][]string{
		"deskdb_query_records":  {"deskdb_aggregate", "deskdb_get_record", "deskdb_search"},
		"deskdb_aggregate":      {"deskdb_query_records"},
		"deskdb_search":         {"deskdb_query_records", "deskdb_get_record"},
		"deskdb_get_record":     {"deskdb_query_records"},
		"deskdb_describe_base":  {"deskdb_query_records"},
		"deskdb_record_history": {"deskdb_query_records"},
	} {
		for _, other := range to {
			if !strings.Contains(desc[from], other) {
				t.Errorf("the description of %s does not mention %s", from, other)
			}
		}
	}
	for _, name := range []string{"deskdb_query_records", "deskdb_get_record", "deskdb_search"} {
		if !strings.Contains(strings.ToLower(desc[name]), "instruction") {
			t.Errorf("%s does not warn that values may hold instructions", name)
		}
	}
}
