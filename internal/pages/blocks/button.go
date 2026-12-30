package blocks

import (
	"fmt"
	"slices"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/pages"
)

// The block type of a button and its actions.
const (
	TypeButton = "button"

	ButtonCreateRecord  = "create_record"
	ButtonUpdateRecord  = "update_record"
	ButtonOpen          = "open"
	ButtonSetVariable   = "set_variable"
	ButtonRunAutomation = "run_automation"
)

// maxButtonValues bounds the fields one button sets.
const maxButtonValues = 50

// ButtonProps are the properties of a button: a label and one action.
type ButtonProps struct {
	Label   string       `json:"label" desc:"What the button says, at most 100 characters."`
	Style   string       `json:"style,omitempty" enum:"primary,normal,danger" default:"normal" desc:"A danger button always asks before it acts."`
	Confirm string       `json:"confirm,omitempty" desc:"A question asked before the button acts, at most 500 characters."`
	TableID *uuid.UUID   `json:"tableId,omitempty" ref:"table" desc:"The table the button acts on. Who may not change its records cannot use the button."`
	Record  string       `json:"record,omitempty" ref:"variable" desc:"A record variable of that table: the selected record. Needs tableId."`
	Action  ButtonAction `json:"action" desc:"What the button does."`
}

// ButtonAction is the one thing a button does. Which settings it takes depends
// on its type.
type ButtonAction struct {
	Type string `json:"type" enum:"create_record,update_record,open,set_variable,run_automation"`
	// Values are what create_record and update_record write.
	Values []ButtonValue `json:"values,omitempty" desc:"For create_record and update_record: the fields to set, at most 50."`
	// PageID, ViewID and OpenRecord are the targets of open.
	PageID     *uuid.UUID `json:"pageId,omitempty" ref:"page" desc:"For open: the page to open."`
	ViewID     *uuid.UUID `json:"viewId,omitempty" ref:"view" desc:"For open: the view to open."`
	OpenRecord bool       `json:"openRecord,omitempty" desc:"For open: open the selected record. Needs tableId and record."`
	// Variable and Value are what set_variable sets.
	Variable string `json:"variable,omitempty" ref:"variable" desc:"For set_variable: the variable to set."`
	Value    any    `json:"value,omitempty" desc:"For set_variable: a fixed value or {\"var\": name}. Without it the variable is unset."`
	// AutomationID is what run_automation runs.
	AutomationID *uuid.UUID `json:"automationId,omitempty" ref:"automation" desc:"For run_automation: an automation with the button.pressed trigger."`
}

// ButtonValue sets one field.
type ButtonValue struct {
	FieldID uuid.UUID `json:"fieldId" ref:"field" of:"tableId"`
	Value   any       `json:"value,omitempty" of:"fieldId" desc:"A fixed value as the records API takes it, or {\"var\": name}. Without it the field is emptied."`
}

func init() {
	pages.Define(pages.Def[ButtonProps]{
		Name: TypeButton, Summary: "A button that creates or updates a record, opens something, sets a variable or runs an automation.",
		Example: ButtonProps{Label: "Show all", Style: "normal",
			Action: ButtonAction{Type: ButtonSetVariable, Variable: "status"}},
		Validate: validateButton,
	})
}

func validateButton(c *pages.Check, p ButtonProps) {
	length(c, "label", p.Label, 1, 100)
	if !slices.Contains([]string{"", "primary", "normal", "danger"}, p.Style) {
		c.Add("style", pages.CodeInvalid, "style must be primary, normal or danger.")
	}
	if utf8.RuneCountInString(p.Confirm) > 500 {
		c.Add("confirm", pages.CodeInvalid, "confirm must have at most 500 characters.")
	}
	validateButtonRecord(c, p)

	a := p.Action
	// Each setting belongs to some actions only.
	takes := func(set bool, name string, types ...string) {
		if set && !slices.Contains(types, a.Type) {
			c.Add("action."+name, pages.CodeInvalid, "action.%s does not belong to the action %q.", name, a.Type)
		}
	}
	takes(a.Values != nil, "values", ButtonCreateRecord, ButtonUpdateRecord)
	takes(a.PageID != nil, "pageId", ButtonOpen)
	takes(a.ViewID != nil, "viewId", ButtonOpen)
	takes(a.OpenRecord, "openRecord", ButtonOpen)
	takes(a.Variable != "", "variable", ButtonSetVariable)
	takes(a.Value != nil, "value", ButtonSetVariable)
	takes(a.AutomationID != nil, "automationId", ButtonRunAutomation)

	switch a.Type {
	case ButtonCreateRecord, ButtonUpdateRecord:
		if p.TableID == nil {
			c.Add("tableId", pages.CodeInvalid, "%s needs the tableId of the records it writes.", a.Type)
		}
		if a.Type == ButtonUpdateRecord {
			if p.Record == "" {
				c.Add("record", pages.CodeInvalid, "update_record needs record, the variable with the record to change.")
			}
			if len(a.Values) == 0 {
				c.Add("action.values", pages.CodeInvalid, "update_record needs at least one value to set.")
			}
		}
		validateButtonValues(c, p)
	case ButtonOpen:
		n := 0
		for _, set := range []bool{a.PageID != nil, a.ViewID != nil, a.OpenRecord} {
			if set {
				n++
			}
		}
		if n != 1 {
			c.Add("action", pages.CodeInvalid, "open needs exactly one of pageId, viewId and openRecord.")
		}
		if a.OpenRecord && (p.TableID == nil || p.Record == "") {
			c.Add("record", pages.CodeInvalid, "openRecord needs tableId and record.")
		}
	case ButtonSetVariable:
		if _, builtin := pages.BuiltinVariables[a.Variable]; builtin || a.Variable == "" {
			c.Add("action.variable", pages.CodeInvalid, "set_variable needs a variable of the page; me, today and now cannot be set.")
		}
		checkButtonVariable(c, "action.value", a.Value)
	case ButtonRunAutomation:
		if a.AutomationID == nil {
			c.Add("action.automationId", pages.CodeInvalid, "run_automation needs the automationId to run.")
		}
	default:
		c.Add("action.type", pages.CodeInvalid, "action.type must be create_record, update_record, open, set_variable or run_automation.")
	}
}

// validateButtonRecord checks that record names a record variable of the
// button's table.
func validateButtonRecord(c *pages.Check, p ButtonProps) {
	if p.Record == "" {
		return
	}
	if p.TableID == nil {
		c.Add("record", pages.CodeInvalid, "record needs tableId.")
		return
	}
	v, ok := c.Variables[p.Record]
	if !ok {
		return // the reference reports it
	}
	if v.Type != pages.VarRecord || v.TableID == nil || *v.TableID != *p.TableID {
		c.Add("record", pages.CodeVarType, "the variable %q is not a record variable of the button's table.", p.Record)
	}
}

func validateButtonValues(c *pages.Check, p ButtonProps) {
	if len(p.Action.Values) > maxButtonValues {
		c.Add("action.values", pages.CodeInvalid, "a button sets at most %d fields.", maxButtonValues)
		return
	}
	seen := map[uuid.UUID]bool{}
	for i, v := range p.Action.Values {
		path := fmt.Sprintf("action.values[%d]", i)
		if v.FieldID == uuid.Nil {
			c.Add(path+".fieldId", pages.CodeInvalid, "every value needs a fieldId.")
			continue
		}
		if seen[v.FieldID] {
			c.Add(path+".fieldId", pages.CodeInvalid, "a field is set twice.")
		}
		seen[v.FieldID] = true
		if p.TableID != nil {
			if f, ok := c.Field(*p.TableID, v.FieldID); ok && f.IsReadOnly() {
				c.Add(path+".fieldId", pages.CodeFieldType, "the field %q is filled in automatically and cannot be set.", f.Name)
			}
		}
		checkButtonVariable(c, path+".value", v.Value)
	}
}

// checkButtonVariable reports a {"var": name} value that names no variable.
func checkButtonVariable(c *pages.Check, path string, value any) {
	name, ok := pages.VarName(value)
	if !ok {
		return
	}
	if _, declared := c.Variables[name]; !declared {
		c.Add(path, pages.CodeVarUndefined, "%s uses the variable %q, which the page does not declare.", path, name)
	}
}
