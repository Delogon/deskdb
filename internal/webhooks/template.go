package webhooks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/kernel"
)

// A payload template is a JSON document whose strings may hold placeholders
// such as {{event}} or {{fields.<field id>}}. A string that is nothing but one
// placeholder becomes the value itself, keeping its JSON type; a placeholder
// inside a longer string is written as text.

var placeholderRE = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_.\-]+)\s*\}\}`)

// Placeholders that need no table.
var basicPlaceholders = map[string]bool{
	"id": true, "event": true, "webhookId": true, "workspaceId": true, "baseId": true,
	"tableId": true, "occurredAt": true, "bulk": true,
	"record": true, "record.id": true, "record.createdAt": true, "record.updatedAt": true,
}

// maxTemplateDepth bounds how deeply a template may nest.
const maxTemplateDepth = 32

// validateTemplate checks a template when it is saved. fields are the ids of
// the fields its placeholders may name: those of the webhook's table that its
// owner may see, or none without a table filter.
func validateTemplate(tmpl string, fields map[uuid.UUID]bool, hasTable bool) error {
	if strings.TrimSpace(tmpl) == "" {
		return nil
	}
	var doc any
	dec := json.NewDecoder(strings.NewReader(tmpl))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return kernel.Invalid("The payload template is not valid JSON: " + err.Error())
	}
	if dec.More() {
		return kernel.Invalid("The payload template must be one JSON value.")
	}
	return walkTemplate(doc, 0, func(s string) error {
		for _, m := range placeholderRE.FindAllStringSubmatch(s, -1) {
			if err := checkPlaceholder(m[1], fields, hasTable); err != nil {
				return err
			}
		}
		if strings.Contains(placeholderRE.ReplaceAllString(s, ""), "{{") {
			return kernel.Invalid(fmt.Sprintf("The payload template has an incomplete placeholder in %q.", s))
		}
		return nil
	})
}

func checkPlaceholder(name string, fields map[uuid.UUID]bool, hasTable bool) error {
	if basicPlaceholders[name] {
		return nil
	}
	if rest, ok := strings.CutPrefix(name, "fields."); ok {
		if !hasTable {
			return kernel.Invalid("Choose a table for the webhook to use field placeholders.")
		}
		id, err := uuid.Parse(rest)
		if err != nil || !fields[id] {
			return kernel.Invalid(fmt.Sprintf("The payload template names a field the table does not have: {{%s}}.", name))
		}
		return nil
	}
	return kernel.Invalid(fmt.Sprintf("The payload template has an unknown placeholder: {{%s}}.", name))
}

func walkTemplate(v any, depth int, visit func(string) error) error {
	if depth > maxTemplateDepth {
		return kernel.Invalid("The payload template is nested too deeply.")
	}
	switch v := v.(type) {
	case string:
		return visit(v)
	case []any:
		for _, item := range v {
			if err := walkTemplate(item, depth+1, visit); err != nil {
				return err
			}
		}
	case map[string]any:
		for k, item := range v {
			if err := visit(k); err != nil {
				return err
			}
			if err := walkTemplate(item, depth+1, visit); err != nil {
				return err
			}
		}
	}
	return nil
}

// renderTemplate fills a validated template with values. A placeholder
// without a value, such as a field of a deleted record, is null, or empty
// text inside a longer string.
func renderTemplate(tmpl string, values map[string]any) ([]byte, error) {
	var doc any
	dec := json.NewDecoder(strings.NewReader(tmpl))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("webhooks: template: %w", err)
	}
	out := fill(doc, values)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(out); err != nil {
		return nil, fmt.Errorf("webhooks: template: %w", err)
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func fill(v any, values map[string]any) any {
	switch v := v.(type) {
	case string:
		return fillString(v, values)
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = fill(item, values)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			key, _ := fillString(k, values).(string)
			if key == "" {
				key = k
			}
			out[key] = fill(item, values)
		}
		return out
	}
	return v
}

func fillString(s string, values map[string]any) any {
	if m := placeholderRE.FindStringSubmatchIndex(s); m != nil && m[0] == 0 && m[1] == len(s) {
		return values[s[m[2]:m[3]]]
	}
	return placeholderRE.ReplaceAllStringFunc(s, func(match string) string {
		name := placeholderRE.FindStringSubmatch(match)[1]
		switch v := values[name].(type) {
		case nil:
			return ""
		case string:
			return v
		default:
			b, err := json.Marshal(v)
			if err != nil {
				return ""
			}
			return string(b)
		}
	})
}
