package views

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// The operators of a form condition. A condition compares the value of another
// field with the configured value as text, except for numbers, which compare
// numerically.
const (
	conditionIs         = "is"
	conditionIsNot      = "isNot"
	conditionIsEmpty    = "isEmpty"
	conditionIsNotEmpty = "isNotEmpty"
)

// The themes of a form. An empty theme follows the app.
const (
	formThemeAuto  = "auto"
	formThemeLight = "light"
	formThemeDark  = "dark"
)

// The heights of a form cover image. An empty height is medium.
var formCoverHeights = map[string]bool{"": true, "small": true, "medium": true, "large": true}

// Bounds of a form's saved configuration.
const (
	maxFormLabel      = 120
	maxFormHelp       = 1000
	maxFormConditions = 5
	maxConditionValue = 200
	maxCoverURL       = 2000
)

// accentPattern is the only form an accent colour may take.
var accentPattern = regexp.MustCompile(`^#[0-9a-f]{6}$`)

// formConfig is the saved configuration of a form view. A form lists the input
// fields it shows, in order, with their labels and conditions; everything else
// follows the table.
type formConfig struct {
	// Cover shows an image above the form.
	Cover *formCover `json:"cover,omitempty"`
	// Theme is auto, light or dark. Empty follows the app.
	Theme string `json:"theme,omitempty"`
	// Accent is the accent colour of the form as #rrggbb.
	Accent string `json:"accent,omitempty"`
	// Fields lists the form's fields in display order.
	Fields []formField `json:"fields"`
}

// formCover is the image a form shows above its fields.
type formCover struct {
	// ImageURL is the address of the image; http or https.
	ImageURL string `json:"imageUrl,omitempty"`
	// Height is small, medium or large. Empty is medium.
	Height string `json:"height,omitempty"`
}

// formField is one field as a form shows it. Except for FieldID every part may
// be omitted, and a field that the configuration does not mention follows the
// table instead.
type formField struct {
	FieldID uuid.UUID `json:"fieldId"`
	Label   string    `json:"label,omitempty"`
	Help    string    `json:"help,omitempty"`
	// Required makes a value mandatory while the field is shown.
	Required bool `json:"required,omitempty"`
	// Hidden keeps a field out of the form without forgetting its settings.
	Hidden bool `json:"hidden,omitempty"`
	// Conditions decide whether the field is shown. All of them must match.
	Conditions []formCondition `json:"conditions,omitempty"`
}

// formCondition shows its field only while another field holds a value.
type formCondition struct {
	// FieldID is the field whose value decides.
	FieldID uuid.UUID `json:"fieldId"`
	// Operator is is, isNot, isEmpty or isNotEmpty.
	Operator string `json:"operator"`
	// Value is what is and isNot compare against, as text.
	Value string `json:"value,omitempty"`
}

func (s *Service) formWritable(field tables.Field) bool {
	typ, ok := s.tables.FieldType(field.Type)
	return ok && !typ.ReadOnly()
}

// formConditionField reports whether a field type can decide the visibility of
// another field. Multi-select and attachment fields hold lists or files, so
// they are not compared; dates are left out because a client may send them in
// more than one form.
func formConditionField(typ fieldtypes.ID) bool {
	switch typ {
	case fieldtypes.Text, fieldtypes.LongText, fieldtypes.Email, fieldtypes.URL,
		fieldtypes.Phone, fieldtypes.Number, fieldtypes.Rating, fieldtypes.Checkbox,
		fieldtypes.SingleSelect, fieldtypes.Collaborator:
		return true
	}
	return false
}

// normalizeForm checks a form configuration against the table's fields and
// returns it in normal form. Anything that names a field the table does not
// have, or that could never be submitted, is refused.
func (s *Service) normalizeForm(t tables.Table, cfg *formConfig) error {
	t.Fields = timeFieldOptional(t) // M7-D07
	if cfg.Fields == nil {
		cfg.Fields = []formField{}
	}
	position := make(map[uuid.UUID]int, len(cfg.Fields))
	for i := range cfg.Fields {
		setting := &cfg.Fields[i]
		field, ok := t.Field(setting.FieldID)
		if !ok || (!s.formWritable(field) && field.Type != fieldtypes.Attachment) {
			return kernel.Invalid("Forms can only use input fields from this table.")
		}
		if _, dup := position[field.ID]; dup {
			return kernel.Invalid("A field can appear only once in the form.")
		}
		position[field.ID] = i
		if setting.Required && field.Type == fieldtypes.Attachment {
			return kernel.Invalid("File uploads cannot be required before a record exists.")
		}
		if setting.Required && setting.Hidden {
			return &kernel.InvalidError{
				Field:  field.ID.String(),
				Reason: "A hidden field cannot be required.",
			}
		}
		setting.Label = strings.TrimSpace(setting.Label)
		setting.Help = strings.TrimSpace(setting.Help)
		if utf8.RuneCountInString(setting.Label) > maxFormLabel ||
			utf8.RuneCountInString(setting.Help) > maxFormHelp {
			return kernel.Invalid("Use at most 120 characters for a field label and 1000 for help text.")
		}
	}
	for i := range cfg.Fields {
		if err := s.normalizeConditions(t, cfg, i, position); err != nil {
			return err
		}
	}
	// A required field with no default must always be shown, because else the
	// record could never be created.
	for _, field := range t.Fields {
		if !field.Required || !fieldtypes.IsNull(field.DefaultValue) || !s.formWritable(field) {
			continue
		}
		i, listed := position[field.ID]
		if !listed {
			return &kernel.InvalidError{
				Field:  field.ID.String(),
				Reason: "A required field with no default must be included in the form.",
			}
		}
		setting := cfg.Fields[i]
		if setting.Hidden {
			return &kernel.InvalidError{
				Field:  field.ID.String(),
				Reason: "A required field with no default must be shown on the form.",
			}
		}
		if len(setting.Conditions) > 0 {
			return &kernel.InvalidError{
				Field:  field.ID.String(),
				Reason: "A required field with no default must always be shown; remove its conditions or give it a default.",
			}
		}
	}
	if err := checkFormCycles(cfg); err != nil {
		return err
	}
	return normalizeFormAppearance(cfg)
}

// normalizeConditions checks the conditions of one field and returns them in
// normal form, without duplicates.
func (s *Service) normalizeConditions(t tables.Table, cfg *formConfig, index int, position map[uuid.UUID]int) error {
	setting := &cfg.Fields[index]
	if len(setting.Conditions) == 0 {
		setting.Conditions = nil
		return nil
	}
	if len(setting.Conditions) > maxFormConditions {
		return kernel.Invalid(fmt.Sprintf("A field can depend on at most %d conditions.", maxFormConditions))
	}
	seen := make(map[string]bool, len(setting.Conditions))
	conditions := make([]formCondition, 0, len(setting.Conditions))
	for _, condition := range setting.Conditions {
		controller, ok := t.Field(condition.FieldID)
		if !ok || controller.ID == setting.FieldID ||
			!s.formWritable(controller) || !formConditionField(controller.Type) {
			return &kernel.InvalidError{
				Field:  setting.FieldID.String(),
				Reason: "A condition must compare another input field from this table.",
			}
		}
		shown, listed := position[controller.ID]
		if !listed {
			return &kernel.InvalidError{
				Field:  setting.FieldID.String(),
				Reason: "A condition must compare a field that the form shows.",
			}
		}
		if cfg.Fields[shown].Hidden {
			return &kernel.InvalidError{
				Field:  setting.FieldID.String(),
				Reason: "A condition cannot compare a field that is hidden.",
			}
		}
		switch condition.Operator {
		case conditionIs, conditionIsNot:
			condition.Value = strings.TrimSpace(condition.Value)
			if condition.Value == "" {
				return kernel.Invalid("A condition that compares a value needs that value.")
			}
			if utf8.RuneCountInString(condition.Value) > maxConditionValue {
				return kernel.Invalid(fmt.Sprintf("A condition compares at most %d characters.", maxConditionValue))
			}
			if err := validateConditionValue(controller, condition.Value); err != nil {
				return err
			}
		case conditionIsEmpty, conditionIsNotEmpty:
			condition.Value = ""
		default:
			return kernel.Invalid("Choose a condition: is, is not, is empty or is not empty.")
		}
		key := condition.FieldID.String() + "\x00" + condition.Operator + "\x00" + condition.Value
		if seen[key] {
			continue
		}
		seen[key] = true
		conditions = append(conditions, condition)
	}
	setting.Conditions = conditions
	return nil
}

// validateConditionValue checks a comparison value against the type of the
// field that decides.
func validateConditionValue(field tables.Field, value string) error {
	switch field.Type {
	case fieldtypes.Checkbox:
		if value != "true" && value != "false" {
			return kernel.Invalid("A checkbox condition compares true or false.")
		}
	case fieldtypes.SingleSelect:
		if !hasSelectOption(field.Options, value) {
			return kernel.Invalid("A select condition must compare one of the field's options.")
		}
	case fieldtypes.Number, fieldtypes.Rating:
		if _, err := strconv.ParseFloat(value, 64); err != nil {
			return kernel.Invalid("A number condition must compare a number.")
		}
	}
	return nil
}

// hasSelectOption reports whether a select field has an option with this id.
func hasSelectOption(options json.RawMessage, id string) bool {
	if fieldtypes.IsNull(options) {
		return false
	}
	var saved struct {
		Options []fieldtypes.SelectOption `json:"options"`
	}
	if err := json.Unmarshal(options, &saved); err != nil {
		return false
	}
	for _, option := range saved.Options {
		if option.ID == id {
			return true
		}
	}
	return false
}

// normalizeFormAppearance checks the cover, theme and accent of a form.
func normalizeFormAppearance(cfg *formConfig) error {
	if cfg.Cover != nil {
		cfg.Cover.ImageURL = strings.TrimSpace(cfg.Cover.ImageURL)
		if address := cfg.Cover.ImageURL; address != "" {
			if len(address) > maxCoverURL {
				return kernel.Invalid("The cover image address is too long.")
			}
			parsed, err := url.Parse(address)
			if err != nil || parsed.User != nil ||
				(parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
				return kernel.Invalid("The cover image needs an http or https address.")
			}
		}
		if !formCoverHeights[cfg.Cover.Height] {
			return kernel.Invalid("Choose a cover height: small, medium or large.")
		}
		if cfg.Cover.ImageURL == "" && cfg.Cover.Height == "" {
			cfg.Cover = nil
		}
	}
	switch cfg.Theme {
	case "", formThemeAuto, formThemeLight, formThemeDark:
	default:
		return kernel.Invalid("Choose a form theme: follow the app, light or dark.")
	}
	cfg.Accent = strings.ToLower(strings.TrimSpace(cfg.Accent))
	if cfg.Accent != "" && !accentPattern.MatchString(cfg.Accent) {
		return kernel.Invalid("The accent colour is written as #rrggbb.")
	}
	return nil
}

// checkFormCycles refuses a configuration in which fields hide each other in a
// loop, because no visibility can be decided for it.
func checkFormCycles(cfg *formConfig) error {
	controllers := make(map[uuid.UUID][]uuid.UUID, len(cfg.Fields))
	for _, field := range cfg.Fields {
		for _, condition := range field.Conditions {
			controllers[field.FieldID] = append(controllers[field.FieldID], condition.FieldID)
		}
	}
	const (
		visiting = 1
		finished = 2
	)
	state := make(map[uuid.UUID]int, len(cfg.Fields))
	var visit func(id uuid.UUID) error
	visit = func(id uuid.UUID) error {
		switch state[id] {
		case visiting:
			return kernel.Invalid("Two fields cannot depend on each other's visibility.")
		case finished:
			return nil
		}
		state[id] = visiting
		for _, next := range controllers[id] {
			if err := visit(next); err != nil {
				return err
			}
		}
		state[id] = finished
		return nil
	}
	for _, field := range cfg.Fields {
		if err := visit(field.FieldID); err != nil {
			return err
		}
	}
	return nil
}

// ValidateForm accepts only the fields the saved form shows and checks its
// requirements inside the record creation transaction. It returns the values
// the record may store: values of fields the form hides are dropped, so a
// client that rendered the form before a condition changed cannot store data
// the respondent never saw. The contract it applies is documented in
// docs/FORMS.md and shared with published forms through BuildFormContract.
func (s *Service) ValidateForm(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table,
	viewID uuid.UUID, values map[string]any,
) (map[string]any, error) {
	v, err := scanView(tx.QueryRow(ctx, `
		SELECT `+viewColumns+` FROM deskdb.views
		WHERE id = $1 AND table_id = $2 AND kind = $3 AND deleted_at IS NULL
		  AND (owner_user_id IS NULL OR owner_user_id = $4) FOR SHARE`,
		viewID, t.ID, KindForm, actor.UserID))
	if err != nil {
		return nil, err
	}
	contract, err := s.BuildFormContract(v.ID, v.Name, t, v.Config)
	if err != nil {
		return nil, err
	}
	return contract.AcceptValues(values)
}

func isBlankFormValue(value any) bool {
	switch value := value.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(value) == ""
	case []any:
		return len(value) == 0
	case []string:
		return len(value) == 0
	default:
		return false
	}
}
