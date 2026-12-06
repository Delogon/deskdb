package fieldtypes

// M7-D07: the reference field type. A reference points from a reading of a
// time series at one record of a standard table of the same base. Unlike a
// link it lives in the row itself (a uuid column), so it can be a series
// field and part of an index; it keeps no foreign key, so deleting the target
// never blocks, and the reference then reads as a deleted record.

import (
	"encoding/json"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

// Reference is the field type id of a reference field.
const Reference ID = "reference"

// ReferenceOptions are the options of a reference field.
type ReferenceOptions struct {
	// TableID is the standard table whose records the field points at.
	TableID uuid.UUID `json:"tableId"`
}

// ReferenceTarget reads the table a reference field points at.
func ReferenceTarget(options json.RawMessage) (uuid.UUID, bool) {
	var o ReferenceOptions
	if err := decodeOptions(options, &o); err != nil || o.TableID == uuid.Nil {
		return uuid.Nil, false
	}
	return o.TableID, true
}

type referenceType struct{ collaboratorType }

func newReferenceType() Type {
	t := referenceType{collaboratorType{base: newBase(Reference, false)}}
	return t
}

func (referenceType) ID() ID { return Reference }

func (referenceType) ValidateOptions(raw json.RawMessage) (json.RawMessage, error) {
	var o ReferenceOptions
	if err := decodeOptions(raw, &o); err != nil {
		return nil, err
	}
	if o.TableID == uuid.Nil {
		return nil, invalid("Choose the table a reference field points at.")
	}
	return json.Marshal(o)
}

// ValidateValue accepts a record id, or an object with one ({"id": …}).
func (referenceType) ValidateValue(_ json.RawMessage, value json.RawMessage) (json.RawMessage, error) {
	if IsNull(value) {
		return nullJSON, nil
	}
	s, ok := rawString(value)
	if !ok {
		var o struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(value, &o); err != nil {
			return nil, invalid("A reference is the id of a record.")
		}
		s = o.ID
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return nullJSON, nil
	}
	id, err := uuid.Parse(s)
	if err != nil || id == uuid.Nil {
		return nil, invalid("A reference is the id of a record.")
	}
	return json.Marshal(id.String())
}

func (t referenceType) SortParam(options json.RawMessage, value json.RawMessage) (any, error) {
	return defaultSortParam(t, options, value)
}

func (t referenceType) Decode(options json.RawMessage, value any) (json.RawMessage, error) {
	return t.collaboratorType.Decode(options, value)
}

// Filter: is (one record, or any of a list of records), is not, is empty, is
// not empty.
func (t referenceType) Filter(b *sqlbuilder.Builder, options json.RawMessage, col string, op Operator, value json.RawMessage) error {
	if op == OpEq || op == OpNeq {
		var list []string
		if err := json.Unmarshal(value, &list); err == nil {
			ids := make([]uuid.UUID, 0, len(list))
			for _, s := range list {
				id, err := uuid.Parse(strings.TrimSpace(s))
				if err != nil {
					return invalid("The filter value must be record ids.")
				}
				ids = append(ids, id)
			}
			if op == OpEq {
				b.SQL("(").SQL(col).SQL(" = ANY(").Param(ids).SQL("::uuid[]))")
			} else {
				b.SQL("(").SQL(col).SQL(" IS NULL OR NOT (").SQL(col).SQL(" = ANY(").Param(ids).SQL("::uuid[])))")
			}
			return nil
		}
		if s, ok := rawString(value); ok && strings.TrimSpace(s) != "" {
			if _, err := uuid.Parse(strings.TrimSpace(s)); err != nil {
				return invalid("The filter value must be a record id.")
			}
		}
	}
	return t.collaboratorType.Filter(b, options, col, op, value)
}
