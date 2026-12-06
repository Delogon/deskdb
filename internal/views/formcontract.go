package views

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// FormContract is a form in normal form: the fields it shows, in order, with
// the rules that decide what a submission may store. The signed-in form editor
// renders and previews it, ValidateForm enforces it, and a published form
// renders and enforces the same contract, so a preview and the server agree.
// The contract itself is documented in docs/FORMS.md.
type FormContract struct {
	ViewID uuid.UUID `json:"viewId"`
	Name   string    `json:"name"`
	// Configured reports a form that has saved settings. A form view without
	// settings shows every input field and lets the table's own rules decide.
	Configured bool `json:"configured"`
	// Cover is the image above the fields, if any.
	Cover *FormCover `json:"cover,omitempty"`
	// Theme is auto, light or dark; empty follows the app.
	Theme string `json:"theme,omitempty"`
	// Accent is the accent colour as #rrggbb, or empty for the app's.
	Accent string `json:"accent,omitempty"`
	// Fields lists the form's fields in display order. Hidden fields stay in
	// the list so their settings survive.
	Fields []FormFieldContract `json:"fields"`
}

// FormCover is the image a form shows above its fields.
type FormCover struct {
	ImageURL string `json:"imageUrl,omitempty"`
	// Height is small, medium or large; empty is medium.
	Height string `json:"height,omitempty"`
}

// FormFieldContract is one field of a form as a client renders and submits it.
type FormFieldContract struct {
	FieldID uuid.UUID `json:"fieldId"`
	// Type is the field's type, so a client renders the right input.
	Type    string          `json:"type"`
	Options json.RawMessage `json:"options,omitempty"`
	// Label and Help are what the respondent reads. They fall back to the
	// field's own name and description.
	Label string `json:"label"`
	Help  string `json:"help,omitempty"`
	// Required makes a value mandatory while the field is shown.
	Required bool `json:"required"`
	// Hidden hides the field without forgetting its settings.
	Hidden bool `json:"hidden,omitempty"`
	// Conditions decide whether the field is shown; all of them must match.
	Conditions []FormCondition `json:"conditions,omitempty"`
	// Default is the table field's default value, sent so a form can prefill
	// it. A field with a default is never required to be filled in.
	Default json.RawMessage `json:"default,omitempty"`
}

// FormCondition hides its field unless the value of another field matches.
type FormCondition struct {
	// FieldID is the field whose value decides.
	FieldID uuid.UUID `json:"fieldId"`
	// Operator is is, isNot, isEmpty or isNotEmpty.
	Operator string `json:"operator"`
	// Value is what is and isNot compare against, as text.
	Value string `json:"value,omitempty"`
}

// AcceptsInput reports whether a submission may carry a value for the field.
// Files are uploaded once the record exists, so an attachment field never
// takes a value in a submission.
func (f FormFieldContract) AcceptsInput() bool {
	return fieldtypes.ID(f.Type) != fieldtypes.Attachment
}

// BuildFormContract resolves a saved form view configuration against its
// table. Fields and conditions that the table no longer supports are dropped,
// so a form keeps working after a field is deleted, and conditions that would
// make fields depend on themselves are removed. config is the view's saved
// configuration, as stored in deskdb.views.config.
func (s *Service) BuildFormContract(viewID uuid.UUID, name string, t tables.Table, config json.RawMessage) (FormContract, error) {
	var saved struct {
		Form *formConfig `json:"form"`
	}
	if len(config) > 0 {
		if err := kernel.Unmarshal(config, &saved); err != nil {
			return FormContract{}, err
		}
	}
	out := FormContract{ViewID: viewID, Name: name, Configured: saved.Form != nil, Fields: []FormFieldContract{}}
	savedConditions := [][]formCondition{}
	if saved.Form != nil {
		if cover := saved.Form.Cover; cover != nil {
			imageURL := strings.TrimSpace(cover.ImageURL)
			height := cover.Height
			if !formCoverHeights[height] {
				height = ""
			}
			if imageURL != "" || height != "" {
				out.Cover = &FormCover{ImageURL: imageURL, Height: height}
			}
		}
		if saved.Form.Theme == formThemeLight || saved.Form.Theme == formThemeDark {
			out.Theme = saved.Form.Theme
		}
		if accent := strings.ToLower(strings.TrimSpace(saved.Form.Accent)); accentPattern.MatchString(accent) {
			out.Accent = accent
		}
	}

	// A field the member may only read is no question for them; one they
	// may not see is not in t.Fields at all. A personal field they may not
	// see can still be a question: a form collects it, and never shows it
	// back (M6-A19).
	writable := make([]tables.Field, 0, len(t.Fields))
	for _, field := range t.Unrestricted().Fields {
		if t.Access.FieldWritable(field.ID) || t.Access.Creatable(field.ID) {
			writable = append(writable, field)
		}
	}
	t.Fields = writable
	t.Fields = timeFieldOptional(t) // M7-D07
	listed := make(map[uuid.UUID]bool, len(t.Fields))
	options := make(map[uuid.UUID]json.RawMessage, len(t.Fields))
	for _, field := range t.Fields {
		options[field.ID] = field.Options
	}
	// A form without settings shows every input field, in table order.
	if saved.Form == nil {
		for _, field := range t.Fields {
			if !s.formWritable(field) && field.Type != fieldtypes.Attachment {
				continue
			}
			out.Fields = append(out.Fields, s.formFieldContract(field, formField{FieldID: field.ID}))
		}
		return out, nil
	}
	// A configured form shows its fields in the order the editor saved.
	for _, setting := range saved.Form.Fields {
		field, ok := t.Field(setting.FieldID)
		if !ok || listed[field.ID] || (!s.formWritable(field) && field.Type != fieldtypes.Attachment) {
			continue
		}
		listed[field.ID] = true
		out.Fields = append(out.Fields, s.formFieldContract(field, setting))
		savedConditions = append(savedConditions, setting.Conditions)
	}
	// A required field with no default is always part of the form, even if a
	// stale configuration leaves it out.
	for _, field := range t.Fields {
		if listed[field.ID] || !s.formFieldForced(field) {
			continue
		}
		listed[field.ID] = true
		out.Fields = append(out.Fields, s.formFieldContract(field, formField{FieldID: field.ID}))
		savedConditions = append(savedConditions, nil)
	}

	position := make(map[uuid.UUID]int, len(out.Fields))
	for i, field := range out.Fields {
		position[field.FieldID] = i
	}
	for i := range out.Fields {
		if field, ok := t.Field(out.Fields[i].FieldID); ok && s.formFieldForced(field) {
			// Shown and unconditional, as formFieldContract decided. A saved
			// condition must not undo that, or the record could never be
			// created while the condition hides the field.
			continue
		}
		out.Fields[i].Conditions = s.resolveFormConditions(out.Fields, position, i, savedConditions[i], options)
	}
	dropFormConditionCycles(out.Fields)
	return out, nil
}

// formFieldForced reports a field the table requires without a default, which
// every form must therefore show and cannot make conditional.
func (s *Service) formFieldForced(field tables.Field) bool {
	return formFieldRequired(field) && s.formWritable(field)
}

// formFieldRequired reports a field the table requires and that has no default,
// which a form must therefore show.
func formFieldRequired(field tables.Field) bool {
	return field.Required && fieldtypes.IsNull(field.DefaultValue)
}

// formFieldContract turns a table field and its saved form setting into the
// part of the contract a client renders.
func (s *Service) formFieldContract(field tables.Field, setting formField) FormFieldContract {
	out := FormFieldContract{
		FieldID:  field.ID,
		Type:     string(field.Type),
		Options:  field.Options,
		Label:    setting.Label,
		Help:     setting.Help,
		Required: setting.Required,
		Hidden:   setting.Hidden,
	}
	if out.Label == "" {
		out.Label = field.Name
	}
	if out.Help == "" {
		out.Help = field.Description
	}
	if s.formFieldForced(field) {
		// The record could not be created while this field is hidden or blank.
		out.Required, out.Hidden, out.Conditions = true, false, nil
	}
	if !fieldtypes.IsNull(field.DefaultValue) {
		out.Default = field.DefaultValue
	}
	if !out.AcceptsInput() {
		out.Required = false
	}
	return out
}

// resolveFormConditions keeps the conditions of one field that can be decided:
// the controller field must be on the form, shown, of a type that compares, and
// the comparison must be valid for it.
func (s *Service) resolveFormConditions(fields []FormFieldContract, position map[uuid.UUID]int,
	index int, conditions []formCondition, options map[uuid.UUID]json.RawMessage,
) []FormCondition {
	var out []FormCondition
	seen := make(map[string]bool, len(conditions))
	for _, condition := range conditions {
		if len(out) >= maxFormConditions {
			break
		}
		controller, ok := position[condition.FieldID]
		if !ok || controller == index {
			continue
		}
		target := fields[controller]
		if !formConditionField(fieldtypes.ID(target.Type)) || target.Hidden {
			continue
		}
		value := strings.TrimSpace(condition.Value)
		switch condition.Operator {
		case conditionIs, conditionIsNot:
			if value == "" || len(value) > maxConditionValue {
				continue
			}
			if !conditionValueFits(target.Type, value) {
				continue
			}
			if fieldtypes.ID(target.Type) == fieldtypes.SingleSelect &&
				!hasSelectOption(options[target.FieldID], value) {
				continue
			}
		case conditionIsEmpty, conditionIsNotEmpty:
			value = ""
		default:
			continue
		}
		key := condition.FieldID.String() + "\x00" + condition.Operator + "\x00" + value
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, FormCondition{FieldID: condition.FieldID, Operator: condition.Operator, Value: value})
	}
	return out
}

// conditionValueFits reports whether a comparison value suits a field type.
func conditionValueFits(kind string, value string) bool {
	switch fieldtypes.ID(kind) {
	case fieldtypes.Checkbox:
		return value == "true" || value == "false"
	case fieldtypes.Number, fieldtypes.Rating:
		_, err := strconv.ParseFloat(value, 64)
		return err == nil
	}
	return true
}

// dropFormConditionCycles removes conditions that would make a field depend on
// its own visibility. Saving refuses such a form, so this only guards a
// configuration that was edited by hand.
func dropFormConditionCycles(fields []FormFieldContract) {
	for pass := 0; pass <= len(fields); pass++ {
		changed := false
		for i := range fields {
			if len(fields[i].Conditions) == 0 || !formFieldLoops(fields, i, map[int]bool{}) {
				continue
			}
			fields[i].Conditions = nil
			changed = true
		}
		if !changed {
			return
		}
	}
}

// formFieldLoops reports whether the field's conditions lead back to the field.
func formFieldLoops(fields []FormFieldContract, index int, path map[int]bool) bool {
	if path[index] {
		return true
	}
	path[index] = true
	defer delete(path, index)
	for _, condition := range fields[index].Conditions {
		for next := range fields {
			if fields[next].FieldID != condition.FieldID {
				continue
			}
			if next == index || formFieldLoops(fields, next, path) {
				return true
			}
			break
		}
	}
	return false
}

// Visible reports which fields the form shows for a set of values. A field is
// shown when it is not hidden, every condition matches, and the fields that
// decide are shown themselves: a value the respondent cannot see must not
// reveal another field. Values are keyed by field id.
func (c FormContract) Visible(values map[string]any) map[uuid.UUID]bool {
	byID := make(map[uuid.UUID]any, len(values))
	for id, value := range values {
		if fieldID, err := uuid.Parse(id); err == nil {
			byID[fieldID] = value
		}
	}
	resolver := c.resolver(byID)
	visible := make(map[uuid.UUID]bool, len(c.Fields))
	for _, field := range c.Fields {
		if resolver.visible(field.FieldID) {
			visible[field.FieldID] = true
		}
	}
	return visible
}

// AcceptValues returns the values a submission may store. A form that has no
// settings leaves the table's own rules in charge. Otherwise a value for a
// field the form does not list is refused, a value for a field the form hides
// is dropped, and the requirements of the fields it shows are enforced.
// Attachments never travel with a submission.
func (c FormContract) AcceptValues(values map[string]any) (map[string]any, error) {
	if !c.Configured {
		return values, nil
	}
	known := make(map[uuid.UUID]FormFieldContract, len(c.Fields))
	for _, field := range c.Fields {
		known[field.FieldID] = field
	}
	byID := make(map[uuid.UUID]any, len(values))
	for id, value := range values {
		fieldID, err := uuid.Parse(id)
		if err != nil {
			return nil, kernel.Invalid("Form values must name a field ID.")
		}
		if _, ok := known[fieldID]; !ok {
			return nil, kernel.Invalid("A submitted field is not shown on this form.")
		}
		byID[fieldID] = value
	}
	resolver := c.resolver(byID)
	// Accepted values are keyed by the canonical id, whatever spelling the
	// client used, so the requirement check below and the record creation
	// path read the same key.
	accepted := make(map[string]any, len(byID))
	for fieldID, value := range byID {
		if !resolver.visible(fieldID) || !known[fieldID].AcceptsInput() {
			continue
		}
		accepted[fieldID.String()] = value
	}
	for _, field := range c.Fields {
		if !field.Required || field.Default != nil || !field.AcceptsInput() {
			continue
		}
		if !resolver.visible(field.FieldID) || !isBlankFormValue(accepted[field.FieldID.String()]) {
			continue
		}
		return nil, &kernel.InvalidError{
			Field:  field.FieldID.String(),
			Reason: "Enter a value for " + field.Label + ".",
		}
	}
	return accepted, nil
}

// formResolver decides visibility for one set of values, remembering what it
// has already decided and guarding against a loop.
type formResolver struct {
	fields map[uuid.UUID]FormFieldContract
	values map[uuid.UUID]any
	state  map[uuid.UUID]int
}

const (
	formUnknown = iota
	formDeciding
	formShown
	formHidden
)

func (c FormContract) resolver(values map[uuid.UUID]any) *formResolver {
	fields := make(map[uuid.UUID]FormFieldContract, len(c.Fields))
	for _, field := range c.Fields {
		fields[field.FieldID] = field
	}
	return &formResolver{fields: fields, values: values, state: make(map[uuid.UUID]int, len(fields))}
}

func (r *formResolver) visible(id uuid.UUID) bool {
	switch r.state[id] {
	case formShown:
		return true
	case formHidden:
		return false
	case formDeciding:
		// Only a hand-edited configuration can loop; show the field rather
		// than hide it forever.
		return true
	}
	field, ok := r.fields[id]
	if !ok || field.Hidden {
		r.state[id] = formHidden
		return false
	}
	r.state[id] = formDeciding
	shown := true
	for _, condition := range field.Conditions {
		decider, ok := r.fields[condition.FieldID]
		if !ok {
			continue
		}
		if !r.visible(decider.FieldID) || !formConditionHolds(decider, condition, r.values[condition.FieldID]) {
			shown = false
			break
		}
	}
	if shown {
		r.state[id] = formShown
	} else {
		r.state[id] = formHidden
	}
	return shown
}

// formConditionHolds reports whether one condition matches a value.
func formConditionHolds(decider FormFieldContract, condition FormCondition, value any) bool {
	text := conditionText(value)
	switch condition.Operator {
	case conditionIsEmpty:
		return text == ""
	case conditionIsNotEmpty:
		return text != ""
	case conditionIs:
		return conditionEqual(decider.Type, text, condition.Value)
	case conditionIsNot:
		return !conditionEqual(decider.Type, text, condition.Value)
	}
	return false
}

// conditionEqual compares a value with the value a condition names. Numbers
// compare numerically, so 5, 5.0 and "5" agree.
func conditionEqual(kind, actual, expected string) bool {
	switch fieldtypes.ID(kind) {
	case fieldtypes.Number, fieldtypes.Rating:
		left, leftErr := strconv.ParseFloat(actual, 64)
		right, rightErr := strconv.ParseFloat(expected, 64)
		return leftErr == nil && rightErr == nil && left == right
	}
	return actual == expected
}

// conditionText is the comparable text of a submitted value. Text is trimmed,
// a checkbox is true or false, and anything else that is not a single scalar
// counts as empty.
func conditionText(value any) string {
	switch value := value.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(value)
	case bool:
		if value {
			return "true"
		}
		return "false"
	case json.Number:
		return strings.TrimSpace(value.String())
	case float64:
		return strconv.FormatFloat(value, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(value), 'f', -1, 32)
	case int:
		return strconv.Itoa(value)
	case int64:
		return strconv.FormatInt(value, 10)
	default:
		return ""
	}
}
