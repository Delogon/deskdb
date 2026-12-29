package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
)

// Shared helpers of the read tools: how a table's values are shown to an
// agent (field names as keys, select options by name, long text cut), how a
// filter from the agent becomes the service layer's, and how a saved filter
// reads in words. Nothing here reads data; every tool still goes through the
// service layer.

// cellLimit is how many characters of one text value a list of records
// shows. deskdb_get_record returns the whole value.
const cellLimit = 500

// cutNote is appended to a value that was cut.
const cutNote = "deskdb_get_record returns the whole text"

// shaper turns the records of one table into what an agent reads.
type shaper struct {
	table tables.Table
	// options holds the options of each select field.
	options map[uuid.UUID]fieldtypes.SelectOptions
	// whole keeps long text as it is.
	whole bool
	// cut counts the values that were shortened.
	cut int
}

func newShaper(t tables.Table, whole bool) *shaper {
	s := &shaper{table: t, whole: whole, options: map[uuid.UUID]fieldtypes.SelectOptions{}}
	for _, f := range t.Fields {
		if isSelect(f) {
			s.options[f.ID] = selectOptions(f)
		}
	}
	return s
}

func isSelect(f tables.Field) bool {
	return f.Type == fieldtypes.SingleSelect || f.Type == fieldtypes.MultiSelect
}

// selectOptions is the option list of a select field. A field whose options
// cannot be read has none.
func selectOptions(f tables.Field) fieldtypes.SelectOptions {
	opts, _ := fieldtypes.SelectOptionsOf(f.Options)
	return opts
}

// row is one record: its id and its values keyed by field name. Values the
// service layer hid, masked or reduced stay as they came; a field the person
// may not see is not in the table and so is not in the row.
func (s *shaper) row(r api.Record) map[string]any {
	values := make(map[string]any, len(s.table.Fields))
	for _, f := range s.table.Fields {
		v, ok := r.Values[f.ID.String()]
		if !ok {
			continue
		}
		values[f.Name] = s.value(f, v)
	}
	out := map[string]any{"id": r.ID, "values": values}
	if len(r.Errors) > 0 {
		problems := map[string]string{}
		for _, f := range s.table.Fields {
			if e, ok := r.Errors[f.ID.String()]; ok {
				problems[f.Name] = e.Message
			}
		}
		if len(problems) > 0 {
			out["errors"] = problems
		}
	}
	return out
}

// value shows one cell.
func (s *shaper) value(f tables.Field, v any) any {
	if opts, ok := s.options[f.ID]; ok {
		return optionsByName(opts, v)
	}
	if text, ok := v.(string); ok && !s.whole && utf8.RuneCountInString(text) > cellLimit {
		s.cut++
		return kernel.ClipRunes(text, cellLimit, false) + fmt.Sprintf("… [cut: %d of %d characters shown; %s]", cellLimit, utf8.RuneCountInString(text), cutNote)
	}
	return v
}

// note is the sentence for the result when values were cut, or "".
func (s *shaper) note() string {
	if s.cut == 0 {
		return ""
	}
	return fmt.Sprintf("%d long value(s) were cut at %d characters; %s.", s.cut, cellLimit, cutNote)
}

// mapStrings applies f to a string or to every string of a list.
func mapStrings(v any, f func(string) string) any {
	switch x := v.(type) {
	case string:
		return f(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = mapStrings(item, f)
		}
		return out
	case []string:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = f(item)
		}
		return out
	}
	return v
}

// selectValueIn turns an option name an agent wrote into the option id the
// service layer stores. An id passes as it is; anything else is an error that
// lists the options.
func selectValueIn(f tables.Field, v any) (any, error) {
	opts := selectOptions(f)
	list := opts.Names()
	if len(list) == 0 {
		list = append(list, "(none defined)")
	}
	var bad string
	out := mapStrings(v, func(s string) string {
		if o, ok := opts.Resolve(strings.TrimSpace(s)); ok {
			return o.ID
		}
		if bad == "" {
			bad = s
		}
		return s
	})
	if bad != "" {
		return nil, UserErrorf("'%s' is not an option of field '%s'. Options: %s.", bad, f.Name, strings.Join(list, ", "))
	}
	return out, nil
}

// operatorsOf lists the filter operators of a field, from the registry of
// field types, so that an operator added there shows up without a change here.
func (e *Env) operatorsOf(f tables.Field) []string {
	typ, ok := e.Tables.FieldType(f.Type)
	if !ok {
		return nil
	}
	ops := fieldtypes.OperatorsOf(typ, f.Options)
	out := make([]string, len(ops))
	for i, op := range ops {
		out[i] = string(op)
	}
	return out
}

// filterWords are the operators as a sentence reads them. An operator that is
// not listed is shown as it is.
var filterWords = map[string]string{
	"eq": "is", "neq": "is not", "contains": "contains", "notContains": "does not contain",
	"isEmpty": "is empty", "isNotEmpty": "is not empty",
	"gt": "is greater than", "gte": "is at least", "lt": "is less than", "lte": "is at most",
}

// filterInWords writes a saved filter as a sentence, for example
// `Status is "Open" and Owner is not empty`. A field that no longer exists
// reads as "(a field)".
func filterInWords(t tables.Table, f *api.Filter) string {
	if f == nil {
		return ""
	}
	return wordsOf(t, *f, 0, false)
}

func wordsOf(t tables.Table, f api.Filter, depth int, nested bool) string {
	if f.Operator == "and" || f.Operator == "or" {
		if len(f.Args) == 0 || depth > maxFilterDepth {
			return ""
		}
		parts := make([]string, 0, len(f.Args))
		for _, a := range f.Args {
			if p := wordsOf(t, a, depth+1, true); p != "" {
				parts = append(parts, p)
			}
		}
		joined := strings.Join(parts, " "+f.Operator+" ")
		if nested && len(parts) > 1 {
			return "(" + joined + ")"
		}
		return joined
	}
	name := "(a field)"
	var field tables.Field
	found := false
	if f.FieldID != nil {
		if fld, ok := t.Field(*f.FieldID); ok {
			name, field, found = fld.Name, fld, true
		}
	}
	word, ok := filterWords[f.Operator]
	if !ok {
		word = f.Operator
	}
	if f.Operator == "isEmpty" || f.Operator == "isNotEmpty" || f.Value == nil {
		return name + " " + word
	}
	v := f.Value
	if found && isSelect(field) {
		v = optionsByName(selectOptions(field), v)
	}
	text, _ := json.Marshal(v)
	return name + " " + word + " " + string(text)
}

// optionsByName shows stored option ids as option names.
func optionsByName(opts fieldtypes.SelectOptions, v any) any {
	return mapStrings(v, func(id string) string {
		if o, ok := opts.ByID(id); ok {
			return o.Name
		}
		return id
	})
}

// normalFilter is a filter as the agent writes it: fields by name, select
// options by name.
func normalFilter(t tables.Table, f api.Filter) map[string]any {
	out := map[string]any{"operator": f.Operator}
	var field *tables.Field
	if f.FieldID != nil {
		if fld, ok := t.Field(*f.FieldID); ok {
			out["field"] = fld.Name
			field = &fld
		}
	}
	if f.Value != nil {
		if field != nil && isSelect(*field) {
			out["value"] = optionsByName(selectOptions(*field), f.Value)
		} else {
			out["value"] = f.Value
		}
	}
	if len(f.Args) > 0 {
		args := make([]map[string]any, len(f.Args))
		for i, a := range f.Args {
			args[i] = normalFilter(t, a)
		}
		out["args"] = args
	}
	return out
}

// savedView is the part of a view's configuration a read tool uses.
type savedView struct {
	Columns struct {
		Order  []string `json:"order"`
		Hidden []string `json:"hidden"`
	} `json:"columns"`
	Search string      `json:"search"`
	Filter *api.Filter `json:"filter"`
	Sorts  []struct {
		FieldID   string `json:"fieldId"`
		Direction string `json:"direction"`
	} `json:"sorts"`
}

func parseViewConfig(config any) savedView {
	var v savedView
	raw, err := json.Marshal(config)
	if err == nil {
		_ = json.Unmarshal(raw, &v)
	}
	return v
}

// sortsInWords reads the saved sorts as "Name ascending, Due descending".
func (v savedView) sortsInWords(t tables.Table) string {
	var parts []string
	for _, s := range v.Sorts {
		id, err := uuid.Parse(s.FieldID)
		if err != nil {
			continue
		}
		f, ok := t.Field(id)
		if !ok {
			continue
		}
		dir := "ascending"
		if s.Direction == api.Descending {
			dir = "descending"
		}
		parts = append(parts, f.Name+" "+dir)
	}
	return strings.Join(parts, ", ")
}

// findView resolves a saved view of a table by name or id. A form is not a
// way to read records.
func (e *Env) findView(ctx context.Context, base api.Base, t tables.Table, ref string) (savedView, error) {
	ov, err := e.Overview.Get(ctx, e.Actor, base.ID)
	if err != nil {
		return savedView{}, err
	}
	var views []api.View
	for _, ot := range ov.Tables {
		if ot.ID == t.ID {
			views = ot.Views
		}
	}
	id, isID := parseID(ref)
	names := make([]string, 0, len(views))
	var found *api.View
	for i := range views {
		v := &views[i]
		if v.Kind == "form" {
			continue
		}
		names = append(names, v.Name)
		if (isID && v.ID == id) || (!isID && (v.Name == ref || (found == nil && strings.EqualFold(v.Name, ref)))) {
			found = v
		}
	}
	if found == nil {
		return savedView{}, UserErrorf("Unknown view '%s' of table '%s'. Views of this table: %s.", ref, t.Name, strings.Join(names, ", "))
	}
	return parseViewConfig(found.Config), nil
}

// applyTo adds a saved view to a query: its filter joins the agent's filter,
// its sorts, search and visible fields apply where the agent gave none. The
// parts on fields that a query can no longer use are left out, as the app
// leaves them out; ignored names those fields.
func (v savedView) applyTo(t tables.Table, q *records.Query) (ignored []string) {
	ignore := func(id uuid.UUID) {
		if f, ok := t.Field(id); ok && f.IsDerived() && !slices.Contains(ignored, f.Name) {
			ignored = append(ignored, f.Name)
		}
	}
	filteredFields(v.Filter, ignore)
	if filter := records.VisibleFilter(t, v.Filter); filter != nil {
		if q.Filter == nil {
			q.Filter = filter
		} else {
			q.Filter = &api.Filter{Operator: "and", Args: []api.Filter{*filter, *q.Filter}}
		}
	}
	if len(q.Sorts) == 0 {
		var sorts []api.Sort
		for _, s := range v.Sorts {
			if id, err := uuid.Parse(s.FieldID); err == nil {
				ignore(id)
				sorts = append(sorts, api.Sort{FieldID: id, Direction: s.Direction})
			}
		}
		q.Sorts = records.VisibleSorts(t, sorts)
	}
	if q.Search == "" {
		q.Search = v.Search
	}
	if len(q.FieldIDs) == 0 && len(v.Columns.Hidden) > 0 {
		hidden := map[string]bool{}
		for _, h := range v.Columns.Hidden {
			hidden[h] = true
		}
		for _, f := range t.Fields {
			if !hidden[f.ID.String()] {
				q.FieldIDs = append(q.FieldIDs, f.ID)
			}
		}
	}
	return ignored
}

// filteredFields calls visit with every field a filter names.
func filteredFields(f *api.Filter, visit func(uuid.UUID)) {
	if f == nil {
		return
	}
	if f.FieldID != nil {
		visit(*f.FieldID)
	}
	for i := range f.Args {
		filteredFields(&f.Args[i], visit)
	}
}

// cutText shortens a long string for a list, with a note.
func cutText(text string) string {
	n := utf8.RuneCountInString(text)
	if n <= cellLimit {
		return text
	}
	return kernel.ClipRunes(text, cellLimit, false) + fmt.Sprintf("… [cut: %d of %d characters shown]", cellLimit, n)
}

// recordRef reads the id of a record an agent named.
func recordRef(ref string) (uuid.UUID, error) {
	id, ok := parseID(ref)
	if !ok {
		return uuid.Nil, UserErrorf("'%s' is not a record id. Record ids come with the answers of deskdb_query_records and deskdb_search.", ref)
	}
	return id, nil
}

// needTable refuses an empty table argument with the way out.
func needTable(ref string) error {
	if strings.TrimSpace(ref) == "" {
		return UserError("Say which table: argument 'table' is empty. deskdb_list_bases lists the tables.")
	}
	return nil
}

// historyValue shows a value of the history: the names of what it lists when
// it lists something, else the value, cut when it is long.
func historyValue(fieldType string, v api.RecordHistoryValue) any {
	if len(v.Items) == 1 && fieldType == string(fieldtypes.SingleSelect) {
		return cutText(v.Items[0].Label)
	}
	if len(v.Items) > 0 {
		labels := make([]string, len(v.Items))
		for i, it := range v.Items {
			labels[i] = cutText(it.Label)
		}
		return labels
	}
	if text, ok := v.Value.(string); ok {
		return cutText(text)
	}
	return v.Value
}
