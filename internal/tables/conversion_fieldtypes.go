package tables

// M8-P18: what a text field needs to become the type a suggestion names
// (docs/TABLES.md section 8). Text converts to a checkbox (yes and no words,
// "x") and to a single or multiple select, whose options are the values the
// field holds unless the request names them. With the option "readAs", numbers
// and dates are read the way the import reads them instead of only in their
// canonical form.

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/detect"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
)

const (
	readAsKey        = "readAs"
	maxDerivedValues = 500
	maxDerivedName   = 100
	// maxDerivedSpellings bounds the spellings of one value that are counted.
	maxDerivedSpellings = 50
	// derivedTime is the time to read a table's values for the options, and
	// derivedFetch how many are read at once.
	derivedTime  = 15 * time.Second
	derivedFetch = 5000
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

// derivedOptions fills in the options of a text field that becomes a select
// and was given none: its own values, split at commas for a multiple select,
// the most common spelling of each. It reads a snapshot and holds no lock.
func (s *Service) derivedOptions(ctx context.Context, actor auth.Actor, fieldID uuid.UUID, target fieldtypes.ID, options json.RawMessage) (json.RawMessage, error) {
	if !isSelect(target) {
		return options, nil
	}
	m := map[string]json.RawMessage{}
	if len(options) > 0 && !fieldtypes.IsNull(options) && json.Unmarshal(options, &m) != nil {
		return options, nil // refused with the rest of the request
	}
	if m["options"] != nil {
		return options, nil
	}
	derived := false
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		t, err := s.unlocked(ctx, tx, tableOfField(ctx, tx, fieldID))
		if err != nil {
			return err
		}
		if _, err := s.authorize(ctx, tx, actor, t, authz.ActionSchemaEdit); err != nil {
			return err
		}
		field, found := t.Field(fieldID)
		if !found {
			return kernel.NotFound("field")
		}
		if err := refuseConverting(field); err != nil {
			return err
		}
		if derived = fromText(field.Type); !derived {
			return nil
		}
		names, err := selectNames(ctx, tx, t, field, target)
		if err != nil {
			return err
		}
		list := make([]fieldtypes.SelectOption, len(names))
		for i, name := range names {
			list[i] = fieldtypes.SelectOption{Name: name, Color: derivedColors[i%len(derivedColors)]}
		}
		m["options"], err = json.Marshal(list)
		return err
	})
	switch {
	case db.IsUndefined(err):
		return nil, kernel.Conflict("The field changed during the preview. Preview the conversion again.")
	case err != nil:
		return nil, err
	case !derived:
		return options, nil
	}
	return json.Marshal(m)
}

// selectNames reads the different values of a text field, in order. It stops
// at the first value too many, so a field of names or notes is refused quickly
// however large its table is.
func selectNames(ctx context.Context, tx pgx.Tx, t Table, field Field, target fieldtypes.ID) ([]string, error) {
	deadline := time.Now().Add(derivedTime)
	column := sqlbuilder.New().Ident(field.PhysicalName).Text()
	query := "SELECT " + column + " FROM " + sqlbuilder.New().QualIdent(t.SchemaName, t.PhysicalName).Text() + " WHERE " + column + " IS NOT NULL"
	if target == fieldtypes.SingleSelect {
		// Longer values cannot be options; the preview counts them as lost.
		query += fmt.Sprintf(` AND char_length(btrim(%s, E' \t\r\n')) <= %d`, column, maxDerivedName)
	}
	if _, err := tx.Exec(ctx, "DECLARE conversion_values NO SCROLL CURSOR FOR "+query); err != nil {
		return nil, fmt.Errorf("tables: read options from the values: %w", err)
	}
	spellings := map[string]int{}          // how often each is written that way
	byKey := map[string][]string{}         // the spellings of a value
	add := func(name string) (full bool) { // too many different values
		if name = strings.TrimSpace(name); name == "" || utf8.RuneCountInString(name) > maxDerivedName {
			return false
		}
		if spellings[name] == 0 {
			key := strings.ToLower(name)
			if known := byKey[key]; len(known) == 0 && len(byKey) == maxDerivedValues {
				return true
			} else if len(known) == maxDerivedSpellings {
				return false
			}
			byKey[key] = append(byKey[key], name)
		}
		spellings[name]++
		return false
	}
	tooSlow := kernel.Invalid("This table is too large to read the options from the values in time. Name the options.")
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return nil, tooSlow
		}
		if _, err := tx.Exec(ctx, `SELECT set_config('statement_timeout', $1, true)`, fmt.Sprintf("%dms", max(left.Milliseconds(), 1))); err != nil {
			return nil, fmt.Errorf("tables: read options from the values: %w", err)
		}
		rows, err := tx.Query(ctx, fmt.Sprintf("FETCH %d FROM conversion_values", derivedFetch), pgx.QueryExecModeSimpleProtocol)
		if err != nil {
			return nil, fmt.Errorf("tables: read options from the values: %w", err)
		}
		values, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if db.IsStatementTimeout(err) {
			return nil, tooSlow
		}
		if err != nil {
			return nil, fmt.Errorf("tables: read options from the values: %w", err)
		}
		for _, value := range values {
			parts := []string{value}
			if target == fieldtypes.MultiSelect {
				parts = strings.Split(value, ",")
			}
			if slices.ContainsFunc(parts, add) {
				return nil, kernel.Invalid(fmt.Sprintf("This field has more than %d different values, too many for a select.", maxDerivedValues))
			}
		}
		if len(values) < derivedFetch {
			break
		}
	}
	names := make([]string, 0, len(byKey))
	for _, known := range byKey {
		names = append(names, slices.MinFunc(known, func(a, b string) int {
			return cmp.Or(cmp.Compare(spellings[b], spellings[a]), strings.Compare(a, b))
		}))
	}
	// PostgreSQL sorts them, as it sorts the records.
	rows, err := tx.Query(ctx, `SELECT name FROM unnest($1::text[]) AS name ORDER BY lower(name), name`, names)
	if err != nil {
		return nil, fmt.Errorf("tables: read options from the values: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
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
	if id, ok := c.choiceIDs[strings.ToLower(name)]; ok {
		return id, true
	}
	for _, o := range c.choices {
		if strings.EqualFold(o.Name, name) {
			return o.ID, true
		}
	}
	return "", false
}
