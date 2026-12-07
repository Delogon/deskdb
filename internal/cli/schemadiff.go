package cli

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

func sortStrings(s []string) { sort.Strings(s) }

// Change is one difference between a schema file and the live base. "add"
// means the base has it and the file does not; "remove" the other way round.
type Change struct {
	Op     string   `json:"op" enum:"add,remove,rename,change,reorder"`
	Object string   `json:"object" enum:"base,table,field,view"`
	Table  string   `json:"table,omitempty"`
	ID     string   `json:"id,omitempty"`
	Name   string   `json:"name,omitempty"`
	From   string   `json:"from,omitempty"`
	To     string   `json:"to,omitempty"`
	Detail []string `json:"detail,omitempty"`
}

// String is the line a person reads.
func (c Change) String() string {
	where := c.Name
	if c.Table != "" {
		where = c.Table + "." + c.Name
	}
	switch c.Op {
	case "add":
		return fmt.Sprintf("+ %s %s", c.Object, where)
	case "remove":
		return fmt.Sprintf("- %s %s", c.Object, where)
	case "rename":
		prefix := ""
		if c.Table != "" && c.Object != "table" {
			prefix = c.Table + "."
		}
		return fmt.Sprintf("~ rename %s %s%s -> %s", c.Object, prefix, c.From, c.To)
	case "reorder":
		return fmt.Sprintf("~ reorder %ss of %s", c.Object, c.Name)
	}
	return fmt.Sprintf("~ change %s %s: %s", c.Object, where, strings.Join(c.Detail, "; "))
}

// DiffSchema compares a schema file (before) with the base as it is now
// (after). Objects are matched by id, never by name, so a rename is a rename.
// Keys the client does not know are ignored.
func DiffSchema(file, live SchemaFile) []Change {
	var out []Change
	if file.Base.Name != live.Base.Name {
		out = append(out, Change{Op: "rename", Object: "base", ID: live.Base.ID, From: file.Base.Name, To: live.Base.Name, Name: live.Base.Name})
	}
	fileTables := map[string]SchemaTable{}
	for _, t := range file.Tables {
		fileTables[t.ID] = t
	}
	liveTables := map[string]SchemaTable{}
	for _, t := range live.Tables {
		liveTables[t.ID] = t
	}
	for _, t := range live.Tables {
		old, ok := fileTables[t.ID]
		if !ok {
			out = append(out, Change{Op: "add", Object: "table", ID: t.ID, Name: t.Name})
			continue
		}
		if old.Name != t.Name {
			out = append(out, Change{Op: "rename", Object: "table", ID: t.ID, Name: t.Name, From: old.Name, To: t.Name})
		}
		out = append(out, diffStorage(t.Name, t.ID, old.Storage, t.Storage)...)
		out = append(out, diffFields(t.Name, old.Fields, t.Fields)...)
		out = append(out, diffViews(t.Name, old.Views, t.Views)...)
	}
	for _, t := range file.Tables {
		if _, ok := liveTables[t.ID]; !ok {
			out = append(out, Change{Op: "remove", Object: "table", ID: t.ID, Name: t.Name})
		}
	}
	if order(file.Tables, live.Tables, func(t SchemaTable) string { return t.ID }) {
		out = append(out, Change{Op: "reorder", Object: "table", Name: live.Base.Name})
	}
	return out
}

// order reports whether the objects both lists share come in another order.
func order[T any](before, after []T, id func(T) string) bool {
	in := map[string]bool{}
	for _, b := range before {
		in[id(b)] = true
	}
	var a, b []string
	seen := map[string]bool{}
	for _, x := range after {
		if in[id(x)] {
			a = append(a, id(x))
			seen[id(x)] = true
		}
	}
	for _, x := range before {
		if seen[id(x)] {
			b = append(b, id(x))
		}
	}
	return strings.Join(a, ",") != strings.Join(b, ",")
}

func diffFields(table string, before, after []SchemaField) []Change {
	var out []Change
	old := map[string]SchemaField{}
	for _, f := range before {
		old[f.ID] = f
	}
	now := map[string]bool{}
	for _, f := range after {
		now[f.ID] = true
		o, ok := old[f.ID]
		if !ok {
			out = append(out, Change{Op: "add", Object: "field", Table: table, ID: f.ID, Name: f.Name, Detail: []string{"type " + f.Type}})
			continue
		}
		if o.Name != f.Name {
			out = append(out, Change{Op: "rename", Object: "field", Table: table, ID: f.ID, Name: f.Name, From: o.Name, To: f.Name})
		}
		var d []string
		if o.Type != f.Type {
			d = append(d, fmt.Sprintf("type %s -> %s", o.Type, f.Type))
		}
		if o.Primary != f.Primary {
			d = append(d, fmt.Sprintf("primary %t -> %t", o.Primary, f.Primary))
		}
		if o.Required != f.Required {
			d = append(d, fmt.Sprintf("required %t -> %t", o.Required, f.Required))
		}
		if o.Unique != f.Unique {
			d = append(d, fmt.Sprintf("unique %t -> %t", o.Unique, f.Unique))
		}
		if o.Hierarchy != f.Hierarchy {
			d = append(d, fmt.Sprintf("hierarchy %t -> %t", o.Hierarchy, f.Hierarchy))
		}
		if o.Embedding != f.Embedding {
			d = append(d, fmt.Sprintf("embedding %t -> %t", o.Embedding, f.Embedding))
		}
		if o.Description != f.Description {
			d = append(d, "description changed")
		}
		if !sameJSON(o.Default, f.Default) {
			d = append(d, "default changed")
		}
		if !sameJSON(o.Options, f.Options) {
			d = append(d, optionsDetail(o.Options, f.Options))
		}
		if len(d) > 0 {
			out = append(out, Change{Op: "change", Object: "field", Table: table, ID: f.ID, Name: f.Name, Detail: d})
		}
	}
	for _, f := range before {
		if !now[f.ID] {
			out = append(out, Change{Op: "remove", Object: "field", Table: table, ID: f.ID, Name: f.Name})
		}
	}
	if order(before, after, func(f SchemaField) string { return f.ID }) {
		out = append(out, Change{Op: "reorder", Object: "field", Name: table})
	}
	return out
}

func diffViews(table string, before, after []SchemaView) []Change {
	var out []Change
	old := map[string]SchemaView{}
	for _, v := range before {
		old[v.ID] = v
	}
	now := map[string]bool{}
	for _, v := range after {
		now[v.ID] = true
		o, ok := old[v.ID]
		if !ok {
			out = append(out, Change{Op: "add", Object: "view", Table: table, ID: v.ID, Name: v.Name, Detail: []string{v.Kind}})
			continue
		}
		if o.Name != v.Name {
			out = append(out, Change{Op: "rename", Object: "view", Table: table, ID: v.ID, Name: v.Name, From: o.Name, To: v.Name})
		}
		var d []string
		if o.Kind != v.Kind {
			d = append(d, fmt.Sprintf("kind %s -> %s", o.Kind, v.Kind))
		}
		if o.Locked != v.Locked {
			d = append(d, fmt.Sprintf("locked %t -> %t", o.Locked, v.Locked))
		}
		if !sameJSON(o.Config, v.Config) {
			d = append(d, "configuration changed")
		}
		if len(d) > 0 {
			out = append(out, Change{Op: "change", Object: "view", Table: table, ID: v.ID, Name: v.Name, Detail: d})
		}
	}
	for _, v := range before {
		if !now[v.ID] {
			out = append(out, Change{Op: "remove", Object: "view", Table: table, ID: v.ID, Name: v.Name})
		}
	}
	return out
}

// sameJSON compares two decoded values by their canonical JSON form, in
// which the keys of an object are sorted. nil, an empty object and an empty
// list count as nothing.
func sameJSON(a, b any) bool { return canon(a) == canon(b) }

func canon(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	var round any
	if json.Unmarshal(data, &round) != nil {
		return string(data)
	}
	switch x := round.(type) {
	case nil:
		return ""
	case map[string]any:
		if len(x) == 0 {
			return ""
		}
	case []any:
		if len(x) == 0 {
			return ""
		}
	}
	out, _ := json.Marshal(round) // maps marshal with sorted keys
	return string(out)
}

func optionsDetail(a, b any) string {
	am, aok := toMap(a)
	bm, bok := toMap(b)
	if !aok || !bok {
		return "options changed"
	}
	seen := map[string]bool{}
	var keys []string
	for k := range am {
		seen[k] = true
	}
	for k := range bm {
		seen[k] = true
	}
	for k := range seen {
		if canon(am[k]) != canon(bm[k]) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return "options changed (" + strings.Join(keys, ", ") + ")"
}

func toMap(v any) (map[string]any, bool) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, false
	}
	var m map[string]any
	if json.Unmarshal(data, &m) != nil {
		return nil, v == nil
	}
	return m, true
}

// diffStorage compares the storage keys of a table: its kind, time and
// series fields, partition width, history, dedupe, retention and the source
// of a summary.
func diffStorage(table, id string, before, after *SchemaStorage) []Change {
	b, a := SchemaStorage{Kind: "standard"}, SchemaStorage{Kind: "standard"}
	if before != nil {
		b = *before
	}
	if after != nil {
		a = *after
	}
	var d []string
	add := func(name string, x, y any) {
		if fmt.Sprint(x) != fmt.Sprint(y) {
			d = append(d, fmt.Sprintf("%s %v -> %v", name, x, y))
		}
	}
	add("storage", b.Kind, a.Kind)
	add("time field", b.TimeField, a.TimeField)
	add("series fields", strings.Join(b.SeriesFields, ","), strings.Join(a.SeriesFields, ","))
	add("partition width", b.PartitionWidth, a.PartitionWidth)
	add("history per record", b.HistoryPerRecord, a.HistoryPerRecord)
	add("dedupe", b.Dedupe, a.Dedupe)
	add("retention days", intText(b.RetentionDays), intText(a.RetentionDays))
	add("summary of", b.SummaryOf, a.SummaryOf)
	if len(d) == 0 {
		return nil
	}
	return []Change{{Op: "change", Object: "table", ID: id, Name: table, Detail: d}}
}

func intText(n *int) string {
	if n == nil {
		return "none"
	}
	return fmt.Sprint(*n)
}
