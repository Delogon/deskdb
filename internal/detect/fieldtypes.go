// M8-P18: what a text field that already holds records could be instead. The
// rules are those of the import (docs/TABLES.md section 8), stricter because
// the field is in use: every filled value must fit, and nothing is guessed
// where two readings differ. The caller reads the values and parses them (the
// import knows how); the answer holds counts, never a value.

package detect

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The field types a suggestion can name, as the field type registry does.
const (
	fieldTypesCheckbox     = "checkbox"
	fieldTypesDate         = "date"
	fieldTypesDateTime     = "dateTime"
	fieldTypesNumber       = "number"
	fieldTypesEmail        = "email"
	fieldTypesURL          = "url"
	fieldTypesPhone        = "phone"
	fieldTypesSingleSelect = "singleSelect"
	fieldTypesMultiSelect  = "multiSelect"
)

const (
	fieldTypesMinFilled        = 5  // filled values a typed suggestion needs
	fieldTypesMinSelectRecords = 20 // records a select suggestion needs
	fieldTypesMaxDistinct      = 30
	fieldTypesMinUses          = 2
	fieldTypesMaxOptionRunes   = 40 // the import's longest category label
	fieldTypesMaxPrecision     = 10
)

var fieldTypesDayPattern = regexp.MustCompile(`^(\d{1,2})([./\-])(\d{1,2})[./\-](\d{2,4})(?:[ T].*)?$`)

// FieldTypeNumber is one cell read as a number.
type FieldTypeNumber struct {
	// Canonical is the exact literal with '.' as the decimal point.
	Canonical   string
	Fraction    int
	Currency    string
	Percent     bool
	LeadingZero bool
}

// FieldTypeReader reads single cells the way the import does. A date order is
// "dmy", "mdy" or "" (only dates that need none are read then); a decimal
// separator is "." or ",".
type FieldTypeReader interface {
	Number(s, decimal string) (FieldTypeNumber, bool)
	// Date gives YYYY-MM-DD.
	Date(s, order string) (string, bool)
	// DateTime gives RFC 3339 in UTC. A value without a zone is a wall clock
	// in the named time zone. hasTime is false for a day alone.
	DateTime(s, order, zone string) (iso string, hasTime, ok bool)
	Bool(s string) (value, ok bool)
	URL(s string) bool
}

// FieldTypeSuggestion is the type a text field could have.
type FieldTypeSuggestion struct {
	Type string
	// Format, Precision and Currency are those of a number field.
	Format, Currency string
	Precision        int
	// DateOrder and Decimal say how the values are to be read.
	DateOrder, Decimal string
	// Values is how many options a select would have.
	Values int
	// Filled and Records are how many values were filled and looked at.
	Filled, Records int
}

// FieldTypeOf looks at the values of one text field, one per record and ""
// for an empty one. decimal is the workspace's decimal separator, "" when its
// locale says nothing; it settles only readings that the values leave open.
func FieldTypeOf(values []string, decimal string, r FieldTypeReader) *FieldTypeSuggestion {
	filled := make([]string, 0, len(values))
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			filled = append(filled, v)
		}
	}
	if len(filled) < 2 || len(values) < fieldTypesMinFilled {
		return nil
	}
	found := func(s FieldTypeSuggestion) *FieldTypeSuggestion {
		s.Filled, s.Records = len(filled), len(values)
		return &s
	}
	if fieldTypesYesNo(filled, len(values)) {
		return found(FieldTypeSuggestion{Type: fieldTypesCheckbox})
	}
	// Values shaped like dates are dates or nothing: an ambiguous day and
	// month must not end up as a select or a phone number.
	if fieldTypesAll(filled, func(s string) bool { return datePattern.MatchString(s) || fieldTypesDayPattern.MatchString(s) }) {
		if len(filled) < fieldTypesMinFilled {
			return nil
		}
		return fieldTypesDates(filled, r, found)
	}
	if len(filled) >= fieldTypesMinFilled {
		// RFC 3339 has a shape of its own.
		if s := fieldTypesDates(filled, r, found); s != nil {
			return s
		}
		if s, numeric := fieldTypesNumbers(filled, decimal, r, found); numeric {
			return s
		}
		if fieldTypesAll(filled, IsEmail) {
			return found(FieldTypeSuggestion{Type: fieldTypesEmail})
		}
		if fieldTypesAll(filled, r.URL) {
			return found(FieldTypeSuggestion{Type: fieldTypesURL})
		}
		if fieldTypesPhones(filled) {
			return found(FieldTypeSuggestion{Type: fieldTypesPhone})
		}
	}
	return fieldTypesSelect(filled, len(values), found)
}

func fieldTypesAll(values []string, is func(string) bool) bool {
	for _, v := range values {
		if !is(v) {
			return false
		}
	}
	return true
}

// fieldTypesYesNo: yes/no words in English or German, or a mark ("x") next to
// empty cells.
func fieldTypesYesNo(filled []string, records int) bool {
	marks, words := 0, 0
	for _, v := range filled {
		switch strings.ToLower(v) {
		case "x", "✓":
			marks++
		case "yes", "no", "true", "false", "ja", "nein", "wahr", "falsch":
			words++
		default:
			return false
		}
	}
	if marks == 0 {
		return words >= fieldTypesMinFilled
	}
	return words == 0 && records > len(filled)
}

func fieldTypesDates(filled []string, r FieldTypeReader, found func(FieldTypeSuggestion) *FieldTypeSuggestion) *FieldTypeSuggestion {
	var slash, dot, dmy, mdy bool
	for _, v := range filled {
		m := fieldTypesDayPattern.FindStringSubmatch(v)
		if m == nil {
			continue
		}
		if m[2] == "." {
			dot = true // written day first wherever dots are used
			continue
		}
		slash = true
		a, _ := strconv.Atoi(m[1])
		b, _ := strconv.Atoi(m[3])
		dmy = dmy || a > 12
		mdy = mdy || b > 12
	}
	order := ""
	switch {
	case slash && dmy == mdy:
		return nil // nothing says which comes first, or the values disagree
	case slash && mdy:
		order = "mdy"
	case slash || dot:
		order = "dmy"
	}
	if fieldTypesAll(filled, func(s string) bool { _, ok := r.Date(s, order); return ok }) {
		return found(FieldTypeSuggestion{Type: fieldTypesDate, DateOrder: order})
	}
	anyTime := false
	for _, v := range filled {
		_, hasTime, ok := r.DateTime(v, order, "UTC")
		if !ok {
			return nil
		}
		anyTime = anyTime || hasTime
	}
	if !anyTime {
		return nil
	}
	return found(FieldTypeSuggestion{Type: fieldTypesDateTime, DateOrder: order})
}

// fieldTypesNumbers reports whether every value is a number, and then the
// suggestion, which is nil when the values do not say which number they are.
func fieldTypesNumbers(filled []string, decimal string, r FieldTypeReader, found func(FieldTypeSuggestion) *FieldTypeSuggestion) (*FieldTypeSuggestion, bool) {
	read := func(sep string) []FieldTypeNumber {
		out := make([]FieldTypeNumber, len(filled))
		for i, v := range filled {
			n, ok := r.Number(v, sep)
			// A leading zero is a code, such as a postal code, not a number.
			if !ok || n.LeadingZero {
				return nil
			}
			out[i] = n
		}
		return out
	}
	point, comma := read("."), read(",")
	nums, sep := point, "."
	switch {
	case point == nil && comma == nil:
		return nil, false
	case point == nil:
		nums, sep = comma, ","
	case comma != nil:
		for i := range point {
			if point[i].Canonical != comma[i].Canonical {
				if decimal == "" {
					return nil, true
				}
				if decimal == "," {
					nums, sep = comma, ","
				}
				break
			}
		}
	}
	precision, currency, percents, currencies, big := 0, nums[0].Currency, 0, 0, false
	for _, n := range nums {
		precision = max(precision, n.Fraction)
		if n.Percent {
			percents++
		}
		if n.Currency != "" {
			currencies++
			if n.Currency != currency {
				return nil, true
			}
		}
		if n.Fraction == 0 {
			if _, err := strconv.ParseInt(n.Canonical, 10, 64); err != nil {
				big = true
			}
		}
	}
	s := FieldTypeSuggestion{Type: fieldTypesNumber, Format: "integer", Decimal: sep}
	switch {
	case precision > fieldTypesMaxPrecision,
		currencies > 0 && (currencies < len(nums) || percents > 0),
		percents > 0 && percents < len(nums):
		return nil, true
	case currencies > 0:
		s.Format, s.Currency = "currency", currency
	case percents > 0:
		s.Format = "percent"
	case precision > 0 || big:
		s.Format = "decimal"
	}
	if s.Format != "integer" {
		s.Precision = max(precision, 2)
	}
	return found(s), true
}

// fieldTypesPhones: phone numbers that the phone field accepts, at least one
// of them written like a phone number and not like a bare code.
func fieldTypesPhones(filled []string) bool {
	hint := false
	for _, v := range filled {
		if !IsPhone(v) || strings.Contains(v, "/") || utf8.RuneCountInString(v) > 40 {
			return false
		}
		hint = hint || strings.HasPrefix(v, "+") || strings.ContainsAny(v, "()- ")
	}
	return hint
}

// fieldTypesSelect: few values that repeat, alone or as comma lists.
func fieldTypesSelect(filled []string, records int, found func(FieldTypeSuggestion) *FieldTypeSuggestion) *FieldTypeSuggestion {
	if records < fieldTypesMinSelectRecords {
		return nil
	}
	uses := map[string]int{}
	lists := 0
	for _, v := range filled {
		if strings.ContainsAny(v, "\r\n") {
			return nil
		}
		items := 0
		for _, item := range strings.Split(v, ",") {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			if utf8.RuneCountInString(item) > fieldTypesMaxOptionRunes {
				return nil
			}
			items++
			uses[strings.ToLower(item)]++
		}
		if items > 1 {
			lists++
		}
		if len(uses) > fieldTypesMaxDistinct {
			return nil
		}
	}
	if len(uses) < 2 || lists == 1 {
		return nil
	}
	for _, n := range uses {
		if n < fieldTypesMinUses {
			return nil
		}
	}
	s := FieldTypeSuggestion{Type: fieldTypesSingleSelect, Values: len(uses)}
	if lists > 0 {
		s.Type = fieldTypesMultiSelect
	}
	return found(s)
}
