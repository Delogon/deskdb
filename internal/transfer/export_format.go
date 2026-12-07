package transfer

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/views"
)

func resolveExportFields(t tables.Table, requested []uuid.UUID, viewCfg *views.ExportConfig) ([]tables.Field, error) {
	if len(requested) > 0 {
		out := make([]tables.Field, 0, len(requested))
		seen := make(map[uuid.UUID]bool, len(requested))
		for _, id := range requested {
			if seen[id] {
				continue
			}
			f, ok := t.Field(id)
			if !ok {
				return nil, kernel.Invalid("An export field does not exist on this table.")
			}
			seen[id] = true
			out = append(out, f)
		}
		return out, nil
	}
	ordered := make([]tables.Field, 0, len(t.Fields))
	if viewCfg != nil && len(viewCfg.Order) > 0 {
		seen := make(map[uuid.UUID]bool, len(t.Fields))
		for _, id := range viewCfg.Order {
			if f, ok := t.Field(id); ok && !seen[id] {
				seen[id] = true
				ordered = append(ordered, f)
			}
		}
		for _, f := range t.Fields {
			if !seen[f.ID] {
				ordered = append(ordered, f)
			}
		}
	} else {
		ordered = append(ordered, t.Fields...)
	}
	if viewCfg != nil && len(viewCfg.Hidden) > 0 {
		visible := make([]tables.Field, 0, len(ordered))
		for _, f := range ordered {
			if !viewCfg.Hidden[f.ID] {
				visible = append(visible, f)
			}
		}
		return visible, nil
	}
	return ordered, nil
}

func buildMemberLabels(members []api.WorkspaceMember) map[string]string {
	nameCounts := make(map[string]int, len(members))
	for _, m := range members {
		nameCounts[strings.ToLower(strings.TrimSpace(m.Name))]++
	}
	out := make(map[string]string, len(members))
	for _, m := range members {
		label := m.Name
		if label == "" || nameCounts[strings.ToLower(strings.TrimSpace(m.Name))] > 1 {
			label = m.Email
		}
		out[m.ID.String()] = label
	}
	return out
}

func sanitizeExportFilename(name string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(name) {
		switch {
		case r < 32 || r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), " .")
	if out == "" {
		return "export"
	}
	if utf8.RuneCountInString(out) > 80 {
		runes := []rune(out)
		out = string(runes[:80])
	}
	return out
}

func sanitizeSheetName(name string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(name) {
		switch r {
		case '\\', '/', '?', '*', '[', ']', ':':
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), " '")
	if out == "" {
		return "Data"
	}
	if utf8.RuneCountInString(out) > 31 {
		runes := []rune(out)
		out = strings.TrimSpace(string(runes[:31]))
	}
	return out
}

// exactFloat64 returns (f, true) only when rawNum converts to IEEE 754 float64
// and back with exact rational equality and at most 15 significant digits
// (Excel's numeric precision ceiling).
func exactFloat64(rawNum string) (float64, bool) {
	sigDigits := 0
	for i := 0; i < len(rawNum); i++ {
		if rawNum[i] >= '0' && rawNum[i] <= '9' {
			sigDigits++
		}
	}
	if sigDigits == 0 || sigDigits > 15 {
		return 0, false
	}
	f, err := strconv.ParseFloat(rawNum, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	rOrig, ok1 := new(big.Rat).SetString(rawNum)
	rFloat, ok2 := new(big.Rat).SetString(strconv.FormatFloat(f, 'f', -1, 64))
	if !ok1 || !ok2 || rOrig.Cmp(rFloat) != 0 {
		return 0, false
	}
	return f, true
}

func exportResultField(field tables.Field) tables.Field {
	if field.Type != fieldtypes.Formula {
		return field
	}
	var opts fieldtypes.FormulaOptions
	_ = json.Unmarshal(field.Options, &opts)
	switch opts.ResultType {
	case "number":
		field.Type = fieldtypes.Number
	case "boolean":
		field.Type = fieldtypes.Checkbox
	case "date":
		field.Type = fieldtypes.Date
	case "date and time":
		field.Type = fieldtypes.DateTime
	case "text":
		field.Type = fieldtypes.Text
	}
	return field
}

// exportCodec is the codec of an export field: a formula exports as the type
// of its result.
func exportCodec(field tables.Field) (cellCodec, tables.Field) {
	field = exportResultField(field)
	return cellCodecs[field.Type], field
}

func marshalExportJSONValue(val any, field tables.Field, members map[string]string) ([]byte, error) {
	if val == nil {
		return []byte("null"), nil
	}
	c, field := exportCodec(field)
	if c.json != nil {
		if b, ok, err := c.json(val, field, members); ok {
			return b, err
		}
	}
	return json.Marshal(val)
}

func formatExportText(val any, field tables.Field, locale string, members map[string]string) string {
	if val == nil {
		return ""
	}
	c, field := exportCodec(field)
	if c.text != nil {
		if s, ok := c.text(val, field, textEnv{locale: locale, members: members}); ok {
			return s
		}
	}
	if s, ok := val.(string); ok {
		return s
	}
	b, err := json.Marshal(val)
	if err != nil {
		return fmt.Sprint(val)
	}
	return string(b)
}

// xlsxCell is the value of one spreadsheet cell: typed where the codec has a
// typed form, else the text export.
func (x *xlsxSink) cell(field tables.Field, val any) any {
	c, field := exportCodec(field)
	if val == nil {
		return nil
	}
	if c.xlsx != nil {
		if cell, ok := c.xlsx(x, val, field); ok {
			return cell
		}
	}
	return formatExportText(val, field, x.locale, x.members)
}

func selectOptionName(optionsRaw json.RawMessage, id string) string {
	options, err := fieldtypes.SelectOptionsOf(optionsRaw)
	if err != nil {
		return id
	}
	if opt, ok := options.ByID(id); ok {
		return opt.Name
	}
	return id
}

// selectOptionNames names the option ids a multiple select value holds.
func selectOptionNames(optionsRaw json.RawMessage, val any) []string {
	ids := extractStringSlice(val)
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = selectOptionName(optionsRaw, id)
	}
	return names
}

func rawExactString(val any) string {
	switch v := val.(type) {
	case json.RawMessage:
		return strings.TrimSpace(string(v))
	case json.Number:
		return v.String()
	case int64:
		return strconv.FormatInt(v, 10)
	case int:
		return strconv.Itoa(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case string:
		return v
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return ""
		}
		return strings.Trim(string(b), `"`)
	}
}

func extractStringSlice(val any) []string {
	switch v := val.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case json.RawMessage:
		var out []string
		_ = json.Unmarshal(v, &out)
		return out
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return nil
		}
		var out []string
		_ = json.Unmarshal(b, &out)
		return out
	}
}

func extractAttachmentNames(val any) []string {
	b, err := json.Marshal(val)
	if err != nil {
		return nil
	}
	var files []api.Attachment
	if err := json.Unmarshal(b, &files); err != nil {
		return nil
	}
	names := make([]string, 0, len(files))
	for _, f := range files {
		if f.Name != "" {
			names = append(names, f.Name)
		}
	}
	return names
}
