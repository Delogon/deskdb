package pages

import (
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// The bounds of a variable's value.
const (
	maxVariableText    = 1000
	maxVariableOptions = 50
	maxVariableDigits  = 100
)

var dayPattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// variableForms says in words what a value of each type looks like.
var variableForms = map[string]string{
	VarText:      "text of at most 1000 characters",
	VarNumber:    "a number",
	VarCheckbox:  "true or false",
	VarDate:      "a date such as 2026-01-31",
	VarDateRange: `a range such as {"from": "2026-01-01", "to": "2026-01-31"}, where one end may be absent`,
	VarSelect:    "the id of an option, or a list of them",
	VarPerson:    `the id of a member, or "me" for whoever looks`,
	VarRecord:    "the id of a record",
}

// variableValue checks the form of a value against the variable's type and
// returns it in its normal form. Nil with ok true is an unset variable: null,
// an empty text or an empty list. Whether an option or a record exists is not
// checked here.
func variableValue(typ string, raw json.RawMessage) (value json.RawMessage, ok bool) {
	var v any
	if len(raw) == 0 {
		return nil, true
	}
	if err := kernel.Unmarshal(raw, &v); err != nil {
		return nil, false
	}
	if v == nil || v == "" {
		return nil, true
	}
	text, isText := v.(string)
	switch typ {
	case VarText:
		ok = isText && utf8.RuneCountInString(text) <= maxVariableText && !strings.Contains(text, "\x00")
	case VarNumber:
		number, isNumber := v.(json.Number)
		f, err := strconv.ParseFloat(number.String(), 64)
		ok = isNumber && err == nil && !math.IsInf(f, 0) && len(number) <= maxVariableDigits
	case VarCheckbox:
		_, ok = v.(bool)
	case VarDate:
		ok = isText && isDay(text)
	case VarDateRange:
		return rangeValue(v)
	case VarSelect:
		if isText {
			ok = utf8.RuneCountInString(text) <= maxVariableText
			break
		}
		return optionValues(v)
	case VarPerson, VarRecord:
		if typ == VarPerson && text == VarMe {
			ok = true // who that is, is decided for each viewer
			break
		}
		id, err := uuid.Parse(text)
		if ok = isText && err == nil && id != uuid.Nil; ok {
			v = id.String()
		}
	}
	if !ok {
		return nil, false
	}
	return encode(v)
}

func encode(v any) (json.RawMessage, bool) {
	raw, err := json.Marshal(v)
	return raw, err == nil
}

// isDay reports whether text is a day of the calendar that PostgreSQL and
// RFC 3339 can both write, with the day after it.
func isDay(text string) bool {
	if !dayPattern.MatchString(text) {
		return false
	}
	day, err := time.Parse(time.DateOnly, text)
	return err == nil && day.Year() >= 1 && day.Year() < 9999
}

func rangeValue(v any) (json.RawMessage, bool) {
	ends, ok := v.(map[string]any)
	if !ok {
		return nil, false
	}
	var span dateRange
	for key, end := range ends {
		if end == nil || end == "" {
			continue
		}
		day, isText := end.(string)
		if !isText || !isDay(day) {
			return nil, false
		}
		switch key {
		case "from":
			span.From = day
		case "to":
			span.To = day
		default:
			return nil, false
		}
	}
	if span == (dateRange{}) {
		return nil, true
	}
	return encode(span)
}

func optionValues(v any) (json.RawMessage, bool) {
	list, ok := v.([]any)
	if !ok || len(list) > maxVariableOptions {
		return nil, false
	}
	if len(list) == 0 {
		return nil, true
	}
	ids := make([]string, 0, len(list))
	for _, item := range list {
		id, isText := item.(string)
		if !isText || id == "" {
			return nil, false
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return encode(ids)
}

// areOptions reports whether a checked value of a select variable names only
// options of the field.
func areOptions(field tables.Field, value json.RawMessage) bool {
	var ids []string
	if json.Unmarshal(value, &ids) != nil {
		ids = make([]string, 1)
		if json.Unmarshal(value, &ids[0]) != nil {
			return false
		}
	}
	options, err := fieldtypes.SelectOptionsOf(field.Options)
	if err != nil {
		return false
	}
	for _, id := range ids {
		if _, ok := options.ByID(id); !ok {
			return false
		}
	}
	return true
}

// checkDefault finds what is wrong with a variable's default. field is the
// field of a select variable.
func checkDefault(v Variable, field tables.Field) (code, message string) {
	value, ok := variableValue(v.Type, v.Default)
	switch {
	case !ok:
		return CodeVarType, "its default must be " + variableForms[v.Type] + "."
	case value != nil && v.Type == VarSelect && !areOptions(field, value):
		return CodeVarDefault, "its default is not an option of the field \"" + field.Name + "\". Choose one of the field's options."
	}
	return "", ""
}

// samples gives every variable a value of its type, so that a condition on a
// variable can be checked before anybody has set one.
func samples(vars map[string]Variable, schema *Schema) binder {
	const day, moment = "2026-01-31", "2026-01-31T12:00:00Z"
	id := `"` + uuid.Max.String() + `"`
	b := binder{vars: Values{}, types: map[string]string{},
		days: map[string]daySpan{day: {start: "2026-01-31T00:00:00Z", end: "2026-02-01T00:00:00Z"}}}
	for name, v := range vars {
		b.types[name] = v.Type
		sample := map[string]string{
			VarText: `"a"`, VarNumber: `1`, VarCheckbox: `true`, VarDate: `"` + day + `"`,
			VarDateRange: `{"from":"` + day + `","to":"` + day + `"}`, VarPerson: id, VarRecord: id,
		}[v.Type]
		if name == VarNow {
			sample = `"` + moment + `"`
		}
		if v.Type == VarSelect && v.TableID != nil && v.FieldID != nil {
			field, _ := schema.Tables[*v.TableID].Field(*v.FieldID)
			if options, err := fieldtypes.SelectOptionsOf(field.Options); err == nil && len(options) > 0 {
				raw, _ := encode(options[0].ID)
				sample = string(raw)
			}
		}
		if sample != "" {
			b.vars[name] = json.RawMessage(sample)
		}
	}
	return b
}
