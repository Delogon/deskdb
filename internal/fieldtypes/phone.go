package fieldtypes

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

const maxPhoneRunes = 40

type phoneType struct{ base }

func newPhoneType() Type {
	t := phoneType{base: newBase(Phone, true)}
	t.operators = textOperators
	return t
}

func (phoneType) ColumnDefinition(json.RawMessage) string { return "text" }

func (phoneType) ValidateOptions(json.RawMessage) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

func (phoneType) ValidateValue(_ json.RawMessage, value json.RawMessage) (json.RawMessage, error) {
	if IsNull(value) {
		return nullJSON, nil
	}
	s, ok := rawString(value)
	if !ok {
		return nil, invalid("Enter a phone number or leave the field empty.")
	}
	s = strings.TrimSpace(stripNUL(s))
	if s == "" {
		return nullJSON, nil
	}
	if utf8.RuneCountInString(s) > maxPhoneRunes || !looksLikePhone(s) {
		return nil, invalid("Enter a phone number or leave the field empty.")
	}
	return json.Marshal(s)
}

func looksLikePhone(s string) bool {
	hasDigit := false
	for _, r := range s {
		if r >= '0' && r <= '9' {
			hasDigit = true
			continue
		}
		switch r {
		case '+', '-', '(', ')', '.', ' ', 'x', 'X', '#', '*':
		default:
			return false
		}
	}
	return hasDigit
}

func (phoneType) Param(options json.RawMessage, value json.RawMessage) (any, error) {
	return textType{}.Param(options, value)
}

func (phoneType) Decode(options json.RawMessage, value any) (json.RawMessage, error) {
	return textType{}.Decode(options, value)
}

func (t phoneType) SortParam(options json.RawMessage, value json.RawMessage) (any, error) {
	return defaultSortParam(t, options, value)
}

func (phoneType) Filter(b *sqlbuilder.Builder, options json.RawMessage, col string, op Operator, value json.RawMessage) error {
	return textType{}.Filter(b, options, col, op, value)
}
