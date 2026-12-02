package fieldtypes

import (
	"encoding/json"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

type textKind int

const (
	textKindPlain textKind = iota
	textKindLong
	textKindEmail
	textKindURL
)

// Limits on the length of a text value. They exist for the database's sake
// and are far beyond anything a person types into a cell.
const (
	maxTextRunes  = 20000
	maxLongRunes  = 100000
	maxEmailRunes = 254
	maxURLRunes   = 2048
)

// textType covers every field that stores plain text: text, long text, email
// and URL. They differ only in what they accept as a value.
type textType struct {
	base
	kind textKind
}

type longTextOptions struct {
	RichText bool `json:"richText,omitempty"`
}

func (t textType) ValidateOptions(raw json.RawMessage) (json.RawMessage, error) {
	if t.kind != textKindLong {
		return json.RawMessage(`{}`), nil
	}
	var in longTextOptions
	if err := decodeOptions(raw, &in); err != nil {
		return nil, err
	}
	if !in.RichText {
		return json.RawMessage(`{}`), nil
	}
	return json.Marshal(in)
}

func isRichLongText(options json.RawMessage) bool {
	if IsNull(options) {
		return false
	}
	var o longTextOptions
	if err := json.Unmarshal(options, &o); err != nil {
		return false
	}
	return o.RichText
}

func (textType) ColumnDefinition(json.RawMessage) string { return "text" }

func (t textType) ValidateValue(options json.RawMessage, value json.RawMessage) (json.RawMessage, error) {
	if IsNull(value) {
		return nullJSON, nil
	}
	s, ok := rawString(value)
	if !ok {
		return nil, invalid("Enter text or leave the field empty.")
	}
	s = stripNUL(s)
	if s == "" {
		return nullJSON, nil
	}

	switch t.kind {
	case textKindPlain:
		if utf8.RuneCountInString(s) > maxTextRunes {
			return nil, invalid("The text is longer than the %d characters this field allows.", maxTextRunes)
		}
	case textKindLong:
		if utf8.RuneCountInString(s) > maxLongRunes {
			return nil, invalid("The text is longer than the %d characters this field allows.", maxLongRunes)
		}
		if isRichLongText(options) {
			s = SanitizeRichHTML(s)
			if s == "" {
				return nullJSON, nil
			}
			if utf8.RuneCountInString(s) > maxLongRunes {
				return nil, invalid("The text is longer than the %d characters this field allows.", maxLongRunes)
			}
		}
	case textKindEmail:
		if utf8.RuneCountInString(s) > maxEmailRunes || !looksLikeEmail(s) {
			return nil, invalid("Enter an email address or leave the field empty.")
		}
	case textKindURL:
		if len(s) > maxURLRunes || !isHTTPURL(s) {
			return nil, invalid("Enter a web address such as https://example.org.")
		}
	}
	return json.Marshal(s)
}

func (textType) Param(_ json.RawMessage, value json.RawMessage) (any, error) {
	var s *string
	if err := json.Unmarshal(value, &s); err != nil {
		return nil, err
	}
	return s, nil
}

func (textType) Decode(_ json.RawMessage, value any) (json.RawMessage, error) {
	switch v := value.(type) {
	case nil:
		return nullJSON, nil
	case string:
		return json.Marshal(v)
	case []byte:
		return json.Marshal(string(v))
	default:
		return nil, errUnexpected("text", value)
	}
}

func (t textType) SortParam(options json.RawMessage, value json.RawMessage) (any, error) {
	return defaultSortParam(t, options, value)
}

// textOperators are shared by every text type.
var textOperators = []Operator{OpEq, OpNeq, OpContains, OpNotContains, OpIsEmpty, OpIsNotEmpty}

func (t textType) Operators() []Operator { return textOperators }

func (textType) Filter(b *sqlbuilder.Builder, _ json.RawMessage, col string, op Operator, value json.RawMessage) error {
	switch op {
	case OpIsEmpty:
		b.SQL("(").SQL(col).SQL(" IS NULL)")
	case OpIsNotEmpty:
		b.SQL("(").SQL(col).SQL(" IS NOT NULL)")
	case OpContains, OpNotContains:
		s, ok := rawString(value)
		if !ok {
			return invalid("The filter needs text to look for.")
		}
		if op == OpContains {
			b.SQL("(").SQL(col).SQL(" ILIKE ").Param("%" + escapeLike(s) + "%").SQL(` ESCAPE '\'`).SQL(")")
		} else {
			// An empty value contains nothing, so it matches, as it does for
			// "is not". A plain NOT would leave it out: an empty value
			// compared with anything is unknown, and unknown is not true.
			b.SQL("((").SQL(col).SQL(" ILIKE ").Param("%" + escapeLike(s) + "%").SQL(` ESCAPE '\'`).SQL(") IS NOT TRUE)")
		}
	case OpEq, OpNeq:
		if IsNull(value) || isEmptyString(value) {
			// Empty values are stored as NULL, so "equals empty" is "is empty".
			if op == OpEq {
				b.SQL("(").SQL(col).SQL(" IS NULL)")
			} else {
				b.SQL("(").SQL(col).SQL(" IS NOT NULL)")
			}
			return nil
		}
		s, ok := rawString(value)
		if !ok {
			return invalid("The filter value must be text.")
		}
		if op == OpEq {
			b.SQL("(").SQL(col).SQL(" = ").Param(s).SQL(")")
		} else {
			b.SQL("(").SQL(col).SQL(" IS DISTINCT FROM ").Param(s).SQL(")")
		}
	default:
		return errUnsupported(op)
	}
	return nil
}

// escapeLike makes a string match itself in a LIKE pattern.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func isEmptyString(raw json.RawMessage) bool {
	return string(raw) == `""`
}

// looksLikeEmail accepts what people type as an email address: something
// before and after a single @, without spaces or control characters. It does
// not try to prove that the address exists.
func looksLikeEmail(s string) bool {
	local, domain, found := strings.Cut(s, "@")
	if !found || local == "" || domain == "" || strings.Contains(domain, "@") {
		return false
	}
	if strings.ContainsAny(local, " \t\r\n") {
		return false
	}
	return !strings.ContainsFunc(domain, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	})
}

func isHTTPURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && !strings.ContainsAny(s, " \t\r\n")
}
