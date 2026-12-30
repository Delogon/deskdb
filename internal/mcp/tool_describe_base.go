package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
)

type describeBaseInput struct {
	Base   string   `json:"base,omitempty" desc:"Name or id of the base. May be left out when the token reaches exactly one base."`
	Tables []string `json:"tables,omitempty" desc:"Only these tables (names or ids). Leave out for every table of the base."`
	Detail string   `json:"detail,omitempty" enum:"concise,full" default:"concise" desc:"concise: field names and types. full: also ids, descriptions, select options, formulas, link targets, views with their filters, and the filter operators of each field type."`
}

type fieldLine struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	LinksTo     string `json:"linksTo,omitempty"`
	ID          string `json:"id,omitempty"`
	Description string `json:"description,omitempty"`
	Primary     bool   `json:"primary,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Unique      bool   `json:"unique,omitempty"`
	ReadOnly    bool   `json:"readOnly,omitempty"`
	// Personal marks personal data; PersonalAccess says how this token gets
	// it: clear, pseudonym, masked or hidden.
	Personal       bool   `json:"personal,omitempty"`
	PersonalAccess string `json:"personalAccess,omitempty"`
	// Choices are the names of the options of a select field.
	Choices []string `json:"choices,omitempty"`
	// Formula is the expression of a formula field, with field names.
	Formula string `json:"formula,omitempty"`
	// Reads says what a lookup or rollup shows: the field of the linked table.
	Reads   string          `json:"reads,omitempty"`
	Options json.RawMessage `json:"options,omitempty"`
	// Operators is set only where the type does not say it: a formula's
	// operators follow its result type.
	Operators []string `json:"filterOperators,omitempty"`
	// Hierarchy marks a link field that holds the parent of a record: a tree
	// (deskdb_traverse mode subtree or ancestors walks it).
	Hierarchy bool `json:"hierarchy,omitempty"`
}

type viewLine struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	ID       string `json:"id,omitempty"`
	Personal bool   `json:"personal,omitempty"`
	Filter   string `json:"filter,omitempty"`
	Sorts    string `json:"sorts,omitempty"`
	Search   string `json:"search,omitempty"`
}

type tableDescription struct {
	Table string `json:"table"`
	ID    string `json:"id,omitempty"`
	// Storage is standard, time_series or summary (M7-D18).
	Storage string `json:"storage"`
	// Size is left out for a small table; otherwise "large, about 80
	// million records". Counts says which kind of count to expect.
	Size   string `json:"size,omitempty"`
	Counts string `json:"counts,omitempty"`
	// TimeSeries is set for a time series and for a summary table.
	TimeSeries *timeSeriesLine `json:"timeSeries,omitempty"`
	// SummaryOf names the table a summary table is computed from.
	SummaryOf string `json:"summaryOf,omitempty"`
	// Health is "2 findings" when the table health has any: the details are
	// in the app.
	Health string `json:"health,omitempty"`
	// SearchableByMeaning names the fields deskdb_search finds by meaning
	// (mode meaning or hybrid): ready vectors, readable in full by the token.
	SearchableByMeaning []string    `json:"searchableByMeaning,omitempty"`
	Fields              []fieldLine `json:"fields"`
	Views               []viewLine  `json:"views,omitempty"`
}

type baseDescription struct {
	Base      string `json:"base"`
	ID        string `json:"id,omitempty"`
	Workspace string `json:"workspace"`
	// FilterOperators lists, for each field type in this answer, the
	// operators that work in a filter. It comes from the registry of field
	// types.
	FilterOperators map[string][]string `json:"filterOperators,omitempty"`
	Tables          []tableDescription  `json:"tables"`
	// Suggestions are the open suggestions the token's owner can act on
	// (M8-P20), at most maxSuggestions; MoreSuggestions counts the rest.
	Suggestions     []suggestionLine `json:"suggestions,omitempty"`
	MoreSuggestions int              `json:"moreSuggestions,omitempty"`
}

func describeBaseTool() Tool {
	return NewTool(Spec{
		Name:  "deskdb_describe_base",
		Title: "Describe a base",
		Description: "Shows how a base is built: its tables, and for each table its fields with their types, the tables " +
			"that link fields point to, and the views. Read this before querying a table, so that the field names in " +
			"your filters are right. Use detail 'full' when you need field ids, descriptions, select options, formulas, " +
			"the saved filters of views, or the filter operators that work for each field type. Pass 'tables' to look at " +
			"a few tables of a large base. For each table it says how the records are stored (standard, time_series or summary), " +
			"for a large table its size and which kind of count to expect, for a time series its time field and series fields, " +
			"which link fields are hierarchies (a tree: use deskdb_traverse), for a summary table how far it is computed (currentUpTo and its state), which fields deskdb_search finds by meaning (searchableByMeaning), and how many table health findings there are. Under suggestions it lists changes DeskDB proposes, to offer to the user. " +
			"To see the data itself use deskdb_query_records, not this tool.",
		Group: GroupRead,
		Hints: Hints{ReadOnly: true, Idempotent: true},
	}, describeBase)
}

func describeBase(ctx context.Context, env *Env, in describeBaseInput) (Result, error) {
	full := false
	switch in.Detail {
	case "", "concise":
	case "full":
		full = true
	default:
		return Result{}, UserErrorf("Unknown detail '%s'. Use 'concise' or 'full'.", in.Detail)
	}
	base, workspace, err := env.findBase(ctx, in.Base)
	if err != nil {
		return Result{}, err
	}
	list, err := env.Tables.List(ctx, env.Actor, base.ID)
	if err != nil {
		return Result{}, err
	}
	names := map[uuid.UUID]string{}
	for _, t := range list {
		names[t.ID] = t.Name
	}
	wanted := list
	if len(in.Tables) > 0 {
		wanted = wanted[:0:0]
		for _, ref := range in.Tables {
			t, err := env.findTable(ctx, base, ref)
			if err != nil {
				return Result{}, err
			}
			wanted = append(wanted, api.TableSummary{ID: t.ID, Name: t.Name})
		}
	}
	viewsOf := map[uuid.UUID][]api.View{}
	ov, err := env.Overview.Get(ctx, env.Actor, base.ID)
	if err != nil {
		return Result{}, err
	}
	for _, t := range ov.Tables {
		viewsOf[t.ID] = t.Views
	}

	out := baseDescription{Base: base.Name, Workspace: workspace, Tables: make([]tableDescription, 0, len(wanted))}
	if full {
		out.ID = base.ID.String()
	}
	loaded := map[uuid.UUID]tables.Table{}
	tableHealth := env.healthOf(ctx, base.ID) // M7-D18
	health := healthLines(tableHealth)
	meaning := env.meaningFields(ctx, base.ID)
	var tally personalTally
	var shapeNotes []string
	used := map[fieldtypes.ID]bool{}
	for _, s := range wanted {
		t, err := env.Tables.Get(ctx, env.Actor, s.ID, authz.ActionRead)
		if err != nil {
			return Result{}, err
		}
		loaded[t.ID] = t
	}
	for _, s := range wanted {
		t := loaded[s.ID]
		d := tableDescription{Table: t.Name, Fields: make([]fieldLine, 0, len(t.Fields))}
		if full {
			d.ID = t.ID.String()
		}
		env.describeShape(ctx, &d, t, names, full, health, &shapeNotes) // M7-D18
		d.SearchableByMeaning = meaningNames(t, meaning[t.ID])
		for _, f := range t.Fields {
			used[f.Type] = true
			line := env.fieldLine(ctx, t, f, names, loaded, full)
			d.Fields = append(d.Fields, line)
		}
		d.Fields = append(d.Fields, env.hiddenPersonalLines(ctx, t)...)
		tally.add(t, nil)
		for _, v := range viewsOf[t.ID] {
			line := viewLine{Name: v.Name, Kind: v.Kind}
			if full {
				line.ID = v.ID.String()
				line.Personal = v.Personal
				cfg := parseViewConfig(v.Config)
				line.Filter = filterInWords(t, cfg.Filter)
				line.Sorts = cfg.sortsInWords(t)
				line.Search = cfg.Search
			}
			d.Views = append(d.Views, line)
		}
		out.Tables = append(out.Tables, d)
	}
	if full {
		out.FilterOperators = map[string][]string{}
		for id := range used {
			if id == fieldtypes.Formula {
				continue
			}
			if typ, ok := env.Tables.FieldType(id); ok {
				ops := make([]string, len(typ.Operators()))
				for i, op := range typ.Operators() {
					ops[i] = string(op)
				}
				out.FilterOperators[string(id)] = ops
			}
		}
	}
	shown := make(map[uuid.UUID]bool, len(wanted))
	for _, s := range wanted {
		shown[s.ID] = true
	}
	out.Suggestions, out.MoreSuggestions = suggestionLines(tableHealth, shown) // M8-P20
	res := Object(out)
	if !full {
		res.hint = "Use detail 'full' for field ids, select options, formulas, view filters and the filter operators of each field type."
	}
	res.hint = withNote(res.hint, tally.note())
	res.hint = withNote(res.hint, strings.Join(shapeNotes, " ")) // M7-D18
	if len(out.Suggestions) > 0 {
		res.hint = withNote(res.hint, suggestionsNote)
	}
	res = sqlDescribe(ctx, env, base, res) // M6-A15
	return res, nil
}

// formulaRef is a field reference inside a stored formula.
var formulaRef = regexp.MustCompile(`\{([0-9a-fA-F-]{36})\}`)

func (e *Env) fieldLine(ctx context.Context, t tables.Table, f tables.Field, tableNames map[uuid.UUID]string, loaded map[uuid.UUID]tables.Table, full bool) fieldLine {
	line := fieldLine{Name: f.Name, Type: string(f.Type)}
	markPersonal(&line, t, f)
	if f.Type == fieldtypes.Link {
		var o struct {
			Target uuid.UUID `json:"targetTableId"`
		}
		if json.Unmarshal(f.Options, &o) == nil {
			line.LinksTo = tableNames[o.Target]
		}
		line.Hierarchy = fieldtypes.IsHierarchy(f.Options) // M7-D18
	}
	if target, ok := referenceTarget(f); ok { // M7-D18: a reference points at a record of another table
		line.LinksTo = tableNames[target]
	}
	if !full {
		return line
	}
	line.ID = f.ID.String()
	line.Description = f.Description
	line.Primary, line.Required, line.Unique = f.IsPrimary, f.Required, f.Unique
	if typ, ok := e.Tables.FieldType(f.Type); ok {
		line.ReadOnly = typ.ReadOnly() || !t.Access.FieldWritable(f.ID)
	}
	switch f.Type {
	case fieldtypes.SingleSelect, fieldtypes.MultiSelect:
		line.Choices = append(line.Choices, selectOptions(f).Names()...)
	case fieldtypes.Formula:
		var o fieldtypes.FormulaOptions
		if json.Unmarshal(f.Options, &o) == nil && f.NotPersonal && !t.Access.SeesPersonal() {
			// An excepted formula over personal data: its result is shown,
			// its logic is not, as in the REST API.
			line.Options = formulaOptions(o)
		} else if json.Unmarshal(f.Options, &o) == nil {
			line.Formula = formulaRef.ReplaceAllStringFunc(o.Formula, func(m string) string {
				id, err := uuid.Parse(m[1 : len(m)-1])
				if err != nil {
					return m
				}
				if fld, ok := t.Field(id); ok {
					return "{" + fld.Name + "}"
				}
				return "{a field you cannot see}"
			})
			line.Options = formulaOptions(o)
		}
		line.Operators = e.operatorsOf(f)
	case fieldtypes.Lookup, fieldtypes.Rollup:
		line.Reads = e.readsOf(ctx, t, f, loaded)
		line.Options = nil
	default:
		if len(f.Options) > 0 && strings.TrimSpace(string(f.Options)) != "null" && string(f.Options) != "{}" && f.Type != fieldtypes.Link {
			line.Options = f.Options
		}
	}
	return line
}

// formulaOptions is what a formula's options tell an agent besides its text.
func formulaOptions(o fieldtypes.FormulaOptions) json.RawMessage {
	out := map[string]any{"resultType": o.ResultType}
	if o.Derived {
		out["derived"] = true
		out["note"] = notQueryable
	}
	return mustJSON(out)
}

// notQueryable says what an agent cannot do with a derived formula.
const notQueryable = "calculated from linked records: it cannot be sorted, filtered, grouped or aggregated"

// readsOf says what a lookup or rollup shows, as "Members.Salary (sum)".
func (e *Env) readsOf(ctx context.Context, t tables.Table, f tables.Field, loaded map[uuid.UUID]tables.Table) string {
	var o struct {
		LinkFieldID   uuid.UUID `json:"linkFieldId"`
		TargetFieldID uuid.UUID `json:"targetFieldId"`
		Mode          string    `json:"mode"`
	}
	if json.Unmarshal(f.Options, &o) != nil {
		return ""
	}
	link, ok := t.Field(o.LinkFieldID)
	if !ok {
		return ""
	}
	var lo struct {
		Target uuid.UUID `json:"targetTableId"`
	}
	if json.Unmarshal(link.Options, &lo) != nil {
		return link.Name
	}
	target, ok := loaded[lo.Target]
	if !ok {
		got, err := e.Tables.Get(ctx, e.Actor, lo.Target, authz.ActionRead)
		if err != nil {
			return link.Name
		}
		target, loaded[lo.Target] = got, got
	}
	name := "(a field you cannot see)"
	if fld, ok := target.Field(o.TargetFieldID); ok {
		name = fld.Name
	}
	text := link.Name + " > " + name
	if o.Mode != "" {
		text += " (" + o.Mode + ")"
	}
	return text
}

func mustJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

// describeShape fills in what M7 adds to a table's description: its storage,
// its size and the counts to expect, the time series settings and the health
// line. A small standard table takes one extra word.
func (e *Env) describeShape(ctx context.Context, d *tableDescription, t tables.Table, names map[uuid.UUID]string,
	full bool, health map[uuid.UUID]string, notes *[]string) {
	d.Storage = string(t.Storage.Kind)
	if d.Storage == "" {
		d.Storage = string(tables.StorageStandard)
	}
	d.TimeSeries, d.SummaryOf = storageLine(t, full, names)
	if d.SummaryOf != "" {
		e.summaryLine(ctx, d.TimeSeries, t)
	}
	d.Health = health[t.ID]
	rows, class, known := e.sizeOf(ctx, t)
	if known && class != tablehealth.Small {
		d.Size = fmt.Sprintf("%s, %s", class, aboutRecords(rows))
	}
	d.Counts = countsOf(class, t)
	if class == tablehealth.Large {
		*notes = append(*notes, fmt.Sprintf("'%s' is large: filter before you page, and use deskdb_aggregate to count or total.", t.Name))
	}
	if t.IsTimeSeries() {
		*notes = append(*notes, fmt.Sprintf("'%s' is a time series, newest first: add a condition on its time field, or use deskdb_aggregate with a bucket.", t.Name))
	}
	if d.Health != "" {
		*notes = append(*notes, fmt.Sprintf("'%s' has table health findings (%s): a person sees them in the app.", t.Name, d.Health))
	}
}
