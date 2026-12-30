package tables

// M8-P18: what a text field needs to become the type a suggestion names
// (docs/TABLES.md section 8). Text converts to a checkbox (yes and no words,
// "x") and to a single or multiple select, whose options are the values the
// field holds unless the request names them. With the option "readAs", numbers
// and dates are read the way the import reads them instead of only in their
// canonical form.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/detect"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
)

const (
	readAsKey        = "readAs"
	maxDerivedValues = 500
	maxDerivedName   = 100
)

var derivedColors = []string{
	"#3b82f6", "#10b981", "#f59e0b", "#ef4444", "#8b5cf6", "#ec4899", "#06b6d4", "#84cc16",
}

// readAs says how text is read as a number or a date.
type readAs struct {
	DateOrder        string `json:"dateOrder,omitempty"`
	DecimalSeparator string `json:"decimalSeparator,omitempty"`
	// TimeZone is the workspace's, never the caller's.
	TimeZone string `json:"timeZone,omitempty"`
}

// SetFieldTypeReader wires the import's cell parsers. Without them text does
// not convert to a checkbox and "readAs" is refused.
func (s *Service) SetFieldTypeReader(r detect.FieldTypeReader) { s.reader = r }

// fromText reports a source whose stored values are free text.
func fromText(t fieldtypes.ID) bool {
	switch t {
	case fieldtypes.Text, fieldtypes.LongText, fieldtypes.Email, fieldtypes.URL, fieldtypes.Phone:
		return true
	}
	return false
}

// splitReadAs takes "readAs" out of the requested options.
func splitReadAs(options json.RawMessage) (json.RawMessage, *readAs, error) {
	var m map[string]json.RawMessage
	if json.Unmarshal(options, &m) != nil || m[readAsKey] == nil {
		return options, nil, nil
	}
	var r readAs
	if json.Unmarshal(m[readAsKey], &r) != nil ||
		!slices.Contains([]string{"", "dmy", "mdy"}, r.DateOrder) ||
		!slices.Contains([]string{"", ".", ","}, r.DecimalSeparator) {
		return nil, nil, kernel.Invalid("The field options are not valid.")
	}
	delete(m, readAsKey)
	rest, err := json.Marshal(m)
	return rest, &r, err
}

// withReadAs is what a background conversion keeps: the options and how the
// values are read.
func (c conversion) withReadAs() (json.RawMessage, error) {
	if c.readAs == nil {
		return c.options, nil
	}
	m := map[string]any{}
	if err := json.Unmarshal(c.options, &m); err != nil {
		return nil, fmt.Errorf("tables: keep conversion options: %w", err)
	}
	m[readAsKey] = c.readAs
	return json.Marshal(m)
}

// numberSelectOptions gives new options an id that depends only on the field
// and the name, so that a preview and its confirmation agree.
func numberSelectOptions(field Field, options json.RawMessage) json.RawMessage {
	var in struct {
		Options []fieldtypes.SelectOption `json:"options"`
	}
	if json.Unmarshal(options, &in) != nil {
		return options
	}
	for i := range in.Options {
		if in.Options[i].ID == "" {
			sum := sha256.Sum256([]byte(field.ID.String() + "\x00" + strings.ToLower(strings.TrimSpace(in.Options[i].Name))))
			in.Options[i].ID = hex.EncodeToString(sum[:8])
		}
	}
	out, err := json.Marshal(in)
	if err != nil {
		return options
	}
	return out
}

// deriveSelectOptions fills in the options of a text field that becomes a
// select and was given none: its own values, split at commas for a multiple
// select, the most common spelling of each.
func deriveSelectOptions(ctx context.Context, tx pgx.Tx, t Table, field Field, target fieldtypes.ID, options json.RawMessage) (json.RawMessage, error) {
	if !fromText(field.Type) || !isSelect(target) {
		return options, nil
	}
	m := map[string]json.RawMessage{}
	if len(options) > 0 && !fieldtypes.IsNull(options) {
		if json.Unmarshal(options, &m) != nil {
			return nil, kernel.Invalid("The field options are not valid.")
		}
	}
	if m["options"] != nil {
		return options, nil
	}
	column := sqlbuilder.New().Ident(field.PhysicalName).Text()
	from := sqlbuilder.New().QualIdent(t.SchemaName, t.PhysicalName).Text()
	value := column
	if target == fieldtypes.MultiSelect {
		from += ", regexp_split_to_table(" + column + ", ',') AS part"
		value = "part"
	}
	// Longer values cannot be options; the preview counts them as lost.
	rows, err := tx.Query(ctx, fmt.Sprintf(`SELECT mode() WITHIN GROUP (ORDER BY v) FROM (SELECT btrim(%s, E' \t\r\n') AS v FROM %s) s
		WHERE v <> '' AND char_length(v) <= %d GROUP BY lower(v) ORDER BY lower(v) LIMIT %d`,
		value, from, maxDerivedName, maxDerivedValues+1))
	if err != nil {
		return nil, fmt.Errorf("tables: read options from the values: %w", err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("tables: read options from the values: %w", err)
	}
	if len(names) > maxDerivedValues {
		return nil, kernel.Invalid("This field has more than 500 different values, too many for a select.")
	}
	list := make([]fieldtypes.SelectOption, 0, len(names))
	seen := map[string]bool{}
	for _, name := range names {
		// PostgreSQL and Go may fold a letter differently.
		if key := strings.ToLower(name); !seen[key] && utf8.ValidString(name) {
			seen[key] = true
			list = append(list, fieldtypes.SelectOption{Name: name, Color: derivedColors[len(list)%len(derivedColors)]})
		}
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return nil, err
	}
	m["options"] = raw
	return json.Marshal(m)
}

// readText turns one text value into what the target type validates. handled
// is false when the ordinary rules of conversion apply.
func (c conversion) readText(raw json.RawMessage) (value json.RawMessage, handled bool, err error) {
	if !fromText(c.field.Type) {
		return nil, false, nil
	}
	target := c.to.ID()
	typed := c.readAs != nil && (target == fieldtypes.Number || target == fieldtypes.Date || target == fieldtypes.DateTime)
	if !typed && !isSelect(target) && target != fieldtypes.Checkbox {
		return nil, false, nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return nil, true, err
	}
	text = strings.TrimSpace(text)
	out := conversionNull
	switch target {
	case fieldtypes.Checkbox:
		if text == "" {
			out = json.RawMessage("false")
		} else if v, ok := c.reader.Bool(text); ok {
			out, err = json.Marshal(v)
		}
	case fieldtypes.SingleSelect:
		if o, ok := c.option(text); ok {
			out, err = json.Marshal(o)
		}
	case fieldtypes.MultiSelect:
		ids := []string{}
		for _, part := range strings.Split(text, ",") {
			if part = strings.TrimSpace(part); part == "" {
				continue
			}
			id, ok := c.option(part)
			if !ok {
				return conversionNull, true, nil // a part would be lost
			}
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 {
			out, err = json.Marshal(ids)
		}
	case fieldtypes.Number:
		if n, ok := c.reader.Number(text, c.readAs.DecimalSeparator); ok {
			out = json.RawMessage(n.Canonical)
		}
	case fieldtypes.Date:
		if d, ok := c.reader.Date(text, c.readAs.DateOrder); ok {
			out, err = json.Marshal(d)
		}
	case fieldtypes.DateTime:
		if iso, _, ok := c.reader.DateTime(text, c.readAs.DateOrder, c.readAs.TimeZone); ok {
			out, err = json.Marshal(iso)
		}
	}
	return out, true, err
}

func (c conversion) option(name string) (string, bool) {
	for _, o := range c.choices {
		if strings.EqualFold(o.Name, name) {
			return o.ID, true
		}
	}
	return "", false
}
