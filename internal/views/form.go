package views

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

type formConfig struct {
	Fields []formField `json:"fields"`
}

type formField struct {
	FieldID  uuid.UUID `json:"fieldId"`
	Label    string    `json:"label,omitempty"`
	Help     string    `json:"help,omitempty"`
	Required bool      `json:"required,omitempty"`
}

func (s *Service) formWritable(field tables.Field) bool {
	typ, ok := s.tables.FieldType(field.Type)
	return ok && !typ.ReadOnly()
}

func (s *Service) normalizeForm(t tables.Table, cfg *formConfig) error {
	if cfg.Fields == nil {
		cfg.Fields = []formField{}
	}
	shown := make(map[uuid.UUID]bool, len(cfg.Fields))
	for i, setting := range cfg.Fields {
		field, ok := t.Field(setting.FieldID)
		if !ok || (!s.formWritable(field) && field.Type != fieldtypes.Attachment) {
			return kernel.Invalid("Forms can only use input fields from this table.")
		}
		if shown[field.ID] {
			return kernel.Invalid("A field can appear only once in the form.")
		}
		shown[field.ID] = true
		if setting.Required && field.Type == fieldtypes.Attachment {
			return kernel.Invalid("File uploads cannot be required before a record exists.")
		}
		setting.Label = strings.TrimSpace(setting.Label)
		setting.Help = strings.TrimSpace(setting.Help)
		if utf8.RuneCountInString(setting.Label) > 120 || utf8.RuneCountInString(setting.Help) > 1000 {
			return kernel.Invalid("Use at most 120 characters for a field label and 1000 for help text.")
		}
		cfg.Fields[i] = setting
	}
	for _, field := range t.Fields {
		if field.Required && fieldtypes.IsNull(field.DefaultValue) && s.formWritable(field) && !shown[field.ID] {
			return &kernel.InvalidError{
				Field:  field.ID.String(),
				Reason: "A required field with no default must be included in the form.",
			}
		}
	}
	return nil
}

// ValidateForm accepts only fields that the active form exposes and checks
// its additional requirements inside the record creation transaction.
func (s *Service) ValidateForm(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table,
	viewID uuid.UUID, values map[string]any,
) error {
	v, err := scanView(tx.QueryRow(ctx, `
		SELECT `+viewColumns+` FROM deskdb.views
		WHERE id = $1 AND table_id = $2 AND kind = $3 AND deleted_at IS NULL
		  AND (owner_user_id IS NULL OR owner_user_id = $4) FOR SHARE`,
		viewID, t.ID, KindForm, actor.UserID))
	if err != nil {
		return err
	}
	var saved struct {
		Form *formConfig `json:"form"`
	}
	if err := kernel.Unmarshal(v.Config, &saved); err != nil {
		return err
	}
	if saved.Form == nil {
		return nil
	}
	allowed := make(map[uuid.UUID]formField, len(saved.Form.Fields))
	for _, setting := range saved.Form.Fields {
		if field, ok := t.Field(setting.FieldID); ok && s.formWritable(field) {
			allowed[field.ID] = setting
		}
	}
	for _, field := range t.Fields {
		if field.Required && fieldtypes.IsNull(field.DefaultValue) && s.formWritable(field) {
			if _, configured := allowed[field.ID]; !configured {
				allowed[field.ID] = formField{FieldID: field.ID}
			}
		}
	}
	byID := make(map[uuid.UUID]any, len(values))
	for id, value := range values {
		fieldID, err := uuid.Parse(id)
		if err != nil {
			return kernel.Invalid("Form values must name a field ID.")
		}
		if _, ok := allowed[fieldID]; !ok {
			return kernel.Invalid("A submitted field is not shown on this form.")
		}
		byID[fieldID] = value
	}
	for fieldID, setting := range allowed {
		if setting.Required && isBlankFormValue(byID[fieldID]) {
			label := setting.Label
			if label == "" {
				field, _ := t.Field(fieldID)
				label = field.Name
			}
			return &kernel.InvalidError{Field: fieldID.String(), Reason: "Enter a value for " + label + "."}
		}
	}
	return nil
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
