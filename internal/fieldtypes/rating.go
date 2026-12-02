package fieldtypes

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

const (
	minRatingMax      = 1
	maxRatingMax      = 10
	defaultRatingMax  = 5
	defaultRatingIcon = "star"
)

type ratingOptions struct {
	Max  int    `json:"max"`
	Icon string `json:"icon"`
}

type ratingType struct{ base }

func newRatingType() Type {
	t := ratingType{base: newBase(Rating, true)}
	t.operators = []Operator{OpEq, OpNeq, OpGt, OpGte, OpLt, OpLte, OpIsEmpty, OpIsNotEmpty}
	return t
}

func (ratingType) ColumnDefinition(json.RawMessage) string { return "smallint" }

func (ratingType) ValidateOptions(raw json.RawMessage) (json.RawMessage, error) {
	var in ratingOptions
	if err := decodeOptions(raw, &in); err != nil {
		return nil, err
	}
	if !hasKey(raw, "max") {
		in.Max = defaultRatingMax
	}
	if in.Max < minRatingMax || in.Max > maxRatingMax {
		return nil, invalid("The maximum rating must be between %d and %d.", minRatingMax, maxRatingMax)
	}
	switch in.Icon {
	case "":
		in.Icon = defaultRatingIcon
	case "star", "heart", "thumbsUp", "flag", "flame":
	default:
		return nil, invalid("Choose a rating icon: star, heart, thumbsUp, flag or flame.")
	}
	return json.Marshal(in)
}

func ratingMax(options json.RawMessage) int {
	var o ratingOptions
	if err := json.Unmarshal(options, &o); err != nil || o.Max < minRatingMax || o.Max > maxRatingMax {
		return defaultRatingMax
	}
	return o.Max
}

func (ratingType) ValidateValue(options json.RawMessage, value json.RawMessage) (json.RawMessage, error) {
	if IsNull(value) {
		return nullJSON, nil
	}
	max := ratingMax(options)
	num, ok := parseJSONNumber(value)
	if !ok {
		return nil, invalid("Enter a rating between 1 and %d or leave the field empty.", max)
	}
	v, err := strconv.ParseInt(num.String(), 10, 16)
	if err != nil || v < 1 || int(v) > max {
		return nil, invalid("Enter a rating between 1 and %d or leave the field empty.", max)
	}
	return json.RawMessage(strconv.FormatInt(v, 10)), nil
}

func (ratingType) Param(_ json.RawMessage, value json.RawMessage) (any, error) {
	if IsNull(value) {
		return nil, nil
	}
	v, err := strconv.ParseInt(string(value), 10, 16)
	if err != nil {
		return nil, err
	}
	return int16(v), nil
}

func (ratingType) Decode(_ json.RawMessage, value any) (json.RawMessage, error) {
	switch v := value.(type) {
	case nil:
		return nullJSON, nil
	case int16:
		return json.RawMessage(strconv.FormatInt(int64(v), 10)), nil
	case int32:
		return json.RawMessage(strconv.FormatInt(int64(v), 10)), nil
	case int64:
		return json.RawMessage(strconv.FormatInt(v, 10)), nil
	case int:
		return json.RawMessage(strconv.Itoa(v)), nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, errUnexpected("rating", value)
		}
		return json.RawMessage(strconv.FormatFloat(v, 'f', -1, 64)), nil
	case json.Number:
		return json.RawMessage(v.String()), nil
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 16)
		if err != nil {
			return nil, errUnexpected("rating", value)
		}
		return json.RawMessage(strconv.FormatInt(n, 10)), nil
	case []byte:
		n, err := strconv.ParseInt(strings.TrimSpace(string(v)), 10, 16)
		if err != nil {
			return nil, errUnexpected("rating", value)
		}
		return json.RawMessage(strconv.FormatInt(n, 10)), nil
	default:
		return nil, errUnexpected("rating", value)
	}
}

func (t ratingType) SortParam(options json.RawMessage, value json.RawMessage) (any, error) {
	return defaultSortParam(t, options, value)
}

func (ratingType) Filter(b *sqlbuilder.Builder, _ json.RawMessage, col string, op Operator, value json.RawMessage) error {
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
			return invalid("This comparison needs a rating.")
		}
		return nil
	}

	num, ok := parseJSONNumber(value)
	if !ok {
		return invalid("The filter value must be a whole number.")
	}
	v, err := strconv.ParseInt(num.String(), 10, 16)
	if err != nil {
		return invalid("The filter value must be a whole number.")
	}

	b.SQL("(").SQL(col)
	if op == OpNeq {
		b.SQL(" IS DISTINCT FROM ")
	} else {
		b.SQL(" " + orderSymbols[op] + " ")
	}
	b.Param(int16(v)).SQL(")")
	return nil
}
