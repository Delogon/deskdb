package fieldtypes

import (
	"encoding/json"
	"errors"
	"math/big"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

// Number formats. "integer" stores whole numbers exactly; the others store
// decimals and differ only in how they are shown.
const (
	FormatInteger  = "integer"
	FormatDecimal  = "decimal"
	FormatPercent  = "percent"
	FormatCurrency = "currency"
)

const (
	minPrecision     = 0
	maxPrecision     = 10
	defaultPrecision = 2
	// maxNumberDigits bounds the digits before the decimal point, so a value
	// always fits a numeric column with room to compute with it.
	maxNumberDigits = 28
)

var errMalformedNumber = errors.New("not a decimal number")

type numberOptions struct {
	Format    string `json:"format"`
	Precision int    `json:"precision"`
	// Currency is the ISO 4217 code, set when the format is "currency".
	Currency string `json:"currency,omitempty"`
}

type numberType struct{ base }

func newNumberType() numberType {
	t := numberType{base: newBase(Number, true)}
	t.operators = []Operator{OpEq, OpNeq, OpGt, OpGte, OpLt, OpLte, OpIsEmpty, OpIsNotEmpty}
	return t
}

func (numberType) ColumnDefinition(options json.RawMessage) string {
	if numberFormat(options) == FormatInteger {
		return "bigint"
	}
	return "numeric"
}

func (t numberType) ValidateOptions(raw json.RawMessage) (json.RawMessage, error) {
	var in numberOptions
	if err := decodeOptions(raw, &in); err != nil {
		return nil, err
	}
	switch in.Format {
	case "":
		in.Format = FormatInteger
	case FormatInteger, FormatDecimal, FormatPercent, FormatCurrency:
	default:
		return nil, invalid("Choose a number format: whole number, decimal, percent or currency.")
	}

	if in.Format == FormatInteger {
		in.Precision = 0
		in.Currency = ""
	} else {
		if !hasKey(raw, "precision") {
			in.Precision = defaultPrecision
		}
		if in.Precision < minPrecision || in.Precision > maxPrecision {
			return nil, invalid("The number of decimals must be between %d and %d.", minPrecision, maxPrecision)
		}
		in.Currency = strings.ToUpper(in.Currency)
		if in.Format == FormatCurrency && (len(in.Currency) != 3 || !isUpperAlpha(in.Currency)) {
			return nil, invalid("Choose a currency code such as EUR or USD.")
		}
		if in.Format != FormatCurrency {
			in.Currency = ""
		}
	}
	return json.Marshal(in)
}

// hasKey reports whether a JSON object carries a key. It tells "not sent"
// apart from "sent as zero".
func hasKey(raw json.RawMessage, key string) bool {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	_, present := m[key]
	return present
}

func isUpperAlpha(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 'A' || c > 'Z' {
			return false
		}
	}
	return true
}

func numberFormat(options json.RawMessage) string {
	var o numberOptions
	if err := json.Unmarshal(options, &o); err != nil || o.Format == "" {
		return FormatInteger
	}
	return o.Format
}

func (t numberType) ValidateValue(options json.RawMessage, value json.RawMessage) (json.RawMessage, error) {
	if IsNull(value) {
		return nullJSON, nil
	}
	num, ok := parseJSONNumber(value)
	if !ok {
		return nil, invalid("Enter a number or leave the field empty.")
	}

	if numberFormat(options) == FormatInteger {
		if _, err := strconv.ParseInt(num.String(), 10, 64); err != nil {
			return nil, invalid("Enter a whole number.")
		}
		return json.RawMessage(num.String()), nil
	}

	var o numberOptions
	if err := json.Unmarshal(options, &o); err != nil {
		return nil, err
	}
	rounded, err := roundDecimal(num.String(), o.Precision)
	if err != nil {
		return nil, invalid("The number is too large or not a decimal number.")
	}
	return json.RawMessage(rounded), nil
}

// parseJSONNumber reads a JSON number literal. json.Number is a string type,
// so unmarshalling into it alone would also accept a quoted string; the first
// byte rules that out.
func parseJSONNumber(raw json.RawMessage) (json.Number, bool) {
	if len(raw) == 0 {
		return "", false
	}
	if c := raw[0]; c != '-' && (c < '0' || c > '9') {
		return "", false
	}
	var num json.Number
	if err := json.Unmarshal(raw, &num); err != nil {
		return "", false
	}
	return num, true
}

// roundDecimal rounds a decimal string to places digits after the point, half
// away from zero, and returns it as a JSON number literal. It works on exact
// decimal values, so no digit is ever lost on the way through a float.
func roundDecimal(s string, places int) (string, error) {
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return "", errMalformedNumber
	}
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(places)), nil)
	scaled := new(big.Rat).Mul(r, new(big.Rat).SetInt(scale))

	q, rem := new(big.Int).QuoRem(scaled.Num(), scaled.Denom(), new(big.Int))
	twice := new(big.Int).Abs(rem)
	twice.Lsh(twice, 1)
	if twice.Cmp(scaled.Denom()) >= 0 {
		one := big.NewInt(1)
		if q.Sign() < 0 {
			q.Sub(q, one)
		} else {
			q.Add(q, one)
		}
	}

	negative := q.Sign() < 0
	digits := new(big.Int).Abs(q).String()
	if len(digits) > maxNumberDigits+places {
		return "", errMalformedNumber
	}
	for len(digits) <= places {
		digits = "0" + digits
	}
	out := digits[:len(digits)-places]
	if places > 0 {
		out += "." + digits[len(digits)-places:]
	}
	if negative && strings.Trim(out, "0.") != "" {
		out = "-" + out
	}
	return out, nil
}

func (numberType) Param(options json.RawMessage, value json.RawMessage) (any, error) {
	if IsNull(value) {
		return nil, nil
	}
	if numberFormat(options) == FormatInteger {
		return strconv.ParseInt(string(value), 10, 64)
	}
	// The driver sends a decimal as text, and PostgreSQL parses it into
	// numeric without passing through a float.
	return string(value), nil
}

func (numberType) Decode(_ json.RawMessage, value any) (json.RawMessage, error) {
	switch v := value.(type) {
	case nil:
		return nullJSON, nil
	case int64:
		return json.RawMessage(strconv.FormatInt(v, 10)), nil
	case float64:
		return json.RawMessage(strconv.FormatFloat(v, 'f', -1, 64)), nil
	case string:
		return json.RawMessage(v), nil
	case []byte:
		return json.RawMessage(v), nil
	case json.Number:
		return json.RawMessage(v.String()), nil
	case pgtype.Numeric:
		text, err := v.Value()
		if err != nil {
			return nil, err
		}
		return json.RawMessage(text.(string)), nil
	default:
		return nil, errUnexpected("number", value)
	}
}

func (t numberType) SortParam(options json.RawMessage, value json.RawMessage) (any, error) {
	return defaultSortParam(t, options, value)
}

func (numberType) Filter(b *sqlbuilder.Builder, options json.RawMessage, col string, op Operator, value json.RawMessage) error {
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
		// Empty values are stored as NULL.
		switch op {
		case OpEq:
			b.SQL("(").SQL(col).SQL(" IS NULL)")
		case OpNeq:
			b.SQL("(").SQL(col).SQL(" IS NOT NULL)")
		default:
			return invalid("This comparison needs a number.")
		}
		return nil
	}

	num, ok := parseJSONNumber(value)
	if !ok {
		return invalid("The filter value must be a number.")
	}
	if numberFormat(options) != FormatInteger {
		// Verify the number is a valid finite decimal before casting in SQL.
		if len(num) > 64 {
			return invalid("The filter value must be a number.")
		}
		if _, ok := new(big.Rat).SetString(num.String()); !ok {
			return invalid("The filter value must be a number.")
		}
	}

	param, err := numberType{}.Param(options, json.RawMessage(num.String()))
	if err != nil {
		return invalid("The filter value must be a number.")
	}
	b.SQL("(").SQL(col)
	if op == OpNeq {
		b.SQL(" IS DISTINCT FROM ")
	} else {
		b.SQL(" " + orderSymbols[op] + " ")
	}
	b.Param(param)
	if numberFormat(options) != FormatInteger {
		// Keep the comparison in exact arithmetic.
		b.SQL("::numeric")
	}
	b.SQL(")")
	return nil
}
