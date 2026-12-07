package fieldtypes

import (
	"encoding/json"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

type attachmentType struct{ base }

func newAttachmentType() attachmentType {
	t := attachmentType{base: newBase(Attachment, false)}
	t.operators = []Operator{OpIsEmpty, OpIsNotEmpty}
	return t
}

func (attachmentType) ReadOnly() bool    { return true }
func (attachmentType) SetByUpload() bool { return true }

func (attachmentType) ColumnDefinition(json.RawMessage) string { return "jsonb" }

func (attachmentType) ValidateValue(_ json.RawMessage, value json.RawMessage) (json.RawMessage, error) {
	if IsNull(value) {
		return nullJSON, nil
	}
	var files []api.Attachment
	if err := json.Unmarshal(value, &files); err != nil {
		return nil, invalid("The attachment list is not valid.")
	}
	if len(files) == 0 {
		return nullJSON, nil
	}
	for _, file := range files {
		if file.ID == uuid.Nil || file.Name == "" || file.ContentType == "" || file.Size < 1 {
			return nil, invalid("The attachment metadata is not valid.")
		}
	}
	return json.Marshal(files)
}

func (t attachmentType) Decode(options json.RawMessage, value any) (json.RawMessage, error) {
	switch raw := value.(type) {
	case []byte:
		return t.ValidateValue(options, raw)
	case string:
		return t.ValidateValue(options, []byte(raw))
	default:
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		return t.ValidateValue(options, encoded)
	}
}

func (attachmentType) Param(_ json.RawMessage, value json.RawMessage) (any, error) {
	if IsNull(value) {
		return nil, nil
	}
	return value, nil
}

func (t attachmentType) SortParam(options, value json.RawMessage) (any, error) {
	return defaultSortParam(t, options, value)
}

func (attachmentType) Filter(b *sqlbuilder.Builder, _ json.RawMessage, column string, operator Operator, _ json.RawMessage) error {
	switch operator {
	case OpIsEmpty:
		b.SQL(column).SQL(" IS NULL")
	case OpIsNotEmpty:
		b.SQL(column).SQL(" IS NOT NULL")
	default:
		return invalid("Attachments can be filtered by whether they are empty.")
	}
	return nil
}
