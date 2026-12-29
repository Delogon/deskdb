package mcp

import (
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/toolschema"
)

// TestRegistrySafetyWalk holds every tool, including those that later items
// add, to the rules of docs/MCP.md "Limits and safety": hints that agree with
// the capability group, a description a model can act on, and an input
// schema that leaves a model nothing free-form to smuggle a request through.
func TestRegistrySafetyWalk(t *testing.T) {
	groups := map[Group]bool{GroupRead: true, GroupRecords: true, GroupSchema: true, GroupDelete: true}
	for _, tool := range Registry() {
		name := tool.Name
		if !groups[tool.Group] {
			t.Errorf("%s: capability group %q is not one a token can hold", name, tool.Group)
		}
		if len(tool.Description) < 80 {
			t.Errorf("%s: the description is too short to tell a model when to use the tool (%d characters, at least 80)", name, len(tool.Description))
		}
		if tool.Title == "" {
			t.Errorf("%s: no title", name)
		}
		h := tool.Hints
		switch tool.Group {
		case GroupRead:
			if !h.ReadOnly || h.Destructive {
				t.Errorf("%s: a tool of the read group must be read-only and not destructive, hints are %+v", name, h)
			}
		case GroupRecords, GroupSchema:
			if h.ReadOnly {
				t.Errorf("%s: a tool of the group %s changes data and cannot be read-only", name, tool.Group)
			}
		case GroupDelete:
			if h.ReadOnly || !h.Destructive {
				t.Errorf("%s: a tool of the delete group must be destructive, hints are %+v", name, h)
			}
		}
		if h.ReadOnly && h.Destructive {
			t.Errorf("%s: read-only and destructive", name)
		}
		for _, p := range schemaProblems("input", toolschema.Of(tool.Input)) {
			if recordValues[name+": "+p] {
				continue
			}
			t.Errorf("%s: %s", name, p)
		}
	}
}

// recordValues are the only free-form objects a tool may take: the values of
// a record, keyed by field names that only the base knows. Every key is
// checked against the table's fields when the tool runs.
var recordValues = map[string]bool{
	"deskdb_create_records: input.properties.records.items is a free-form object; name its properties":                   true,
	"deskdb_update_records: input.properties.records.items.properties.values is a free-form object; name its properties": true,
}

// schemaProblems walks a JSON Schema and names every free-form object, every
// object that allows more than it names and every property that takes a URL.
func schemaProblems(path string, node any) []string {
	var out []string
	switch v := node.(type) {
	case map[string]any:
		if typ, _ := v["type"].(string); typ == "object" {
			props, hasProps := v["properties"].(map[string]any)
			if !hasProps && v["$ref"] == nil {
				out = append(out, path+" is a free-form object; name its properties")
			}
			if ap, set := v["additionalProperties"]; set && ap != false && hasProps {
				out = append(out, path+" allows properties that are not named")
			}
			for name := range props {
				low := strings.ToLower(name)
				if strings.Contains(low, "url") || strings.Contains(low, "uri") || low == "href" || low == "link" {
					out = append(out, path+"."+name+" looks like a URL: no tool takes a URL")
				}
			}
		}
		if f, _ := v["format"].(string); f == "uri" || f == "url" || f == "iri" {
			out = append(out, path+" has the format "+f+": no tool takes a URL")
		}
		for k, child := range v {
			out = append(out, schemaProblems(path+"."+k, child)...)
		}
	case []any:
		for _, child := range v {
			out = append(out, schemaProblems(path+"[]", child)...)
		}
	}
	return out
}

// The walk itself must see what it is meant to see.
func TestSchemaWalkFindsFreeFormObjectsAndURLs(t *testing.T) {
	type bad struct {
		Anything map[string]any `json:"anything"`
		Fetch    string         `json:"fetchUrl"`
	}
	if got := schemaProblems("input", toolschema.Of(bad{})); len(got) != 2 {
		t.Errorf("want a free-form object and a URL found, got %v", got)
	}
	type fine struct {
		Name string `json:"name"`
	}
	if got := schemaProblems("input", toolschema.Of(fine{})); len(got) != 0 {
		t.Errorf("a plain input was flagged: %v", got)
	}
}
