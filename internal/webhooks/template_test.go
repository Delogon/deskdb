package webhooks

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
)

func TestTemplates(t *testing.T) {
	field := uuid.New()
	fields := map[uuid.UUID]bool{field: true}
	tmpl := `{"{{event}}": {"value": "{{fields.` + field.String() + `}}", "text": "id {{record.id}}: {{fields.` + field.String() + `}}", "n": 1.50, "none": "{{tableId}}"}}`
	if err := validateTemplate(tmpl, fields, true); err != nil {
		t.Fatal(err)
	}
	out, err := renderTemplate(tmpl, map[string]any{
		"event": "record.created", "record.id": "r1", "fields." + field.String(): []any{"a", "b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	got := doc["record.created"]
	if v, ok := got["value"].([]any); !ok || len(v) != 2 || got["text"] != `id r1: ["a","b"]` || got["n"] != 1.5 || got["none"] != nil {
		t.Fatalf("rendered %s", out)
	}

	for _, bad := range []string{
		`{"a": "{{record.secret}}"}`,
		`{"a": "{{fields.` + uuid.NewString() + `}}"}`,
		`[1] [2]`,
		`{"a": "{{ event"}`,
	} {
		if validateTemplate(bad, fields, true) == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
	if validateTemplate(`{"a": "{{fields.`+field.String()+`}}"}`, fields, false) == nil {
		t.Error("a field placeholder without a table was accepted")
	}
}
