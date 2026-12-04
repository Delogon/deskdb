package automations

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/kernel"
)

// maxTemplateRefs bounds the references of one template.
const maxTemplateRefs = 50

// templateRefs returns the references of a template, in order. A reference
// is written {{path}}, with optional spaces inside the braces.
func templateRefs(template string) ([]string, error) {
	var refs []string
	rest := template
	for {
		start := strings.Index(rest, "{{")
		if start < 0 {
			return refs, nil
		}
		end := strings.Index(rest[start:], "}}")
		if end < 0 {
			return nil, kernel.Invalid("A template has \"{{\" without a closing \"}}\".")
		}
		ref := strings.TrimSpace(rest[start+2 : start+end])
		if ref == "" {
			return nil, kernel.Invalid("A template has an empty reference.")
		}
		refs = append(refs, ref)
		if len(refs) > maxTemplateRefs {
			return nil, kernel.Invalid(fmt.Sprintf("A template has at most %d references.", maxTemplateRefs))
		}
		rest = rest[start+end+2:]
	}
}

// lookup follows a reference through the run's data. A path that leads
// nowhere is an empty value, as an empty field is.
func lookup(data map[string]any, ref string) any {
	var cur any = data
	for _, part := range strings.Split(ref, ".") {
		switch v := cur.(type) {
		case map[string]any:
			cur = v[part]
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(v) {
				return nil
			}
			cur = v[i]
		default:
			return nil
		}
	}
	return cur
}

// resolve returns what a value stands for in a run.
func resolve(data map[string]any, v api.AutomationValue) any {
	switch {
	case v.Ref != "":
		return lookup(data, v.Ref)
	case v.Template != "":
		return render(data, v.Template)
	default:
		return v.Value
	}
}

// render fills a template's references in as text.
func render(data map[string]any, template string) string {
	var b strings.Builder
	rest := template
	for {
		start := strings.Index(rest, "{{")
		if start < 0 {
			b.WriteString(rest)
			return b.String()
		}
		end := strings.Index(rest[start:], "}}")
		if end < 0 {
			b.WriteString(rest)
			return b.String()
		}
		b.WriteString(rest[:start])
		b.WriteString(text(lookup(data, strings.TrimSpace(rest[start+2:start+end]))))
		rest = rest[start+end+2:]
	}
}

// text is a value as a template shows it: text as it is, a list as its items
// separated by commas, anything else as JSON.
func text(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			parts[i] = text(item)
		}
		return strings.Join(parts, ", ")
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return ""
		}
		return string(raw)
	}
}

// plain turns a value into the plain JSON form that references walk:
// objects become maps, lists become slices.
func plain(v any) (map[string]any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}
