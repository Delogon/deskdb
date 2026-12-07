package transfer

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/xuri/excelize/v2"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// cellCodec is everything the transfer package knows about one field type's
// cells: how an import reads one, and how the text (CSV), JSON and XLSX
// exports write one. A nil step falls back to the generic behaviour of its
// direction. Adding a field type means adding a row to cellCodecs.
type cellCodec struct {
	// parse reads a non-empty source cell. useCanonical makes the import
	// hand on the validated canonical value instead of parse's own.
	parse        func(in cellIn) (value any, raw json.RawMessage, err error)
	useCanonical bool
	// text, json and xlsx return ok false when they do not apply to the
	// value, which then gets the generic output.
	text func(val any, field tables.Field, e textEnv) (string, bool)
	json func(val any, field tables.Field, members map[string]string) ([]byte, bool, error)
	xlsx func(x *xlsxSink, val any, field tables.Field) (cell any, ok bool)
}

// cellIn is one source cell and what reading it needs.
type cellIn struct {
	raw, trimmed string
	field        tables.Field
	loc          LocaleSettings
	members      []api.WorkspaceMember
}

// textEnv is what a text export cell needs besides the value.
type textEnv struct {
	locale  string
	members map[string]string
}

var cellCodecs = map[fieldtypes.ID]cellCodec{
	fieldtypes.Number:           {parse: parseNumberCell, useCanonical: true, text: textNumber, json: jsonNumber, xlsx: xlsxNumber},
	fieldtypes.AutoNumber:       {text: textRaw, xlsx: xlsxNumber},
	fieldtypes.Rating:           {parse: parseRatingCell, text: textRaw, xlsx: xlsxNumber},
	fieldtypes.Checkbox:         {parse: parseCheckboxCell, text: textCheckbox, xlsx: xlsxCheckbox},
	fieldtypes.Date:             {parse: parseDateCell, text: textDate, xlsx: xlsxDate},
	fieldtypes.DateTime:         {parse: parseDateTimeCell, text: textDateTime, xlsx: xlsxDateTime},
	fieldtypes.CreatedTime:      {text: textDateTime, xlsx: xlsxDateTime},
	fieldtypes.LastModifiedTime: {text: textDateTime, xlsx: xlsxDateTime},
	fieldtypes.SingleSelect:     {parse: parseSingleSelectCell, text: textSingleSelect, json: jsonSingleSelect},
	fieldtypes.MultiSelect:      {parse: parseMultiSelectCell, text: textMultiSelect, json: jsonMultiSelect},
	fieldtypes.Collaborator:     {parse: parseCollaboratorCell, text: textMember, json: jsonMember},
	fieldtypes.CreatedBy:        {text: textMember, json: jsonMember},
	fieldtypes.LastModifiedBy:   {text: textMember, json: jsonMember},
	fieldtypes.Attachment:       {text: textAttachments, json: jsonAttachments},
	fieldtypes.Link:             {text: textLink},
	fieldtypes.Text:             {parse: parseTextCell},
	fieldtypes.LongText:         {parse: parseTextCell},
}

func marshalCell(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// --- import ---

func parseNumberCell(in cellIn) (any, json.RawMessage, error) {
	parsed, err := parseLocaleNumber(in.trimmed, in.loc)
	if err != nil {
		return nil, nil, kernel.Invalid("Invalid number \"" + in.trimmed + "\".")
	}
	// Keep exact decimal representation without touching float64.
	raw := json.RawMessage(parsed.Canonical)
	return raw, raw, nil
}

func parseRatingCell(in cellIn) (any, json.RawMessage, error) {
	parsed, err := parseLocaleNumber(in.trimmed, in.loc)
	if err != nil || !parsed.IsInteger {
		return nil, nil, kernel.Invalid("Enter a whole rating number.")
	}
	n, err := strconv.ParseInt(parsed.Canonical, 10, 64)
	if err != nil {
		return nil, nil, kernel.Invalid("Enter a valid rating number.")
	}
	return n, marshalCell(n), nil
}

func parseCheckboxCell(in cellIn) (any, json.RawMessage, error) {
	b, err := parseBoolean(in.trimmed, false)
	if err != nil {
		return nil, nil, kernel.Invalid("Invalid checkbox value \"" + in.trimmed + "\".")
	}
	return b, marshalCell(b), nil
}

func parseDateCell(in cellIn) (any, json.RawMessage, error) {
	iso, err := parseLocaleDate(in.trimmed, in.loc)
	if err != nil {
		return nil, nil, kernel.Invalid("Invalid date \"" + in.trimmed + "\".")
	}
	return iso, marshalCell(iso), nil
}

func parseDateTimeCell(in cellIn) (any, json.RawMessage, error) {
	iso, _, err := parseLocaleDateTime(in.trimmed, in.loc)
	if err != nil {
		return nil, nil, kernel.Invalid("Invalid date and time \"" + in.trimmed + "\".")
	}
	return iso, marshalCell(iso), nil
}

func parseSingleSelectCell(in cellIn) (any, json.RawMessage, error) {
	id, ok := resolveSelectOption(in.field.Options, in.trimmed)
	if !ok {
		return nil, nil, kernel.Invalid("Unknown option \"" + in.trimmed + "\".")
	}
	return id, marshalCell(id), nil
}

func parseMultiSelectCell(in cellIn) (any, json.RawMessage, error) {
	tokens := splitCSVTokens(in.trimmed)
	ids := make([]string, 0, len(tokens))
	seen := make(map[string]bool, len(tokens))
	for _, tok := range tokens {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		id, ok := resolveSelectOption(in.field.Options, tok)
		if !ok {
			return nil, nil, kernel.Invalid("Unknown option \"" + tok + "\".")
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids, marshalCell(ids), nil
}

func parseCollaboratorCell(in cellIn) (any, json.RawMessage, error) {
	uid, err := resolveMember(in.members, in.trimmed)
	if err != nil {
		return nil, nil, err
	}
	return uid.String(), marshalCell(uid.String()), nil
}

func parseTextCell(in cellIn) (any, json.RawMessage, error) {
	return in.raw, marshalCell(in.raw), nil
}

func resolveSelectOption(optionsRaw json.RawMessage, input string) (string, bool) {
	options, err := fieldtypes.SelectOptionsOf(optionsRaw)
	if err != nil {
		return "", false
	}
	lower := strings.ToLower(strings.TrimSpace(input))
	for _, opt := range options {
		if opt.ID == input || strings.ToLower(opt.Name) == lower {
			return opt.ID, true
		}
	}
	return "", false
}

func resolveMember(members []api.WorkspaceMember, input string) (uuid.UUID, error) {
	if id, err := uuid.Parse(input); err == nil {
		for _, m := range members {
			if m.ID == id {
				return m.ID, nil
			}
		}
		return uuid.Nil, kernel.Invalid("Collaborator \"" + input + "\" is not a member of this workspace.")
	}
	lower := strings.ToLower(strings.TrimSpace(input))
	for _, m := range members {
		if strings.ToLower(m.Email) == lower {
			return m.ID, nil
		}
	}
	var matched []uuid.UUID
	for _, m := range members {
		if strings.ToLower(strings.TrimSpace(m.Name)) == lower {
			matched = append(matched, m.ID)
		}
	}
	if len(matched) == 1 {
		return matched[0], nil
	}
	if len(matched) > 1 {
		return uuid.Nil, kernel.Invalid("Multiple workspace members match \"" + input + "\"; use their email address.")
	}
	return uuid.Nil, kernel.Invalid("Collaborator \"" + input + "\" was not found in this workspace.")
}

func splitCSVTokens(s string) []string {
	r := csv.NewReader(strings.NewReader(s))
	r.LazyQuotes = true
	r.FieldsPerRecord = -1
	rec, err := r.Read()
	if err != nil {
		return strings.Split(s, ",")
	}
	return rec
}

// --- export: text ---

func textNumber(val any, _ tables.Field, e textEnv) (string, bool) {
	s := rawExactString(val)
	if e.locale == "de" {
		return strings.Replace(s, ".", ",", 1), true
	}
	return s, true
}

func textRaw(val any, _ tables.Field, _ textEnv) (string, bool) { return rawExactString(val), true }

func textCheckbox(val any, _ tables.Field, _ textEnv) (string, bool) {
	if b, ok := val.(bool); ok {
		return strconv.FormatBool(b), true
	}
	return "", false
}

func textDate(val any, _ tables.Field, e textEnv) (string, bool) {
	s, ok := val.(string)
	if !ok {
		return "", false
	}
	if e.locale == "de" {
		if t, err := time.Parse(time.DateOnly, s); err == nil {
			return t.Format("02.01.2006"), true
		}
	}
	return s, true
}

func textDateTime(val any, _ tables.Field, e textEnv) (string, bool) {
	s, ok := val.(string)
	if !ok {
		return "", false
	}
	if e.locale == "de" {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t.UTC().Format("02.01.2006 15:04:05"), true
		}
	}
	return s, true
}

func textSingleSelect(val any, field tables.Field, _ textEnv) (string, bool) {
	if id, ok := val.(string); ok {
		return selectOptionName(field.Options, id), true
	}
	return "", false
}

func textMultiSelect(val any, field tables.Field, _ textEnv) (string, bool) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write(selectOptionNames(field.Options, val))
	w.Flush()
	return strings.TrimRight(buf.String(), "\r\n"), true
}

func textMember(val any, _ tables.Field, e textEnv) (string, bool) {
	if id, ok := val.(string); ok {
		if label, found := e.members[id]; found {
			return label, true
		}
		return id, true
	}
	return "", false
}

func textAttachments(val any, _ tables.Field, _ textEnv) (string, bool) {
	return strings.Join(extractAttachmentNames(val), ", "), true
}

// A link exports the ids it holds. Their primary values are a join away, and
// belong to a linked-record export that does not exist yet.
func textLink(val any, _ tables.Field, _ textEnv) (string, bool) {
	return strings.Join(extractStringSlice(val), ", "), true
}

// --- export: JSON ---

func jsonNumber(val any, _ tables.Field, _ map[string]string) ([]byte, bool, error) {
	s := rawExactString(val)
	if s == "" {
		return []byte("null"), true, nil
	}
	return []byte(s), true, nil
}

func jsonSingleSelect(val any, field tables.Field, _ map[string]string) ([]byte, bool, error) {
	if id, ok := val.(string); ok {
		b, err := json.Marshal(selectOptionName(field.Options, id))
		return b, true, err
	}
	return nil, false, nil
}

func jsonMultiSelect(val any, field tables.Field, _ map[string]string) ([]byte, bool, error) {
	b, err := json.Marshal(selectOptionNames(field.Options, val))
	return b, true, err
}

func jsonMember(val any, _ tables.Field, members map[string]string) ([]byte, bool, error) {
	if id, ok := val.(string); ok {
		if label, found := members[id]; found {
			b, err := json.Marshal(label)
			return b, true, err
		}
		b, err := json.Marshal(id)
		return b, true, err
	}
	return nil, false, nil
}

func jsonAttachments(val any, _ tables.Field, _ map[string]string) ([]byte, bool, error) {
	b, err := json.Marshal(extractAttachmentNames(val))
	return b, true, err
}

// --- export: XLSX ---

func xlsxNumber(_ *xlsxSink, val any, _ tables.Field) (any, bool) {
	rawNum := rawExactString(val)
	if rawNum == "" {
		return nil, true
	}
	// Preserve exact precision: write as Excel numeric only when it fits
	// IEEE 754 without losing a single digit; otherwise store as exact text.
	if n, ok := exactFloat64(rawNum); ok {
		return n, true
	}
	return rawNum, true
}

func xlsxCheckbox(_ *xlsxSink, val any, _ tables.Field) (any, bool) {
	if b, ok := val.(bool); ok {
		return b, true
	}
	return nil, true
}

func xlsxDate(x *xlsxSink, val any, _ tables.Field) (any, bool) {
	if s, ok := val.(string); ok {
		if t, err := time.Parse(time.DateOnly, s); err == nil {
			return excelize.Cell{StyleID: x.date, Value: t}, true
		}
	}
	return nil, false
}

func xlsxDateTime(x *xlsxSink, val any, _ tables.Field) (any, bool) {
	if s, ok := val.(string); ok {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return excelize.Cell{StyleID: x.dateT, Value: t.UTC()}, true
		}
	}
	return nil, false
}
