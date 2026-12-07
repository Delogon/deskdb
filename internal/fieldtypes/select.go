package fieldtypes

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/kernel"
)

// SelectOption is one choice of a select field. Values of the field are
// option ids, so renaming an option never touches a stored value.
type SelectOption struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

type selectOptions struct {
	Options []SelectOption `json:"options"`
}

// SelectOptions is the decoded option list of a select field.
type SelectOptions []SelectOption

// SelectOptionsOf decodes the options of a select field as the server stores
// them. Empty or null options give an empty list. It is the one decoder for
// field.Options of single and multiple select fields.
func SelectOptionsOf(raw json.RawMessage) (SelectOptions, error) {
	var in selectOptions
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	return in.Options, nil
}

// ByID returns the option with this id.
func (o SelectOptions) ByID(id string) (SelectOption, bool) {
	for _, opt := range o {
		if opt.ID == id {
			return opt, true
		}
	}
	return SelectOption{}, false
}

// Names returns the option names in their order.
func (o SelectOptions) Names() []string {
	out := make([]string, len(o))
	for i, opt := range o {
		out[i] = opt.Name
	}
	return out
}

// Resolve finds the option a client named: an exact name first, then a name
// that differs only in letter case, then an option id. Names are unique in a
// field, ignoring case, so the answer is never ambiguous.
func (o SelectOptions) Resolve(label string) (SelectOption, bool) {
	for _, opt := range o {
		if opt.Name == label {
			return opt, true
		}
	}
	for _, opt := range o {
		if strings.EqualFold(opt.Name, label) {
			return opt, true
		}
	}
	return o.ByID(label)
}

const (
	maxSelectOptions = 500
	maxOptionName    = 100
)

var optionIDPattern = regexp.MustCompile(`^[a-z0-9]{8,20}$`)

// validateSelectOptions checks the options of a select field and returns them
// in normal form. New options, which arrive without an id, get one.
func validateSelectOptions(raw json.RawMessage) (json.RawMessage, error) {
	var in selectOptions
	if err := decodeOptions(raw, &in); err != nil {
		return nil, err
	}
	if len(in.Options) > maxSelectOptions {
		return nil, invalid("A select field can have at most %d options.", maxSelectOptions)
	}

	ids := make(map[string]bool, len(in.Options))
	names := make(map[string]bool, len(in.Options))
	for i := range in.Options {
		o := &in.Options[i]
		o.Name = strings.TrimSpace(o.Name)
		if o.Name == "" || utf8.RuneCountInString(o.Name) > maxOptionName {
			return nil, invalid("Every option needs a name of at most %d characters.", maxOptionName)
		}
		if o.ID == "" {
			id, err := kernel.NewShortID(10)
			if err != nil {
				return nil, err
			}
			o.ID = id
		} else if !optionIDPattern.MatchString(o.ID) {
			return nil, invalid("Option ids are assigned by the server. Leave the id empty for a new option.")
		}
		if ids[o.ID] {
			return nil, invalid("An option id is used twice.")
		}
		ids[o.ID] = true

		name := strings.ToLower(o.Name)
		if names[name] {
			return nil, invalid("Two options have the same name: \"%s\".", o.Name)
		}
		names[name] = true

		o.Color = strings.ToLower(strings.TrimSpace(o.Color))
		if o.Color != "" && !hexColor.MatchString(o.Color) {
			return nil, invalid("Option colours must be written as #rrggbb.")
		}
	}
	if in.Options == nil {
		in.Options = []SelectOption{}
	}
	return json.Marshal(in)
}

func optionIDs(options json.RawMessage) []string {
	var o selectOptions
	if err := json.Unmarshal(options, &o); err != nil {
		return nil
	}
	ids := make([]string, 0, len(o.Options))
	for _, opt := range o.Options {
		ids = append(ids, opt.ID)
	}
	return ids
}

func isOption(options json.RawMessage, id string) bool {
	for _, candidate := range optionIDs(options) {
		if candidate == id {
			return true
		}
	}
	return false
}

// singleSelectType stores exactly one option id, or NULL for none.
type singleSelectType struct{ base }

func newSingleSelectType() *singleSelectType {
	return &singleSelectType{base: newBase(SingleSelect, true)}
}

func (*singleSelectType) ColumnDefinition(json.RawMessage) string { return "text" }

func (*singleSelectType) ValidateOptions(raw json.RawMessage) (json.RawMessage, error) {
	return validateSelectOptions(raw)
}

func (*singleSelectType) ValidateValue(options json.RawMessage, value json.RawMessage) (json.RawMessage, error) {
	if IsNull(value) {
		return nullJSON, nil
	}
	id, ok := rawString(value)
	if !ok || !isOption(options, id) {
		return nil, invalid("Choose one of the field's options.")
	}
	return json.Marshal(id)
}

func (*singleSelectType) Param(_ json.RawMessage, value json.RawMessage) (any, error) {
	var id *string
	if err := json.Unmarshal(value, &id); err != nil {
		return nil, err
	}
	return id, nil
}

func (*singleSelectType) Decode(_ json.RawMessage, value any) (json.RawMessage, error) {
	return textType{}.Decode(nil, value)
}

// SortExpression orders values the way the options are listed. A value that is
// not a known option sorts last.
func (*singleSelectType) SortExpression(options json.RawMessage, col string) (string, []any) {
	ids := optionIDs(options)
	if len(ids) == 0 {
		return "array_position(ARRAY[]::text[], " + col + ")", nil
	}
	return "array_position(ARRAY[" + placeholders(len(ids)) + "]::text[], " + col + ")", toAny(ids)
}

// SortParam turns an option id into its 1-based position in the option list,
// matching the integer that SortExpression produces.
func (*singleSelectType) SortParam(options json.RawMessage, value json.RawMessage) (any, error) {
	if IsNull(value) {
		return nil, nil
	}
	id, ok := rawString(value)
	if !ok {
		return nil, invalid("Choose one of the field's options.")
	}
	for i, candidate := range optionIDs(options) {
		if candidate == id {
			return int32(i + 1), nil
		}
	}
	return nil, invalid("Choose one of the field's options.")
}

func (*singleSelectType) Filter(b *sqlbuilder.Builder, options json.RawMessage, col string, op Operator, value json.RawMessage) error {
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
	if IsNull(value) {
		if op == OpEq {
			b.SQL("(").SQL(col).SQL(" IS NULL)")
		} else {
			b.SQL("(").SQL(col).SQL(" IS NOT NULL)")
		}
		return nil
	}
	id, ok := rawString(value)
	if !ok || !isOption(options, id) {
		return invalid("Choose one of the field's options to compare with.")
	}
	if op == OpEq {
		b.SQL("(").SQL(col).SQL(" = ").Param(id).SQL(")")
	} else {
		b.SQL("(").SQL(col).SQL(" IS DISTINCT FROM ").Param(id).SQL(")")
	}
	return nil
}

// multiSelectType stores any number of option ids, in the order chosen.
type multiSelectType struct{ base }

func newMultiSelectType() *multiSelectType {
	t := &multiSelectType{base: newBase(MultiSelect, false)}
	t.operators = []Operator{OpContains, OpNotContains, OpIsEmpty, OpIsNotEmpty}
	return t
}

func (*multiSelectType) ColumnDefinition(json.RawMessage) string {
	return "text[] NOT NULL DEFAULT '{}'"
}

func (*multiSelectType) ValidateOptions(raw json.RawMessage) (json.RawMessage, error) {
	return validateSelectOptions(raw)
}

func (*multiSelectType) ValidateValue(options json.RawMessage, value json.RawMessage) (json.RawMessage, error) {
	if IsNull(value) {
		return nullJSON, nil
	}
	var ids []string
	if err := json.Unmarshal(value, &ids); err != nil {
		return nil, invalid("Choose any of the field's options.")
	}
	seen := make(map[string]bool, len(ids))
	unique := make([]string, 0, len(ids))
	for _, id := range ids {
		if !isOption(options, id) {
			return nil, invalid("Choose only the field's own options.")
		}
		if !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	if len(unique) == 0 {
		return nullJSON, nil
	}
	return json.Marshal(unique)
}

func (*multiSelectType) Param(_ json.RawMessage, value json.RawMessage) (any, error) {
	// An empty value is an empty list, never NULL: the column refuses NULL,
	// and an empty list means the same.
	ids := []string{}
	if !IsNull(value) {
		if err := json.Unmarshal(value, &ids); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

func (*multiSelectType) Decode(_ json.RawMessage, value any) (json.RawMessage, error) {
	var ids []string
	switch v := value.(type) {
	case nil:
		return nullJSON, nil
	case []string:
		ids = v
	case []any:
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, errUnexpected("array of option ids", item)
			}
			ids = append(ids, s)
		}
	case string:
		// The text form of an array, "{a,b}", should a driver hand it over.
		ids = strings.Split(strings.Trim(v, "{}"), ",")
	default:
		return nil, errUnexpected("array of option ids", value)
	}
	if len(ids) == 0 || (len(ids) == 1 && ids[0] == "") {
		return nullJSON, nil
	}
	return json.Marshal(ids)
}

func (*multiSelectType) SortParam(json.RawMessage, json.RawMessage) (any, error) {
	return nil, invalid("This field cannot be sorted.")
}

// Filter's contains operators ask whether an option is among the chosen ones.
func (*multiSelectType) Filter(b *sqlbuilder.Builder, options json.RawMessage, col string, op Operator, value json.RawMessage) error {
	switch op {
	case OpIsEmpty:
		b.SQL("(cardinality(").SQL(col).SQL(") = 0)")
		return nil
	case OpIsNotEmpty:
		b.SQL("(cardinality(").SQL(col).SQL(") > 0)")
		return nil
	case OpContains, OpNotContains:
	default:
		return errUnsupported(op)
	}
	id, ok := rawString(value)
	if !ok || !isOption(options, id) {
		return invalid("Choose one of the field's options to compare with.")
	}
	if op == OpNotContains {
		b.SQL(" NOT")
	}
	b.SQL("(").SQL(col).SQL(" @> ARRAY[").Param(id).SQL("]::text[])")
	return nil
}

// placeholders writes $1, $2, ... for count parameters.
func placeholders(count int) string {
	out := make([]byte, 0, count*4)
	for i := 1; i <= count; i++ {
		if i > 1 {
			out = append(out, ',')
		}
		out = append(out, '$')
		out = strconv.AppendInt(out, int64(i), 10)
	}
	return string(out)
}

func toAny(values []string) []any {
	out := make([]any, len(values))
	for i, v := range values {
		out[i] = v
	}
	return out
}
