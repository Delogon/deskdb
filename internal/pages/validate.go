package pages

import (
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// Validate checks a document against the schema of its base and returns every
// problem, in reading order of the document. No problems: the document may be
// saved.
func Validate(doc Document, schema *Schema) []Problem {
	var out []Problem
	add := func(block, path, code, format string, args ...any) {
		out = append(out, Problem{BlockID: block, Path: path, Code: code, Message: fmt.Sprintf(format, args...)})
	}
	if doc.Version != DocumentVersion {
		add("", "version", CodeVersion, "The document's version must be %d.", DocumentVersion)
	}
	raw, err := json.Marshal(doc)
	switch {
	case err != nil:
		add("", "", CodeProps, "The page is not valid JSON.")
		return out
	case len(raw) > MaxDocumentBytes:
		add("", "", CodeTooLarge, "The page is too large: at most %d KB. Split it into two pages.", MaxDocumentBytes>>10)
	}
	if nulCharacter.Match(raw) {
		add("", "", CodeInvalid, "The page holds the character U+0000, which cannot be stored. Remove it.")
	}
	if len(doc.Blocks) > MaxBlocks {
		add("", "blocks", CodeTooManyBlocks, "The page has %d blocks; at most %d fit. Split it into two pages.", len(doc.Blocks), MaxBlocks)
		return out // the overlap check below is quadratic
	}
	if len(doc.Variables) > MaxVariables {
		add("", "variables", CodeTooManyVariables, "The page has %d variables; at most %d are allowed.", len(doc.Variables), MaxVariables)
		return out
	}

	vars := make(map[string]Variable, len(doc.Variables)+len(BuiltinVariables))
	for name, typ := range BuiltinVariables {
		vars[name] = Variable{Name: name, Type: typ}
	}
	for i, v := range doc.Variables {
		path := fmt.Sprintf("variables[%d]", i)
		if !variablePattern.MatchString(v.Name) {
			add("", path+".name", CodeVarName, "The variable name %q must start with a letter and use only letters, digits and _, at most 32.", v.Name)
			continue
		}
		if _, dup := vars[v.Name]; dup {
			add("", path+".name", CodeVarName, "The variable name %q is taken. Choose another.", v.Name)
			continue
		}
		vars[v.Name] = v
		for _, p := range checkVariable(v, schema) {
			p.Path = path + "." + p.Path
			out = append(out, p)
		}
	}

	ids := make(map[string]bool, len(doc.Blocks))
	for i, b := range doc.Blocks {
		if !blockIDPattern.MatchString(b.ID) {
			add(b.ID, "id", CodeBlockID, "The block id %q must start with a letter and use only letters and digits, at most 16.", b.ID)
		} else if ids[b.ID] {
			add(b.ID, "id", CodeBlockID, "Two blocks have the id %s. Every block needs its own.", b.ID)
		}
		ids[b.ID] = true
		if b.X < 0 || b.Y < 0 || b.Y > MaxRow || b.W < 1 || b.H < 1 || b.H > MaxHeight || b.X+b.W > GridColumns {
			add(b.ID, "x", CodeGrid, "Block %s (%s) does not fit the grid: x + w must be at most %d, h between 1 and %d, y at most %d.",
				b.ID, b.Type, GridColumns, MaxHeight, MaxRow)
		} else {
			for _, other := range doc.Blocks[:i] {
				if overlaps(b, other) {
					add(b.ID, "y", CodeOverlap, "Block %s (%s) overlaps block %s. Move it, for example to y = %d.", b.ID, b.Type, other.ID, other.Y+other.H)
					break
				}
			}
		}
		out = append(out, validateBlock(b, schema, vars)...)
	}
	return out
}

func validateBlock(b Block, schema *Schema, vars map[string]Variable) []Problem {
	t, ok := TypeOf(b.Type)
	if !ok {
		return []Problem{{BlockID: b.ID, Path: "type", Code: CodeUnknownBlock,
			Message: fmt.Sprintf("Block %s has the unknown type %q.", b.ID, b.Type)}}
	}
	c := &Check{Schema: schema, Block: b, Variables: vars}
	props, err := t.Decode(b.Props)
	if err != nil {
		c.Add("", CodeProps, "its properties cannot be read: %v.", err)
		return c.problems
	}
	for _, name := range missing(t, b.Props) {
		c.Add(name, CodeProps, "it needs the property %s.", name)
	}
	WalkRefs(props, func(r Ref) {
		if code, message := schema.checkRef(r, vars); code != "" {
			c.Add(r.Path, code, "%s", message)
		}
	})
	good := len(c.problems) == 0
	if good {
		c.checkQueries(props)
	}
	if t.validate == nil {
		return c.problems
	}
	found := c.problems
	c.problems = nil
	t.validate(c, props)
	for _, p := range c.problems {
		// A field that is gone has no type to complain about.
		if good || p.Code != CodeFieldType {
			found = append(found, p)
		}
	}
	return found
}

// missing lists the required properties that raw does not have, or has as
// null or as the nil id.
func missing(t Type, raw json.RawMessage) []string {
	required, _ := t.Schema["required"].([]string)
	var given map[string]json.RawMessage
	_ = json.Unmarshal(raw, &given)
	var out []string
	for _, name := range required {
		switch string(given[name]) {
		case "", "null", `"` + uuid.Nil.String() + `"`:
			out = append(out, name)
		}
	}
	return out
}

// checkQueries compiles the filters and orders of a block as a view does. A
// condition on a variable is checked with a value of the variable's type.
func (c *Check) checkQueries(props any) {
	if c.Schema.CheckQuery == nil {
		return
	}
	check := func(path string, tableID uuid.UUID, sorts []api.Sort, filter *api.Filter) {
		t, ok := c.Schema.Tables[tableID]
		if !ok {
			return
		}
		if err := c.Schema.CheckQuery(t, sorts, filter); err != nil {
			reason, ok := kernel.Refusal(err)
			if !ok {
				reason = "It cannot be used on this table."
			}
			c.Add(path, CodeFilter, "%s", reason)
		}
	}
	sample := samples(c.Variables, c.Schema)
	WalkFilters(props, func(path string, tableID uuid.UUID, f *api.Filter) *api.Filter {
		if bound := sample.bind(c.Schema.Tables[tableID], f); bound != nil {
			check(path, tableID, nil, bound)
		}
		return f
	})
	walkSorts(props, func(path string, tableID uuid.UUID, sorts []api.Sort) { check(path, tableID, sorts, nil) })
}

// pruneFilter is the filter without the conditions that keep refuses, and
// without the groups this leaves empty; nil when nothing is left. The filter
// given is not changed.
func pruneFilter(f *api.Filter, keep func(leaf *api.Filter) bool) *api.Filter {
	if len(f.Args) == 0 {
		if !keep(f) {
			return nil
		}
		return f
	}
	out := *f
	out.Args = make([]api.Filter, 0, len(f.Args))
	for i := range f.Args {
		if arg := pruneFilter(&f.Args[i], keep); arg != nil {
			out.Args = append(out.Args, *arg)
		}
	}
	if len(out.Args) == 0 {
		return nil
	}
	return &out
}

// driftCodes are the problems that a page gets when something else in its base
// changes: what it names was removed, or is of another type now.
var driftCodes = map[string]bool{
	CodeUnknownTable: true, CodeUnknownField: true, CodeUnknownView: true, CodeUnknownAuto: true,
	CodeUnknownPage: true, CodeFieldType: true, CodeFilter: true, CodeVarDefault: true, CodeBadValue: true,
	CodeFieldRequired: true,
}

// structural reports whether the problem lies in the document itself, so that
// a template that has it is refused. The others are drift: a page can have them
// in its own base too, and says there what has to be chosen again. That
// includes a variable that no longer fits where a block uses it, because the
// type of a field changed; a variable that is declared wrongly is structural.
func structural(p Problem) bool {
	return !driftCodes[p.Code] && (p.Code != CodeVarType || p.BlockID == "")
}

// nulCharacter finds an escaped U+0000 in JSON, which PostgreSQL cannot store.
var nulCharacter = regexp.MustCompile(`(^|[^\\])(\\\\)*\\u0000`)

// checkRef returns why a reference is not good, or an empty code.
func (s *Schema) checkRef(r Ref, vars map[string]Variable) (code, message string) {
	switch r.Kind {
	case RefTable:
		if _, ok := s.Tables[*r.ID]; !ok {
			return CodeUnknownTable, r.Path + " names a table that this base does not have."
		}
	case RefField:
		t, ok := s.Tables[r.TableID]
		if !ok {
			if r.TableID == uuid.Nil {
				return CodeUnknownTable, r.Path + " names a field, but its table is not set."
			}
			return "", "" // the table's own reference reports it
		}
		if _, ok := t.Field(*r.ID); !ok {
			return CodeUnknownField, fmt.Sprintf("%s names a field that the table %q does not have.", r.Path, t.Name)
		}
	case RefView:
		if _, ok := s.Views[*r.ID]; !ok {
			return CodeUnknownView, r.Path + " names a view that this base does not have, or a personal one. Use a shared view."
		}
	case RefAutomation:
		if !s.Automations[*r.ID] {
			return CodeUnknownAuto, r.Path + " names an automation that this base does not have."
		}
	case RefPage:
		if !s.Pages[*r.ID] {
			return CodeUnknownPage, r.Path + " names a page that this base does not have."
		}
	case RefVariable:
		if _, ok := vars[r.Variable]; !ok {
			return CodeVarUndefined, fmt.Sprintf("%s uses the variable %q, which the page does not declare. Add it to variables.", r.Path, r.Variable)
		}
	}
	return "", ""
}

func checkVariable(v Variable, schema *Schema) []Problem {
	bad := func(path, code, format string, args ...any) []Problem {
		return []Problem{{Path: path, Code: code, Message: fmt.Sprintf("Variable %s: ", v.Name) + fmt.Sprintf(format, args...)}}
	}
	switch v.Type {
	case VarText, VarNumber, VarCheckbox, VarDate, VarDateRange, VarPerson:
	case VarRecord:
		if v.TableID == nil {
			return bad("tableId", CodeVarType, "a record variable needs the tableId of its table.")
		}
	case VarSelect:
		if v.TableID == nil || v.FieldID == nil {
			return bad("fieldId", CodeVarType, "a select variable needs the tableId and fieldId of its select field.")
		}
	default:
		return bad("type", CodeVarType, "%q is not a type of variable.", v.Type)
	}
	var out []Problem
	WalkRefs(&v, func(r Ref) {
		if code, message := schema.checkRef(r, nil); code != "" {
			out = append(out, bad(r.Path, code, "%s", message)...)
		}
	})
	if len(out) > 0 {
		return out
	}
	var f tables.Field
	if v.Type == VarSelect {
		f, _ = schema.Tables[*v.TableID].Field(*v.FieldID)
		if f.Type != fieldtypes.SingleSelect && f.Type != fieldtypes.MultiSelect {
			return bad("fieldId", CodeFieldType, "the field %q is not a select field.", f.Name)
		}
	}
	if code, message := checkDefault(v, f); code != "" {
		return bad("default", code, "%s", message)
	}
	return nil
}
