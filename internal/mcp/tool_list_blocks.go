package mcp

import (
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"strings"
	"sync"

	"github.com/Delogon/deskdb/internal/pages"
)

type listBlocksInput struct {
	Types []string `json:"types,omitempty" desc:"The kinds of block to describe in full, such as [\"heading\", \"view\"]. Leave out for the list of all kinds and the rules of a page."`
}

func listBlocksTool() Tool {
	return NewTool(Spec{
		Name:  "deskdb_list_blocks",
		Title: "List the blocks of pages",
		Description: "Describes what a page of a base can be built from. Without arguments it lists every kind of block with one line " +
			"on what it is for, and the rules for the grid, names, filters and variables. With 'types' it returns the properties of " +
			"those kinds as a JSON Schema and an example. Call it before deskdb_create_page or deskdb_update_page: first the list, " +
			"then the kinds you chose, all in one call. The answer is the same for every base and changes only with the DeskDB version.",
		Group: GroupRead,
		Hints: Hints{ReadOnly: true, Idempotent: true},
	}, listBlocks)
}

type blockLine struct {
	Type    string          `json:"type"`
	Summary string          `json:"summary"`
	Props   map[string]any  `json:"props,omitempty"`
	Example json.RawMessage `json:"example,omitempty"`
}

type blocksAnswer struct {
	Blocks []blockLine    `json:"blocks"`
	Defs   map[string]any `json:"$defs,omitempty"`
	Rules  []string       `json:"rules,omitempty"`
}

// pageRules is what an agent has to know besides the properties of blocks.
var pageRules = []string{
	"A page is {\"variables\": [...], \"blocks\": [...]}. A block is {\"id\", \"type\", \"x\", \"y\", \"w\", \"h\", \"props\"}; id is short and unique in the page, such as b1.",
	"Grid: 12 columns (x + w at most 12) and rows of 48 px (h 1 to 40). Blocks must not overlap. At most 40 blocks and 64 KB.",
	"Names: a property with x-ref takes an id (or, for x-ref variable, the name of a variable). Write the name instead in the property without Id: \"table\": \"Tasks\" for tableId, \"fields\": [\"Title\"] for fieldIds, " +
		"\"field\" for the fieldId of a filter or an order. x-of is the property with the table of a field, a filter or an order, or with the field of a value. Options of a select field go by name. Automations have no names here, only ids.",
	"Filter: a tree as in deskdb_query_records, such as {\"operator\": \"and\", \"args\": [{\"operator\": \"eq\", \"field\": \"Status\", \"value\": \"Open\"}]}. An order is {\"field\", \"direction\": \"asc\" or \"desc\"}.",
	"Variables: a value of one visit, declared in variables as {\"name\", \"type\"} and optionally default (a date is \"2026-01-31\", a dateRange {\"from\", \"to\"}, a select an option or a list of them). A select variable also needs table and field, a record variable table. " +
		"Some blocks set a variable, and {\"var\": \"status\"} as the value in a filter uses it. While it is unset, that condition matches everything. " +
		"me (whoever looks), today and now always exist and are not declared.",
}

// blockCatalogue is made once: the kinds of block do not change while the
// server runs.
var blockCatalogue = sync.OnceValue(func() []blockLine {
	var out []blockLine
	for _, t := range pages.Types() {
		out = append(out, blockLine{Type: t.Name, Summary: t.Summary})
	}
	return out
})

func listBlocks(_ context.Context, _ *Env, in listBlocksInput) (Result, error) {
	all := blockCatalogue()
	if len(in.Types) == 0 {
		return Object(blocksAnswer{Blocks: all, Rules: pageRules}), nil
	}
	out := blocksAnswer{Blocks: []blockLine{}, Defs: map[string]any{}}
	seen := map[string]bool{}
	for _, name := range in.Types {
		name = strings.TrimSpace(name)
		t, ok := pages.TypeOf(name)
		if !ok {
			names := make([]string, len(all))
			for i, b := range all {
				names[i] = b.Type
			}
			return Result{}, UserErrorf("There is no kind of block '%s'. Kinds: %s.", name, strings.Join(names, ", "))
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		out.Blocks = append(out.Blocks, blockLine{
			Type: t.Name, Summary: t.Summary, Props: shortSchema(t.Schema, out.Defs), Example: t.NamedExample(),
		})
	}
	return Object(out), nil
}

// shortSchema is a schema for a model to read: its definitions go to defs,
// which all kinds of the answer share, and what every object says of itself is
// left out. The schema given is not changed.
func shortSchema(schema map[string]any, defs map[string]any) map[string]any {
	own, _ := schema["$defs"].(map[string]any)
	for name, def := range own {
		if _, ok := defs[name]; !ok {
			defs[name] = shortened(def, nil)
		}
	}
	out, _ := shortened(schema, own).(map[string]any)
	return out
}

func shortened(node any, defs map[string]any) any {
	switch v := node.(type) {
	case map[string]any:
		// Where a definition is written out, a reference says the same.
		for name, def := range defs {
			if ref, ok := asReference(v, name, def); ok {
				return ref
			}
		}
		out := make(map[string]any, len(v))
		for key, child := range v {
			if key == "$defs" || key == "additionalProperties" && child == false {
				continue
			}
			out[key] = shortened(child, defs)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = shortened(child, defs)
		}
		return out
	}
	return node
}

func asReference(node map[string]any, name string, def any) (map[string]any, bool) {
	if node["type"] != "object" {
		return nil, false
	}
	bare := maps.Clone(node)
	delete(bare, "description")
	delete(bare, "x-of")
	if !reflect.DeepEqual(any(bare), def) {
		return nil, false
	}
	ref := map[string]any{"$ref": "#/$defs/" + name}
	for _, key := range []string{"description", "x-of"} {
		if v, ok := node[key]; ok {
			ref[key] = v
		}
	}
	return ref, true
}
