package fieldtypes

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

var errBadUUID = errors.New("not a uuid")

type collaboratorType struct{ base }

func newCollaboratorType() Type {
	return collaboratorType{base: newBase(Collaborator, true)}
}

func (collaboratorType) ColumnDefinition(json.RawMessage) string { return "uuid" }

func (collaboratorType) ValidateOptions(json.RawMessage) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

func (collaboratorType) ValidateValue(_ json.RawMessage, value json.RawMessage) (json.RawMessage, error) {
	if IsNull(value) {
		return nullJSON, nil
	}
	s, ok := rawString(value)
	if !ok {
		return nil, invalid("Choose a collaborator or leave the field empty.")
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return nullJSON, nil
	}
	id, err := uuid.Parse(s)
	if err != nil || id == uuid.Nil {
		return nil, invalid("Choose a valid collaborator.")
	}
	return json.Marshal(id.String())
}

func (collaboratorType) Param(_ json.RawMessage, value json.RawMessage) (any, error) {
	if IsNull(value) {
		return nil, nil
	}
	s, ok := rawString(value)
	if !ok {
		return nil, errBadUUID
	}
	id, err := uuid.Parse(s)
	if err != nil || id == uuid.Nil {
		return nil, errBadUUID
	}
	return id, nil
}

func (collaboratorType) Decode(_ json.RawMessage, value any) (json.RawMessage, error) {
	switch v := value.(type) {
	case nil:
		return nullJSON, nil
	case uuid.UUID:
		return json.Marshal(v.String())
	case [16]byte:
		return json.Marshal(uuid.UUID(v).String())
	case pgtype.UUID:
		if !v.Valid {
			return nullJSON, nil
		}
		return json.Marshal(uuid.UUID(v.Bytes).String())
	case string:
		id, err := uuid.Parse(v)
		if err != nil {
			return nil, err
		}
		return json.Marshal(id.String())
	case []byte:
		var id uuid.UUID
		var err error
		if len(v) == 16 {
			id, err = uuid.FromBytes(v)
		} else {
			id, err = uuid.Parse(string(v))
		}
		if err != nil {
			return nil, err
		}
		return json.Marshal(id.String())
	default:
		return nil, errUnexpected("collaborator", value)
	}
}

func (t collaboratorType) SortParam(options json.RawMessage, value json.RawMessage) (any, error) {
	return defaultSortParam(t, options, value)
}

func (collaboratorType) Filter(b *sqlbuilder.Builder, _ json.RawMessage, col string, op Operator, value json.RawMessage) error {
	switch op {
	case OpIsEmpty:
		b.SQL("(").SQL(col).SQL(" IS NULL)")
		return nil
	case OpIsNotEmpty:
		b.SQL("(").SQL(col).SQL(" IS NOT NULL)")
		return nil
	case OpEq, OpNeq:
	default:
		return errUnsupported(op)
	}

	if IsNull(value) || isEmptyString(value) {
		if op == OpEq {
			b.SQL("(").SQL(col).SQL(" IS NULL)")
		} else {
			b.SQL("(").SQL(col).SQL(" IS NOT NULL)")
		}
		return nil
	}

	s, ok := rawString(value)
	if !ok {
		return invalid("The filter value must be a collaborator ID.")
	}
	id, err := uuid.Parse(strings.TrimSpace(s))
	if err != nil || id == uuid.Nil {
		return invalid("The filter value must be a collaborator ID.")
	}

	b.SQL("(").SQL(col)
	if op == OpEq {
		b.SQL(" = ")
	} else {
		b.SQL(" IS DISTINCT FROM ")
	}
	b.Param(id).SQL(")")
	return nil
}

// systemUserType is a read-only field backed by a system column (created_by or
// updated_by) that records a user UUID.
type systemUserType struct{ base }

func newSystemUserType(id ID) Type {
	return systemUserType{base: newBase(id, true)}
}

func (systemUserType) IsSystem() bool                          { return true }
func (systemUserType) Virtual() bool                           { return true }
func (systemUserType) ColumnDefinition(json.RawMessage) string { return "" }
func (systemUserType) ReadOnly() bool                          { return true }

func (systemUserType) ValidateValue(_ json.RawMessage, value json.RawMessage) (json.RawMessage, error) {
	if IsNull(value) {
		return nullJSON, nil
	}
	return nil, invalid("This field is filled in automatically and cannot be set.")
}

func (systemUserType) Param(json.RawMessage, json.RawMessage) (any, error) { return nil, nil }

func (systemUserType) Decode(_ json.RawMessage, value any) (json.RawMessage, error) {
	return collaboratorType{}.Decode(nil, value)
}

func (systemUserType) SortParam(_ json.RawMessage, value json.RawMessage) (any, error) {
	return defaultSortParam(collaboratorType{}, nil, value)
}

func (systemUserType) Filter(b *sqlbuilder.Builder, _ json.RawMessage, col string, op Operator, value json.RawMessage) error {
	return collaboratorType{}.Filter(b, nil, col, op, value)
}
