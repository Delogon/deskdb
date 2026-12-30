package pages

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/toolschema"
)

// A document holds ids. Agents read and write names as well: next to
// "tableId" stands "table", next to "fieldIds" "fields", and a filter or an
// order has "field". Select options go by name. This file turns one form into
// the other. It works from the tags that WalkRefs describes, so a new kind of
// block needs nothing here.

// CodeName is the code of a name that fits several things, or that does not
// fit the id next to it.
const CodeName = "name"

// maxNamesListed bounds the names that one message lists.
const maxNamesListed = 30

// Named is a thing with its name.
type Named struct {
	ID   uuid.UUID
	Name string
}

// NamedView is a shared view.
type NamedView struct {
	Named
	TableID uuid.UUID
}

// Directory holds the names of what the pages of one base may name, as one
// person sees them. It has no automations: those are named by id only.
type Directory struct {
	Tables []Named
	Views  []NamedView
	Pages  []Named
	// Table loads a table with the fields the person sees.
	Table func(id uuid.UUID) (tables.Table, bool)
}

// DraftVariable is a Variable in which names may stand for ids.
type DraftVariable struct {
	Name    string          `json:"name" desc:"A letter, then letters, digits or _. me, today and now are taken."`
	Type    string          `json:"type" enum:"text,number,checkbox,date,dateRange,select,person,record"`
	Table   string          `json:"table,omitempty" desc:"select and record: the table, by name."`
	TableID string          `json:"tableId,omitempty"`
	Field   string          `json:"field,omitempty" desc:"select: the select field, by name."`
	FieldID string          `json:"fieldId,omitempty"`
	Default json.RawMessage `json:"default,omitempty" desc:"The value when the page opens, in the form of its type."`
}

// ResolveVariables puts ids in the place of names. A name that cannot be
// resolved is a problem.
func (d *Directory) ResolveVariables(drafts []DraftVariable) ([]Variable, []Problem) {
	if len(drafts) > MaxVariables {
		// The document is refused for this. The names do not matter.
		out := make([]Variable, len(drafts))
		for i, v := range drafts {
			out[i] = Variable{Name: v.Name, Type: v.Type}
		}
		return out, nil
	}
	var out []Variable
	var problems []Problem
	for i, draft := range drafts {
		v := &nameResolver{dir: d, path: fmt.Sprintf("variables[%d].", i), subject: "Variable " + draft.Name}
		resolved := Variable{Name: draft.Name, Type: draft.Type, Default: draft.Default}
		var m map[string]any
		raw, err := json.Marshal(draft)
		if err == nil {
			err = kernel.Unmarshal(raw, &m)
		}
		if err == nil {
			walkNames(reflect.TypeFor[Variable](), m, "", nameScope{}, v)
			if raw, err = json.Marshal(m); err == nil {
				err = kernel.Unmarshal(raw, &resolved)
			}
		}
		if err != nil {
			v.add("", CodeVarType, "it cannot be read.")
		}
		out = append(out, resolved)
		problems = append(problems, v.problems...)
	}
	return out, problems
}

// ResolveBlocks gives every block an id and puts ids in the place of names. A
// name that cannot be resolved is a problem, and the nil id stands for it.
func (d *Directory) ResolveBlocks(blocks []Block) ([]Block, []Problem) {
	out := append([]Block{}, blocks...)
	if len(out) > MaxBlocks {
		return out, nil // the document is refused for this
	}
	var problems []Problem
	for i := range out {
		if out[i].ID == "" {
			out[i].ID = freeID(out)
		}
		b := &out[i]
		v := &nameResolver{dir: d, block: b.ID, path: "props.", subject: fmt.Sprintf("Block %s (%s)", b.ID, b.Type)}
		b.Props = rewriteNames(b.Type, b.Props, v)
		problems = append(problems, v.problems...)
	}
	return out, problems
}

// ApplyNamed is Apply for operations whose props may have names. Blocks that
// the operations leave alone are not looked at; touched has the ids of the
// others.
func (d *Directory) ApplyNamed(doc Document, ops []Operation) (next Document, touched map[string]bool, problems []Problem) {
	before := make(map[string]string, len(doc.Blocks))
	for _, b := range doc.Blocks {
		before[b.ID] = b.Type + string(b.Props)
	}
	touched = map[string]bool{}
	next, problems = Apply(doc, prepareNames(doc.Blocks, ops))
	for _, op := range ops {
		touched[op.BlockID] = true
	}
	var changed []Block
	var at []int
	for i, b := range next.Blocks {
		if old, ok := before[b.ID]; !ok || old != b.Type+string(b.Props) {
			changed, at = append(changed, b), append(at, i)
			touched[b.ID] = true
		}
	}
	changed, found := d.ResolveBlocks(changed)
	for i, b := range changed {
		next.Blocks[at[i]] = b
	}
	return next, touched, append(problems, found...)
}

// prepareNames gives added blocks their ids, and makes a name in a set
// operation replace the id that the block has.
func prepareNames(blocks []Block, ops []Operation) []Operation {
	blocks, ops = slices.Clone(blocks), slices.Clone(ops)
	for i := range ops {
		op := &ops[i]
		at := slices.IndexFunc(blocks, func(b Block) bool { return b.ID == op.BlockID })
		switch {
		case op.Op == OpAdd && op.Block != nil:
			b := *op.Block
			if b.ID == "" {
				b.ID = freeID(blocks)
			}
			b.Props = namesInPlace(b.Type, b.Props)
			op.Block = &b
			blocks = append(blocks, b)
		case op.Op == OpRemove && at >= 0:
			blocks = slices.Delete(blocks, at, at+1)
		case op.Op == OpSet && at >= 0:
			op.Props = namesInPlace(blocks[at].Type, op.Props)
		}
	}
	return ops
}

// namesInPlace moves the names at the top of props to the properties for the
// ids, where they replace what is there. A name next to an id stays.
func namesInPlace(blockType string, props json.RawMessage) json.RawMessage {
	t, ok := TypeOf(blockType)
	var m map[string]any
	if !ok || kernel.Unmarshal(props, &m) != nil || m == nil {
		return props
	}
	for _, p := range idProperties(t.propsType()) {
		name, given := m[p.alias]
		if _, both := m[p.key]; given && !both {
			delete(m, p.alias)
			m[p.key] = name
		}
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return props
	}
	return raw
}

// NameVariables returns the variables with names next to the ids.
func (d *Directory) NameVariables(vars []Variable) []DraftVariable {
	out := make([]DraftVariable, len(vars))
	for i, v := range vars {
		out[i] = DraftVariable{Name: v.Name, Type: v.Type, Default: v.Default}
		var m map[string]any
		raw, err := json.Marshal(v)
		if err != nil || kernel.Unmarshal(raw, &m) != nil {
			continue
		}
		walkNames(reflect.TypeFor[Variable](), m, "", nameScope{}, nameWriter{d})
		if raw, err = json.Marshal(m); err == nil {
			_ = kernel.Unmarshal(raw, &out[i])
		}
	}
	return out
}

// NameBlock returns the block with names next to the ids in its props.
func (d *Directory) NameBlock(b Block) Block {
	b.Props = rewriteNames(b.Type, b.Props, nameWriter{d})
	return b
}

// NamedExample is the example of a kind of block with made-up names in the
// place of ids, as somebody who writes names would give it.
func (t Type) NamedExample() json.RawMessage {
	raw, err := json.Marshal(t.Example)
	if err != nil {
		return json.RawMessage("{}")
	}
	return rewriteNames(t.Name, raw, exampleWriter{})
}

func (t Type) propsType() reflect.Type { return reflect.TypeOf(t.newProps()).Elem() }

// rewriteNames walks props with v. Props that cannot be read stay as they
// are, for the checks to report.
func rewriteNames(blockType string, props json.RawMessage, v nameVisitor) json.RawMessage {
	t, ok := TypeOf(blockType)
	var m map[string]any
	if !ok || kernel.Unmarshal(props, &m) != nil || m == nil {
		return props
	}
	walkNames(t.propsType(), m, "", nameScope{}, v)
	raw, err := json.Marshal(m)
	if err != nil {
		return props
	}
	return raw
}

// ---------------------------------------------------------------- the walk

// nameVisitor is what a walk does at each place. path is relative to where
// the walk began.
type nameVisitor interface {
	// id is called for a property with an id or a list of them. table is the
	// table of a field, and for a view the nearest table.
	id(m map[string]any, p idProperty, table uuid.UUID, path string)
	// option is called for a value of a select field.
	option(m map[string]any, key string, f tables.Field, path string)
	// table loads a table, to know its fields.
	table(id uuid.UUID) (tables.Table, bool)
}

// idProperty is a property that names something by id, and the property that
// has its name.
type idProperty struct {
	key, alias string
	kind       RefKind
	many       bool
	of         string
}

var filterField = idProperty{key: "fieldId", alias: "field", kind: RefField}

// unknownID stands in a scope for a table that is named but not known.
var unknownID = uuid.Max

// nameScope has the ids of the structs around a place, by property.
type nameScope struct {
	ids  map[string]uuid.UUID
	near uuid.UUID // the nearest table
	// fields are the fields that a property names, for the values of them.
	fields map[string]tables.Field
}

// idProperties lists the id properties of a struct, tables first, because the
// names of fields and views depend on them.
func idProperties(t reflect.Type) []idProperty {
	own := toolschema.PropertyNames(reflect.Zero(t).Interface())
	var first, rest []idProperty
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		kind := RefKind(sf.Tag.Get("ref"))
		key, _, ok := toolschema.JSONName(sf)
		if !ok || kind == "" || kind == RefVariable {
			continue
		}
		p := idProperty{key: key, kind: kind, of: sf.Tag.Get("of"), many: sf.Type.Kind() == reflect.Slice}
		p.alias = nameProperty(key, p.many, own)
		if kind == RefTable {
			first = append(first, p)
		} else {
			rest = append(rest, p)
		}
	}
	return append(first, rest...)
}

// nameProperty is the property for the name of what key identifies: table for
// tableId, fields for fieldIds. Where that is taken or key does not end in Id,
// it is key with Name or Names.
func nameProperty(key string, many bool, own []string) string {
	suffix, plural, long := "Id", "", "Name"
	if many {
		suffix, plural, long = "Ids", "s", "Names"
	}
	if short, ok := strings.CutSuffix(key, suffix); ok && short != "" && !slices.Contains(own, short+plural) {
		return short + plural
	}
	return key + long
}

func walkNames(t reflect.Type, m map[string]any, path string, scope nameScope, v nameVisitor) {
	inner := nameScope{ids: map[string]uuid.UUID{}, near: scope.near, fields: map[string]tables.Field{}}
	for k, id := range scope.ids {
		inner.ids[k] = id
	}
	for k, f := range scope.fields {
		inner.fields[k] = f
	}
	for _, p := range idProperties(t) {
		table := inner.ids[p.of]
		if p.kind == RefView {
			table = inner.near
		}
		v.id(m, p, table, path+p.key)
		if p.many {
			continue
		}
		id, given := idIn(m[p.key])
		switch {
		case !given:
			delete(inner.fields, p.key)
		case p.kind == RefTable:
			inner.ids[p.key], inner.near = id, id
		case p.kind == RefField:
			if tbl, ok := v.table(table); ok {
				inner.fields[p.key], _ = tbl.Field(id)
			}
		}
	}
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		key, _, ok := toolschema.JSONName(sf)
		if !ok || m[key] == nil || sf.Tag.Get("ref") != "" {
			continue
		}
		of := sf.Tag.Get("of")
		if f, ok := inner.fields[of]; ok && of != "" {
			v.option(m, key, f, path+key)
			continue
		}
		walkNamesIn(sf.Type, m[key], path+key, inner.ids[of], inner, v)
	}
}

// walkNamesIn looks into a value for structs, filters and orders.
func walkNamesIn(t reflect.Type, value any, path string, table uuid.UUID, scope nameScope, v nameVisitor) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() == reflect.Slice {
		list, _ := value.([]any)
		for i, item := range list {
			walkNamesIn(t.Elem(), item, fmt.Sprintf("%s[%d]", path, i), table, scope, v)
		}
		return
	}
	m, ok := value.(map[string]any)
	if !ok || t.Kind() != reflect.Struct {
		return
	}
	switch t {
	case filterType:
		walkFilterNames(m, path, table, v)
	case sortType:
		v.id(m, filterField, table, path+".fieldId")
	default:
		walkNames(t, m, path+".", scope, v)
	}
}

func walkFilterNames(m map[string]any, path string, table uuid.UUID, v nameVisitor) {
	v.id(m, filterField, table, path+".fieldId")
	if id, ok := idIn(m["fieldId"]); ok && m["value"] != nil {
		if t, ok := v.table(table); ok {
			if f, ok := t.Field(id); ok {
				v.option(m, "value", f, path+".value")
			}
		}
	}
	args, _ := m["args"].([]any)
	for i, arg := range args {
		if sub, ok := arg.(map[string]any); ok {
			walkFilterNames(sub, fmt.Sprintf("%s.args[%d]", path, i), table, v)
		}
	}
}

// idIn reads an id. The nil id stands for a name that is not known.
func idIn(value any) (uuid.UUID, bool) {
	text, _ := value.(string)
	id, err := uuid.Parse(text)
	if err != nil {
		return uuid.Nil, false
	}
	if id == uuid.Nil {
		return unknownID, true
	}
	return id, true
}

// isSelect reports whether the values of a field are options.
func isSelect(f tables.Field) bool {
	return f.Type == fieldtypes.SingleSelect || f.Type == fieldtypes.MultiSelect
}

// mapOptions replaces the options in a value: one, or a list of them.
func mapOptions(value any, fn func(string) string) any {
	switch x := value.(type) {
	case string:
		if x == "" {
			return x
		}
		return fn(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = mapOptions(item, fn)
		}
		return out
	}
	return value // {"var": name}, or nothing an option can be
}

// ---------------------------------------------------------------- names to ids

// nameResolver puts ids in the place of names.
type nameResolver struct {
	dir                  *Directory
	block, path, subject string
	problems             []Problem
}

func (r *nameResolver) table(id uuid.UUID) (tables.Table, bool) { return r.dir.load(id) }

func (r *nameResolver) add(path, code, format string, args ...any) {
	r.problems = append(r.problems, Problem{BlockID: r.block, Path: r.path + path, Code: code,
		Message: r.subject + ": " + fmt.Sprintf(format, args...)})
}

func (r *nameResolver) id(m map[string]any, p idProperty, table uuid.UUID, path string) {
	given, alias := m[p.key], m[p.alias]
	delete(m, p.alias)
	if given == nil {
		if alias == nil {
			return
		}
		given, alias = alias, nil
	}
	if !p.many {
		m[p.key] = r.one(p, given, alias, table, path)
		return
	}
	list, ok := given.([]any)
	if !ok {
		m[p.key] = given // not a list, which reading the props reports
		return
	}
	names, _ := alias.([]any)
	if alias != nil && len(names) != len(list) {
		r.add(path, CodeName, "%s and %s differ. Give only one of them.", p.key, p.alias)
		names = nil
	}
	out := make([]any, len(list))
	for i, item := range list {
		var name any
		if names != nil {
			name = names[i]
		}
		out[i] = r.one(p, item, name, table, fmt.Sprintf("%s[%d]", path, i))
	}
	m[p.key] = out
}

// one resolves an id or a name. alias is the name given next to an id, which
// must be its name.
func (r *nameResolver) one(p idProperty, given, alias any, table uuid.UUID, path string) any {
	text, ok := given.(string)
	if !ok {
		return given
	}
	id, err := uuid.Parse(strings.TrimSpace(text))
	if err != nil {
		if id, ok = r.find(p.kind, strings.TrimSpace(text), table, path); !ok {
			return uuid.Nil.String()
		}
	}
	if name, ok := alias.(string); ok {
		if is, known := r.dir.nameOf(p.kind, id, table); known && !strings.EqualFold(is, strings.TrimSpace(name)) && name != text {
			r.add(path, CodeName, "%s is the %s %q, but %s says %q. Give only one of them.", p.key, p.kind, is, p.alias, name)
		}
	}
	return id.String()
}

// unknownCodes are the codes of a name that nothing has.
var unknownCodes = map[RefKind]string{
	RefTable: CodeUnknownTable, RefField: CodeUnknownField, RefView: CodeUnknownView,
	RefAutomation: CodeUnknownAuto, RefPage: CodeUnknownPage,
}

// find looks a name up: exactly as written, else without regard to case.
func (r *nameResolver) find(kind RefKind, name string, table uuid.UUID, path string) (uuid.UUID, bool) {
	unknown := unknownCodes[kind]
	var where string
	var all []Named
	switch kind {
	case RefAutomation:
		r.add(path, unknown, "%s must be the id of an automation. Automations cannot be given by name.", path)
		return uuid.Nil, false
	case RefField:
		if table == uuid.Nil {
			r.add(path, unknown, "%s names the field %q, but its table is not given.", path, name)
			return uuid.Nil, false
		}
		t, ok := r.dir.load(table)
		if !ok {
			return uuid.Nil, false // the table is reported
		}
		for _, f := range t.Fields {
			all = append(all, Named{f.ID, f.Name})
		}
		where = fmt.Sprintf("the table %q", t.Name)
	default:
		all, where = r.dir.things(kind), "this base"
	}
	if kind == RefView && table != uuid.Nil {
		// A view of the table that the block is about comes first.
		var near []Named
		for _, v := range r.dir.Views {
			if v.TableID == table {
				near = append(near, v.Named)
			}
		}
		if found := matches(near, name); len(found) == 1 {
			return found[0].ID, true
		}
	}
	found := matches(all, name)
	switch len(found) {
	case 1:
		return found[0].ID, true
	case 0:
		r.add(path, unknown, "%s names the %s %q, which %s does not have. It has: %s.", path, kind, name, where, r.dir.list(kind, all, false))
	default:
		r.add(path, CodeName, "%s names the %s %q, and there are several. Give the id: %s.", path, kind, name, r.dir.list(kind, found, true))
	}
	return uuid.Nil, false
}

func matches(all []Named, name string) []Named {
	var exact, folded []Named
	for _, n := range all {
		if n.Name == name {
			exact = append(exact, n)
		} else if strings.EqualFold(n.Name, name) {
			folded = append(folded, n)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return folded
}

func (r *nameResolver) option(m map[string]any, key string, f tables.Field, path string) {
	if !isSelect(f) {
		return
	}
	options, err := fieldtypes.SelectOptionsOf(f.Options)
	if err != nil {
		return
	}
	m[key] = mapOptions(m[key], func(name string) string {
		o, ok := options.Resolve(strings.TrimSpace(name))
		if !ok {
			names := options.Names()
			more := ""
			if len(names) > maxNamesListed {
				names, more = names[:maxNamesListed], ", …"
			}
			r.add(path, CodeFilter, "%q is not an option of the field %q. Its options: %s%s.", name, f.Name, strings.Join(names, ", "), more)
			return name
		}
		return o.ID
	})
}

// ---------------------------------------------------------------- the directory

func (d *Directory) load(id uuid.UUID) (tables.Table, bool) {
	if id == uuid.Nil || id == unknownID {
		return tables.Table{}, false
	}
	return d.Table(id)
}

// things lists the tables, the views or the pages.
func (d *Directory) things(kind RefKind) []Named {
	switch kind {
	case RefTable:
		return d.Tables
	case RefPage:
		return d.Pages
	case RefView:
		out := make([]Named, len(d.Views))
		for i, v := range d.Views {
			out[i] = v.Named
		}
		return out
	}
	return nil
}

func (d *Directory) nameOf(kind RefKind, id, table uuid.UUID) (string, bool) {
	if kind == RefField {
		t, ok := d.load(table)
		if !ok {
			return "", false
		}
		f, ok := t.Field(id)
		return f.Name, ok
	}
	for _, n := range d.things(kind) {
		if n.ID == id {
			return n.Name, true
		}
	}
	return "", false
}

// list writes names for a message, views with their table.
func (d *Directory) list(kind RefKind, all []Named, ids bool) string {
	if len(all) == 0 {
		return "none"
	}
	var out []string
	for _, n := range all {
		if len(out) == maxNamesListed {
			out = append(out, "…")
			break
		}
		text := n.Name
		if kind == RefView {
			at := slices.IndexFunc(d.Views, func(v NamedView) bool { return v.ID == n.ID })
			if table, ok := d.nameOf(RefTable, d.Views[at].TableID, uuid.Nil); ok {
				text += " of " + table
			}
		}
		if ids {
			text += " (" + n.ID.String() + ")"
		}
		out = append(out, text)
	}
	return strings.Join(out, ", ")
}

// ---------------------------------------------------------------- ids to names

// nameWriter puts names next to ids. What it does not know has none.
type nameWriter struct{ dir *Directory }

func (w nameWriter) table(id uuid.UUID) (tables.Table, bool) { return w.dir.load(id) }

func (w nameWriter) id(m map[string]any, p idProperty, table uuid.UUID, _ string) {
	nameOf := func(value any) any {
		if id, ok := idIn(value); ok {
			if name, ok := w.dir.nameOf(p.kind, id, table); ok {
				return name
			}
		}
		return nil
	}
	nameless := uuid.Nil.String() // a name that was not resolved; a problem says so
	if !p.many {
		if m[p.key] == nameless {
			delete(m, p.key)
		} else if name := nameOf(m[p.key]); name != nil {
			m[p.alias] = name
		}
		return
	}
	list, _ := m[p.key].([]any)
	names := make([]any, len(list))
	some := false
	for i, item := range list {
		if item == nameless {
			list[i] = nil
			continue
		}
		names[i] = nameOf(item)
		some = some || names[i] != nil
	}
	if some {
		m[p.alias] = names
	}
}

func (w nameWriter) option(m map[string]any, key string, f tables.Field, _ string) {
	if !isSelect(f) {
		return
	}
	options, _ := fieldtypes.SelectOptionsOf(f.Options)
	m[key] = mapOptions(m[key], func(id string) string {
		if o, ok := options.ByID(id); ok {
			return o.Name
		}
		return id
	})
}

// exampleWriter puts made-up names in the place of the ids of an example.
type exampleWriter struct{}

func (exampleWriter) table(uuid.UUID) (tables.Table, bool)                { return tables.Table{}, false }
func (exampleWriter) option(map[string]any, string, tables.Field, string) {}

func (exampleWriter) id(m map[string]any, p idProperty, _ uuid.UUID, _ string) {
	if p.kind == RefAutomation || m[p.key] == nil {
		return
	}
	name := func(value any) any {
		id, ok := idIn(value)
		if !ok {
			return value
		}
		kind := string(p.kind)
		return fmt.Sprintf("%s %d", strings.ToUpper(kind[:1])+kind[1:], id[len(id)-1])
	}
	if list, ok := m[p.key].([]any); ok {
		names := make([]any, len(list))
		for i, item := range list {
			names[i] = name(item)
		}
		m[p.alias] = names
	} else {
		m[p.alias] = name(m[p.key])
	}
	delete(m, p.key)
}
