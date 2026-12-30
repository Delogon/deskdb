package fieldtypes

import (
	"bytes"
	"encoding/json"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

// LookupOptions identifies both dependencies by stable id. Mode controls how
// values from the linked records are combined.
type LookupOptions struct {
	LinkFieldID   uuid.UUID       `json:"linkFieldId"`
	TargetFieldID uuid.UUID       `json:"targetFieldId"`
	Mode          string          `json:"mode"`
	TargetType    ID              `json:"targetType,omitempty"`
	TargetOptions json.RawMessage `json:"targetOptions,omitempty"`
}

type lookupType struct{ base }

func newLookupType() lookupType {
	t := lookupType{base: newBase(Lookup, false)}
	t.operators = nil
	return t
}

func (lookupType) Virtual() bool                           { return true }
func (lookupType) ReadOnly() bool                          { return true }
func (lookupType) ColumnDefinition(json.RawMessage) string { return "" }

func (lookupType) ValidateOptions(raw json.RawMessage) (json.RawMessage, error) {
	var cfg LookupOptions
	if err := decodeOptions(raw, &cfg); err != nil {
		return nil, err
	}
	if cfg.LinkFieldID == uuid.Nil || cfg.TargetFieldID == uuid.Nil {
		return nil, invalid("Choose a link and a target field.")
	}
	switch cfg.Mode {
	case "first", "last", "count", "join":
	default:
		return nil, invalid("Choose first, last, count or join.")
	}
	// Result metadata is derived from the target, never trusted from a client.
	cfg.TargetType, cfg.TargetOptions = "", nil
	return json.Marshal(cfg)
}

func (lookupType) Prepare(raw json.RawMessage, self FieldRef, fields []FieldRef) (json.RawMessage, error) {
	var cfg LookupOptions
	if err := decodeOptions(raw, &cfg); err != nil {
		return nil, err
	}
	target, err := prepareLookup(cfg, self, fields)
	if err != nil {
		return nil, err
	}
	cfg.TargetType, cfg.TargetOptions = target.Type, target.Options
	return json.Marshal(cfg)
}

func (lookupType) Dependencies(raw json.RawMessage) (Dependencies, error) {
	var cfg LookupOptions
	if err := decodeOptions(raw, &cfg); err != nil {
		return Dependencies{}, err
	}
	return Dependencies{Fields: []uuid.UUID{cfg.LinkFieldID, cfg.TargetFieldID}}, nil
}

func (lookupType) Revalidate(raw json.RawMessage, self FieldRef, _ uuid.UUID, fields []FieldRef) error {
	var cfg LookupOptions
	if err := decodeOptions(raw, &cfg); err != nil {
		return err
	}
	target, err := prepareLookup(cfg, self, fields)
	if err != nil {
		return err
	}
	if !cfg.sameTarget(target) {
		return invalid("The target field's type or options changed.")
	}
	return nil
}

func (lookupType) ValidateValue(_ json.RawMessage, value json.RawMessage) (json.RawMessage, error) {
	if IsNull(value) {
		return nullJSON, nil
	}
	return nil, invalid("A lookup is read only.")
}
func (lookupType) Param(json.RawMessage, json.RawMessage) (any, error) {
	return nil, invalid("A lookup has no stored value.")
}
func (lookupType) Decode(_ json.RawMessage, value any) (json.RawMessage, error) {
	return json.Marshal(value)
}
func (lookupType) SortParam(json.RawMessage, json.RawMessage) (any, error) {
	return nil, invalid("A lookup cannot be sorted.")
}
func (lookupType) Filter(_ *sqlbuilder.Builder, _ json.RawMessage, _ string, _ Operator, _ json.RawMessage) error {
	return invalid("A lookup cannot be filtered.")
}

// sameTarget reports whether the target still gives the values it gave when
// the field was saved. A formula may be rewritten as long as its result keeps
// its type; the text stored here is then the older one, which nothing reads.
func (cfg LookupOptions) sameTarget(target FieldRef) bool {
	if cfg.TargetType != target.Type {
		return false
	}
	if target.Type != Formula {
		return bytes.Equal(cfg.TargetOptions, target.Options)
	}
	var was, is FormulaOptions
	return json.Unmarshal(cfg.TargetOptions, &was) == nil && json.Unmarshal(target.Options, &is) == nil &&
		was.ResultType == is.ResultType
}

// prepareLookup is shared by the lookup and future rollup types. It resolves
// references against one snapshot of the base's live field metadata.
func prepareLookup(options LookupOptions, self FieldRef, fields []FieldRef) (FieldRef, error) {
	var link, target FieldRef
	for _, field := range fields {
		if field.ID == options.LinkFieldID {
			link = field
		}
		if field.ID == options.TargetFieldID {
			target = field
		}
	}
	if link.ID == uuid.Nil || link.TableID != self.TableID || link.Type != Link {
		return FieldRef{}, invalid("Choose a link field from this table.")
	}
	var cfg api.LinkFieldOptions
	if err := json.Unmarshal(link.Options, &cfg); err != nil {
		return FieldRef{}, invalid("The link field has invalid options.")
	}
	if target.ID == uuid.Nil || target.TableID != cfg.TargetTableID {
		return FieldRef{}, invalid("Choose a field from the linked table.")
	}
	return target, nil
}
