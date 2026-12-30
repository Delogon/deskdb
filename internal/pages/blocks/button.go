package blocks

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
	TableID *uuid.UUID   `json:"tableId,omitempty" ref:"table" desc:"The table the button acts on. Who may not change its records cannot use it to write."`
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
	Value   any       `json:"value,omitempty" of:"fieldId" desc:"A fixed value of the field as the records API takes it (a select field takes option ids), or {\"var\": name} of a variable that fits the field, me, today (date) or now (date and time). Without it the field is emptied."`
}

func init() {
	pages.Define(pages.Def[ButtonProps]{
		Name: TypeButton, Summary: "A button that creates or updates a record, opens something, sets a variable or runs an automation.",
		Example: ButtonProps{Label: "Show all", Style: "normal",
			Action: ButtonAction{Type: ButtonSetVariable, Variable: "status"}},
		Validate: validateButton, Values: buttonValues, Data: buttonData,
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
		checkSetValue(c, a)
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
		if p.TableID == nil {
			continue
		}
		f, ok := c.Field(*p.TableID, v.FieldID)
		if !ok {
			continue // the reference reports it
		}
		if typ, known := fieldtypes.Builtin(f.Type); f.IsReadOnly() || (known && typ.SetByUpload()) {
			c.Add(path+".fieldId", pages.CodeFieldType, "the field %q cannot be set by a button: it is filled in automatically or by an upload.", f.Name)
			continue
		}
		if name, isVar := pages.VarName(v.Value); isVar {
			variable, declared := c.Variables[name]
			if !declared {
				c.Add(path+".value", pages.CodeVarUndefined, "%s uses the variable %q, which the page does not declare.", path+".value", name)
			} else if !variableFits(variable, f.ID, f.Type, f.Options) {
				c.Add(path+".value", pages.CodeVarType, "the variable %q (%s) cannot fill the field %q (%s). Use a variable that fits the field, or a fixed value.",
					name, variable.Type, f.Name, f.Type)
			}
			continue
		}
		if reason := badValue(f.Type, f.Options, v.Value); reason != "" {
			c.Add(path+".value", pages.CodeBadValue, "the value for the field %q (%s) cannot be used. %s", f.Name, f.Type, reason)
		}
	}
}

// badValue says why a fixed value is not one of a field, or nothing.
func badValue(typ fieldtypes.ID, options json.RawMessage, value any) string {
	t, ok := fieldtypes.Builtin(typ)
	if !ok || value == nil {
		return ""
	}
	raw, err := json.Marshal(value)
	if err == nil {
		_, err = t.ValidateValue(options, raw)
	}
	if err == nil {
		return ""
	}
	reason, ok := kernel.Refusal(err)
	if !ok {
		reason = "It is not a value of this field."
	}
	if o, err := fieldtypes.SelectOptionsOf(options); err == nil && (typ == fieldtypes.SingleSelect || typ == fieldtypes.MultiSelect) {
		list := make([]string, 0, len(o))
		for _, option := range o[:min(len(o), 20)] {
			list = append(list, fmt.Sprintf("%s (%s)", option.ID, option.Name))
		}
		reason += " The options are: " + strings.Join(list, ", ") + "."
		if typ == fieldtypes.MultiSelect {
			reason += " Give a list of ids."
		}
	}
	return reason
}

// variableFits reports whether what the variable holds can be written to the
// field.
func variableFits(v pages.Variable, fieldID uuid.UUID, typ fieldtypes.ID, options json.RawMessage) bool {
	// today and now are both dates to a filter; to a write they differ.
	switch v.Name {
	case pages.VarToday:
		return typ == fieldtypes.Date
	case pages.VarNow:
		return typ == fieldtypes.DateTime
	}
	switch v.Type {
	case pages.VarText:
		return typ == fieldtypes.Text || typ == fieldtypes.LongText || typ == fieldtypes.Email ||
			typ == fieldtypes.URL || typ == fieldtypes.Phone
	case pages.VarNumber:
		return typ == fieldtypes.Number || typ == fieldtypes.Rating
	case pages.VarCheckbox:
		return typ == fieldtypes.Checkbox
	case pages.VarDate:
		return typ == fieldtypes.Date
	case pages.VarSelect:
		// Option ids mean something in their own field only.
		return (typ == fieldtypes.SingleSelect || typ == fieldtypes.MultiSelect) && v.FieldID != nil && *v.FieldID == fieldID
	case pages.VarPerson:
		return typ == fieldtypes.Collaborator
	case pages.VarRecord:
		var target struct {
			// A link names its table targetTableId, a reference tableId.
			TargetTableID uuid.UUID `json:"targetTableId"`
			TableID       uuid.UUID `json:"tableId"`
		}
		if json.Unmarshal(options, &target) != nil || v.TableID == nil {
			return false
		}
		return (typ == fieldtypes.Link && target.TargetTableID == *v.TableID) ||
			(typ == fieldtypes.Reference && target.TableID == *v.TableID)
	}
	return false
}

// checkSetValue checks what set_variable writes against the variable.
func checkSetValue(c *pages.Check, a ButtonAction) {
	target, ok := c.Variables[a.Variable]
	if !ok || a.Value == nil {
		return
	}
	if name, isVar := pages.VarName(a.Value); isVar {
		source, declared := c.Variables[name]
		switch {
		case !declared:
			c.Add("action.value", pages.CodeVarUndefined, "action.value uses the variable %q, which the page does not declare.", name)
		case source.Type != target.Type || !sameID(source.TableID, target.TableID) || !sameID(source.FieldID, target.FieldID):
			c.Add("action.value", pages.CodeVarType, "the variable %q cannot set %q: they are not of the same type.", name, a.Variable)
		}
		return
	}
	if form, ok := pages.CheckVariableValue(target, c.Schema, a.Value); !ok {
		c.Add("action.value", pages.CodeBadValue, "the value for the variable %q must be %s.", a.Variable, form)
	}
}

func sameID(a, b *uuid.UUID) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

// buttonValues lists the fixed values of a button, for copies of the page.
func buttonValues(p *ButtonProps, fn func(pages.FixedValue)) {
	if p.TableID != nil {
		for i := range p.Action.Values {
			v := &p.Action.Values[i]
			fn(pages.FixedValue{TableID: *p.TableID, FieldID: v.FieldID, Value: &v.Value})
		}
	}
	if p.Action.Variable != "" {
		fn(pages.FixedValue{Variable: p.Action.Variable, Value: &p.Action.Value})
	}
}

// Why a button cannot be pressed, in the answer of the page's data.
const (
	ButtonNoWrite       = "no_write"       // the viewer may not change records
	ButtonUnavailable   = "unavailable"    // a field it sets is hidden or gone
	ButtonReadOnly      = "read_only"      // the viewer may not change a field it sets
	ButtonBadValue      = "invalid"        // a fixed value is not one of its field
	ButtonBadAutomation = "automation"     // the automation is gone or not set up for it
	ButtonAutomationOff = "automation_off" // the automation is turned off
)

// ButtonData is the answer of a button block: whether the viewer can press it.
// What only the page knows, such as the selected record, the app checks.
type ButtonData struct {
	Blocked string `json:"blocked,omitempty"`
	// Values is how many fields the button sets. An app that got fewer in the
	// page's document must not write: the rest are not for this viewer.
	Values int `json:"values"`
	// Lists are the fields among them that take a list of values.
	Lists []uuid.UUID `json:"lists,omitempty"`
	// Automation is told to people who may edit the page.
	Automation *ButtonAutomation `json:"automation,omitempty"`
}

// ButtonAutomation is what a button runs.
type ButtonAutomation struct {
	Name  string `json:"name"`
	Owner string `json:"owner"`
}

func buttonData(ctx context.Context, r pages.DataRequest, p ButtonProps) (any, error) {
	out := ButtonData{Values: len(p.Action.Values)}
	var t *pages.Table
	if p.TableID != nil {
		var err error
		if t, err = r.Table(ctx, *p.TableID); err != nil {
			return nil, err
		}
	}
	a := p.Action
	if a.Type != ButtonCreateRecord && a.Type != ButtonUpdateRecord && a.Type != ButtonRunAutomation {
		return out, nil // open and set_variable write nothing
	}
	may, err := r.MayWriteRecords(ctx)
	if err != nil {
		return nil, err
	}
	if !may {
		out.Blocked = ButtonNoWrite
	}
	if a.Type == ButtonRunAutomation {
		return buttonAutomationData(ctx, r, p, out)
	}
	for _, v := range a.Values {
		if t == nil {
			return nil, pages.ErrNotAvailable
		}
		f, ok := t.Field(v.FieldID)
		blocked := ""
		switch {
		case !ok:
			blocked = ButtonUnavailable
		case !t.Writable(v.FieldID):
			blocked = ButtonReadOnly
		default:
			if _, isVar := pages.VarName(v.Value); !isVar && badValue(f.Type, f.Options, v.Value) != "" {
				blocked = ButtonBadValue
			}
			if f.Type == fieldtypes.MultiSelect {
				out.Lists = append(out.Lists, f.ID)
			}
		}
		if out.Blocked == "" {
			out.Blocked = blocked
		}
	}
	return out, nil
}

// buttonAutomationData checks what a press would refuse for everybody.
func buttonAutomationData(ctx context.Context, r pages.DataRequest, p ButtonProps, out ButtonData) (any, error) {
	if p.Action.AutomationID == nil {
		return nil, pages.ErrNotAvailable
	}
	a, found, err := r.Automation(ctx, *p.Action.AutomationID)
	if err != nil {
		return nil, err
	}
	if found && a.Name != "" {
		out.Automation = &ButtonAutomation{Name: a.Name, Owner: a.Owner}
	}
	if out.Blocked != "" {
		return out, nil
	}
	switch {
	case !found || !fitsAutomation(r, p, a.Trigger):
		out.Blocked = ButtonBadAutomation
	case !a.Enabled:
		out.Blocked = ButtonAutomationOff
	}
	return out, nil
}

// fitsAutomation reports whether a press of the button can start the
// automation, as the press endpoint decides it.
func fitsAutomation(r pages.DataRequest, p ButtonProps, trigger api.AutomationTrigger) bool {
	if trigger.Type != "button.pressed" {
		return false
	}
	if trigger.PageID != nil && (*trigger.PageID != r.PageID() || trigger.BlockID != r.Block.ID) {
		return false
	}
	return trigger.TableID == nil || (sameID(trigger.TableID, p.TableID) && p.Record != "")
}
