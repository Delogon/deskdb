package cli

// Block-level differences between two pages (M8-P15).

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// PageChange is one difference between two states of a page. "add" means the
// second state has it and the first does not.
type PageChange struct {
	Op     string   `json:"op" enum:"add,remove,change"`
	Object string   `json:"object" enum:"name,icon,block,variable,document"`
	ID     string   `json:"id,omitempty"` // a block's id or a variable's name
	Type   string   `json:"type,omitempty"`
	Detail []string `json:"detail,omitempty"`
}

func (c PageChange) what() string {
	s := c.Object
	if c.ID != "" {
		s += " " + c.ID
	}
	if c.Type != "" {
		s += " (" + c.Type + ")"
	}
	if len(c.Detail) > 0 {
		s += ": " + strings.Join(c.Detail, "; ")
	}
	return s
}

// String is the line of "pages diff", with the signs of "schema diff".
func (c PageChange) String() string {
	return map[string]string{"add": "+", "remove": "-", "change": "~"}[c.Op] + " " + c.what()
}

// planned is the line of "pages push": what the push does.
func (c PageChange) planned() string { return c.Op + " " + c.what() }

// pageContent is what a version of a page holds.
type pageContent struct {
	Name, Icon string
	Document   json.RawMessage
}

// diffPages compares two states of a page. Blocks are matched by id and
// variables by name, so their order in the file does not matter.
func diffPages(before, after pageContent) []PageChange {
	out := []PageChange{}
	if before.Name != after.Name {
		out = append(out, PageChange{Op: "change", Object: "name", Detail: []string{fromTo(before.Name, after.Name)}})
	}
	if before.Icon != after.Icon {
		out = append(out, PageChange{Op: "change", Object: "icon", Detail: []string{fromTo(before.Icon, after.Icon)}})
	}
	a, _ := decodeAny(before.Document).(map[string]any)
	b, _ := decodeAny(after.Document).(map[string]any)
	out = append(out, diffList("variable", "name", a["variables"], b["variables"])...)
	out = append(out, diffList("block", "id", a["blocks"], b["blocks"])...)
	rest := func(doc map[string]any) map[string]any {
		doc = maps.Clone(doc)
		delete(doc, "variables")
		delete(doc, "blocks")
		return doc
	}
	if detail := diffKeys("", rest(a), rest(b)); len(detail) > 0 {
		out = append(out, PageChange{Op: "change", Object: "document", Detail: detail})
	}
	return out
}

// diffList compares blocks or variables, matched by key.
func diffList(object, key string, before, after any) []PageChange {
	index := func(v any) (map[string]map[string]any, []string) {
		list, _ := v.([]any)
		byID, order := map[string]map[string]any{}, []string{}
		for i, e := range list {
			m, _ := e.(map[string]any)
			id, _ := m[key].(string)
			if _, taken := byID[id]; id == "" || taken {
				id = fmt.Sprintf("%s#%d", id, i+1) // the server refuses it
			}
			byID[id], order = m, append(order, id)
		}
		return byID, order
	}
	a, aOrder := index(before)
	b, bOrder := index(after)
	kind := func(m map[string]any) string {
		s, _ := m["type"].(string)
		return s
	}
	var out []PageChange
	for _, id := range bOrder {
		old, ok := a[id]
		if !ok {
			out = append(out, PageChange{Op: "add", Object: object, ID: id, Type: kind(b[id])})
			continue
		}
		if detail := diffKeys("", old, b[id]); len(detail) > 0 {
			out = append(out, PageChange{Op: "change", Object: object, ID: id, Type: kind(b[id]), Detail: detail})
		}
	}
	for _, id := range aOrder {
		if _, ok := b[id]; !ok {
			out = append(out, PageChange{Op: "remove", Object: object, ID: id, Type: kind(a[id])})
		}
	}
	// The server keeps variables in their order (blocks it sorts by place).
	if object == "variable" && len(out) == 0 && !slices.Equal(aOrder, bOrder) {
		out = append(out, PageChange{Op: "change", Object: "document", Detail: []string{"the order of the variables"}})
	}
	return out
}

// diffKeys lists what differs between two objects. It goes one level into
// "props", so that a line names the property.
func diffKeys(prefix string, a, b map[string]any) []string {
	keys := slices.Collect(maps.Keys(a))
	for k := range b {
		if _, ok := a[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	var out []string
	for _, k := range keys {
		x, inA := a[k]
		y, inB := b[k]
		if inA && inB && reflect.DeepEqual(x, y) {
			continue
		}
		if prefix == "" && k == "props" {
			p, _ := x.(map[string]any)
			q, _ := y.(map[string]any)
			out = append(out, diffKeys("props.", p, q)...)
			continue
		}
		show := func(v any, ok bool) string {
			if !ok {
				return "(none)"
			}
			raw, _ := json.Marshal(v)
			return shorten(string(raw), maxCell)
		}
		out = append(out, prefix+k+" "+show(x, inA)+" -> "+show(y, inB))
	}
	return out
}

func fromTo(a, b string) string { return fmt.Sprintf("%q -> %q", a, b) }
