package blocks

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/pages"
)

// What a form does after it has created a record.
const (
	formAfterClear    = "clear"
	formAfterMessage  = "message"
	formAfterVariable = "set_variable"
)

const maxFormFields = 50

// FormProps are the properties of a form that creates a record.
type FormProps struct {
	TableID     uuid.UUID        `json:"tableId" ref:"table" desc:"The table the form adds records to."`
	Title       string           `json:"title,omitempty" desc:"A heading above the fields, at most 120 characters."`
	Fields      []FormBlockField `json:"fields" desc:"The fields, at most 50, in order. A required field of the table without a default must be among them."`
	SubmitLabel string           `json:"submitLabel,omitempty" desc:"What the button says, at most 60 characters."`
	After       string           `json:"after,omitempty" enum:"clear,message,set_variable" default:"message" desc:"After the record is created: clear the form, show a message, or set a variable to the new record. The form is cleared each time."`
	Message     string           `json:"message,omitempty" desc:"For message: what to say, at most 500 characters."`
	Variable    string           `json:"variable,omitempty" ref:"variable" desc:"For set_variable: a record variable of the form's table."`
}

// FormBlockField is one field of a form.
type FormBlockField struct {
	FieldID  uuid.UUID `json:"fieldId" ref:"field" of:"tableId"`
	Label    string    `json:"label,omitempty" desc:"Replaces the field's name, at most 120 characters."`
	Help     string    `json:"help,omitempty" desc:"Replaces the field's description, at most 1000 characters."`
	Required bool      `json:"required,omitempty" desc:"The form asks for a value. The table's own rules apply as well."`
	Default  any       `json:"default,omitempty" of:"fieldId" desc:"What the field starts with: a fixed value as the records API takes it (a select field takes option ids), or {\"var\": name}, such as a record variable for a link to it. A link takes only a variable."`
}

// FormData is the answer of a form block.
type FormData struct {
	// Defaults counts the fields of the stored form that start with a value. A
	// narrowed reader gets the form without the fields they do not see, and
	// must not send it without those values.
	Defaults int `json:"defaults"`
}

func formData(ctx context.Context, r pages.DataRequest, p FormProps) (any, error) {
	if _, err := r.Table(ctx, p.TableID); err != nil {
		return nil, err
	}
	var out FormData
	for _, field := range p.Fields {
		if field.Default != nil {
			out.Defaults++
		}
	}
	return out, nil
}

func init() {
	pages.Define(pages.Def[FormProps]{
		Name: "form", Summary: "A form that adds a record to a table, with chosen fields and default values.",
		Example: FormProps{TableID: exampleID(1), Fields: []FormBlockField{{FieldID: exampleID(3), Required: true}},
			SubmitLabel: "Add", After: formAfterMessage},
		Validate: validateForm, Values: formValues, Data: formData,
	})
}

// formValues lists the fixed defaults of a form, for copies of the page.
func formValues(p *FormProps, fn func(pages.FixedValue)) {
	for i := range p.Fields {
		f := &p.Fields[i]
		fn(pages.FixedValue{TableID: p.TableID, FieldID: f.FieldID, Value: &f.Default})
	}
}

func validateForm(c *pages.Check, p FormProps) {
	length(c, "title", p.Title, 0, 120)
	length(c, "submitLabel", p.SubmitLabel, 0, 60)
	length(c, "message", p.Message, 0, 500)
	validateFormAfter(c, p)
	if len(p.Fields) == 0 || len(p.Fields) > maxFormFields {
		c.Add("fields", pages.CodeInvalid, "a form needs 1 to %d fields.", maxFormFields)
		return
	}
	listed := map[uuid.UUID]bool{}
	for i, field := range p.Fields {
		path := fmt.Sprintf("fields[%d]", i)
		length(c, path+".label", field.Label, 0, 120)
		length(c, path+".help", field.Help, 0, 1000)
		if field.FieldID == uuid.Nil {
			c.Add(path+".fieldId", pages.CodeInvalid, "every field needs a fieldId.")
			continue
		}
		if listed[field.FieldID] {
			c.Add(path+".fieldId", pages.CodeInvalid, "a field can be in the form only once.")
		}
		listed[field.FieldID] = true
		validateFormField(c, p.TableID, path, field)
	}
	table, ok := c.Schema.Tables[p.TableID]
	if !ok {
		return
	}
	for _, f := range table.Fields {
		// The time of a reading is filled in when it is left out.
		needed := f.Required && fieldtypes.IsNull(f.DefaultValue) && !f.IsReadOnly() && f.Type != fieldtypes.Attachment &&
			(!table.IsTimeSeries() || !table.IsTimeField(f.ID))
		if needed && !listed[f.ID] {
			c.Add("fields", pages.CodeFieldRequired, "the table requires the field %q, so the form has to have it.", f.Name)
		}
	}
}

func validateFormAfter(c *pages.Check, p FormProps) {
	switch p.After {
	case "", formAfterClear, formAfterMessage:
		if p.Variable != "" {
			c.Add("variable", pages.CodeInvalid, "variable belongs to after %q only.", formAfterVariable)
		}
	case formAfterVariable:
		v, ok := c.Variables[p.Variable]
		switch {
		case p.Variable == "":
			c.Add("variable", pages.CodeInvalid, "set_variable needs variable, a record variable of the form's table.")
		case !ok: // the reference reports it
		case v.Type != pages.VarRecord || v.TableID == nil || *v.TableID != p.TableID:
			c.Add("variable", pages.CodeVarType, "the variable %q is not a record variable of the form's table.", p.Variable)
		}
	default:
		c.Add("after", pages.CodeInvalid, "after must be clear, message or set_variable.")
	}
}

func validateFormField(c *pages.Check, tableID uuid.UUID, path string, field FormBlockField) {
	f, ok := c.Field(tableID, field.FieldID)
	if !ok {
		return // the reference reports it
	}
	if f.IsReadOnly() || f.Type == fieldtypes.Attachment {
		c.Add(path+".fieldId", pages.CodeFieldType, "the field %q cannot be filled in on a page form: it is computed, or takes files.", f.Name)
		return
	}
	if field.Default == nil {
		return
	}
	target, isLink := linkedTable(f.Type, f.Options)
	name, isVariable := pages.VarName(field.Default)
	if !isVariable {
		raw, err := json.Marshal(field.Default)
		typ, known := fieldtypes.Builtin(f.Type)
		switch {
		case isLink:
			c.Add(path+".default", pages.CodeBadValue, "the default of the link %q must be a record variable, such as {\"var\": \"task\"}.", f.Name)
		case err != nil || !known:
			c.Add(path+".default", pages.CodeBadValue, "the default cannot be used for the field %q.", f.Name)
		default:
			if _, err := typ.ValidateValue(f.Options, raw); err != nil {
				c.Add(path+".default", pages.CodeBadValue, "the default is not a value of the field %q.", f.Name)
			}
		}
		return
	}
	v, declared := c.Variables[name]
	if !declared {
		c.Add(path+".default", pages.CodeVarUndefined, "%s uses the variable %q, which the page does not declare. Add it to variables.", path+".default", name)
		return
	}
	var fits bool
	switch v.Type {
	case pages.VarText:
		fits = f.Type == fieldtypes.Text || f.Type == fieldtypes.LongText || f.Type == fieldtypes.Email ||
			f.Type == fieldtypes.URL || f.Type == fieldtypes.Phone
	case pages.VarNumber:
		fits = f.Type == fieldtypes.Number || f.Type == fieldtypes.Rating
	case pages.VarCheckbox:
		fits = f.Type == fieldtypes.Checkbox
	case pages.VarDate:
		if name == pages.VarNow {
			fits = f.Type == fieldtypes.DateTime
		} else {
			fits = f.Type == fieldtypes.Date || f.Type == fieldtypes.DateTime
		}
	case pages.VarSelect:
		// Options mean something for their own field only.
		fits = v.FieldID != nil && *v.FieldID == f.ID
	case pages.VarPerson:
		fits = f.Type == fieldtypes.Collaborator
	case pages.VarRecord:
		fits = target != uuid.Nil && v.TableID != nil && *v.TableID == target
	}
	if !fits {
		c.Add(path+".default", pages.CodeVarType, "the variable %q does not fit the field %q.", name, f.Name)
	}
}

// linkedTable is the table whose records a link or a reference field holds.
func linkedTable(typ fieldtypes.ID, options json.RawMessage) (uuid.UUID, bool) {
	switch typ {
	case fieldtypes.Reference:
		id, _ := fieldtypes.ReferenceTarget(options)
		return id, true
	case fieldtypes.Link:
		var o struct {
			TargetTableID uuid.UUID `json:"targetTableId"`
		}
		_ = json.Unmarshal(options, &o)
		return o.TargetTableID, true
	}
	return uuid.Nil, false
}
