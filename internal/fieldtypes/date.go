package fieldtypes

import (
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

var datePattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// dateType is a day without a time and without a time zone. "2026-01-02" is
// the same day wherever it is read.
type dateType struct{ base }

func newDateType() dateType {
	t := dateType{base: newBase(Date, true)}
	t.operators = []Operator{OpEq, OpNeq, OpGt, OpGte, OpLt, OpLte, OpIsEmpty, OpIsNotEmpty}
	return t
}

func (dateType) ColumnDefinition(json.RawMessage) string { return "date" }

func (dateType) ValidateValue(_ json.RawMessage, value json.RawMessage) (json.RawMessage, error) {
	if IsNull(value) {
		return nullJSON, nil
	}
	s, ok := rawString(value)
	if !ok {
		return nil, invalid("Enter a date or leave the field empty.")
	}
	if _, err := parseDate(s); err != nil {
		return nil, invalid("Enter a date in the form YYYY-MM-DD.")
	}
	return json.Marshal(s)
}

func parseDate(s string) (time.Time, error) {
	if !datePattern.MatchString(s) {
		return time.Time{}, errBadDate
	}
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return time.Time{}, errBadDate
	}
	return t, nil
}

var errBadDate = errors.New("not a calendar date")

func (dateType) Param(_ json.RawMessage, value json.RawMessage) (any, error) {
	if IsNull(value) {
		return nil, nil
	}
	s, ok := rawString(value)
	if !ok {
		return nil, errBadDate
	}
	t, err := parseDate(s)
	if err != nil {
		return nil, err
	}
	return t, nil
}

func (dateType) Decode(_ json.RawMessage, value any) (json.RawMessage, error) {
	switch v := value.(type) {
	case nil:
		return nullJSON, nil
	case time.Time:
		return json.Marshal(v.Format(time.DateOnly))
	case string:
		if _, err := parseDate(v); err != nil {
			return nil, err
		}
		return json.Marshal(v)
	case []byte:
		return dateType{}.Decode(nil, string(v))
	default:
		return nil, errUnexpected("date", value)
	}
}

func (t dateType) SortParam(options json.RawMessage, value json.RawMessage) (any, error) {
	return defaultSortParam(t, options, value)
}

func (dateType) Filter(b *sqlbuilder.Builder, _ json.RawMessage, col string, op Operator, value json.RawMessage) error {
	return timeFilter(b, col, op, value, dateType{}.Param)
}

// dateTimeType is a moment in time. It is stored in UTC and exchanged in
// RFC 3339, so a value means the same instant everywhere.
type dateTimeType struct{ base }

func newDateTimeType() dateTimeType {
	t := dateTimeType{base: newBase(DateTime, true)}
	t.operators = []Operator{OpEq, OpNeq, OpGt, OpGte, OpLt, OpLte, OpIsEmpty, OpIsNotEmpty}
	return t
}

func (dateTimeType) ColumnDefinition(json.RawMessage) string { return "timestamptz" }

func (dateTimeType) ValidateValue(_ json.RawMessage, value json.RawMessage) (json.RawMessage, error) {
	if IsNull(value) {
		return nullJSON, nil
	}
	t, err := parseMoment(rawString(value))
	if err != nil {
		return nil, invalid("Enter a date and time such as 2026-01-02T15:04:00Z.")
	}
	return json.Marshal(formatMoment(t))
}

func parseMoment(s string, ok bool) (time.Time, error) {
	if !ok {
		return time.Time{}, errBadMoment
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, errBadMoment
	}
	return t.UTC(), nil
}

var errBadMoment = errors.New("not a date and time")

// formatMoment writes an instant without trailing zeros in the fraction.
func formatMoment(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func (dateTimeType) Param(_ json.RawMessage, value json.RawMessage) (any, error) {
	if IsNull(value) {
		return nil, nil
	}
	s, ok := rawString(value)
	t, err := parseMoment(s, ok)
	if err != nil {
		return nil, err
	}
	return t, nil
}

func (dateTimeType) Decode(_ json.RawMessage, value any) (json.RawMessage, error) {
	switch v := value.(type) {
	case nil:
		return nullJSON, nil
	case time.Time:
		return json.Marshal(formatMoment(v))
	case string:
		t, err := parseMoment(v, true)
		if err != nil {
			return nil, err
		}
		return json.Marshal(formatMoment(t))
	case []byte:
		return dateTimeType{}.Decode(nil, string(v))
	default:
		return nil, errUnexpected("date and time", value)
	}
}

func (t dateTimeType) SortParam(options json.RawMessage, value json.RawMessage) (any, error) {
	return defaultSortParam(t, options, value)
}

func (dateTimeType) Filter(b *sqlbuilder.Builder, _ json.RawMessage, col string, op Operator, value json.RawMessage) error {
	return timeFilter(b, col, op, value, dateTimeType{}.Param)
}

// timeFilter is shared by both time types: their values are all instants.
func timeFilter(b *sqlbuilder.Builder, col string, op Operator, value json.RawMessage, param func(json.RawMessage, json.RawMessage) (any, error)) error {
	switch op {
	case OpIsEmpty:
		b.SQL("(").SQL(col).SQL(" IS NULL)")
		return nil
	case OpIsNotEmpty:
		b.SQL("(").SQL(col).SQL(" IS NOT NULL)")
		return nil
	case OpEq, OpNeq, OpGt, OpGte, OpLt, OpLte:
	default:
		return errUnsupported(op)
	}

	if IsNull(value) {
		switch op {
		case OpEq:
			b.SQL("(").SQL(col).SQL(" IS NULL)")
		case OpNeq:
			b.SQL("(").SQL(col).SQL(" IS NOT NULL)")
		default:
			return invalid("This comparison needs a date.")
		}
		return nil
	}
	v, err := param(nil, value)
	if err != nil {
		return invalid("The filter value must be a date.")
	}
	b.SQL("(").SQL(col)
	if op == OpNeq {
		b.SQL(" IS DISTINCT FROM ")
	} else {
		b.SQL(" " + orderSymbols[op] + " ")
	}
	b.Param(v).SQL(")")
	return nil
}
