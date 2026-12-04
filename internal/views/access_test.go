package views

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestNarrowConfigRemovesEveryReferenceToAHiddenField(t *testing.T) {
	hidden := uuid.MustParse("00000000-0000-7000-8000-000000000001")
	shown := uuid.MustParse("00000000-0000-7000-8000-000000000002")
	visible := func(id uuid.UUID) bool { return id != hidden }
	var config any
	raw := `{
		"groupBy": "` + hidden.String() + `",
		"search": "x",
		"columns": {"order": ["` + hidden.String() + `", "` + shown.String() + `"],
		            "widths": {"` + hidden.String() + `": 120, "` + shown.String() + `": 80}},
		"sorts": [{"fieldId": "` + hidden.String() + `", "direction": "asc"},
		          {"fieldId": "` + shown.String() + `", "direction": "desc"}],
		"filter": {"operator": "and", "args": [
			{"operator": "gt", "fieldId": "` + hidden.String() + `", "value": 100000},
			{"operator": "contains", "fieldId": "` + shown.String() + `", "value": "a"}]},
		"form": {"fields": [{"fieldId": "` + hidden.String() + `", "label": "Salary"}]}
	}`
	if err := json.Unmarshal([]byte(raw), &config); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(narrowConfig(config, visible))
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	for _, leak := range []string{hidden.String(), "100000", "Salary", "groupBy"} {
		if strings.Contains(text, leak) {
			t.Errorf("the narrowed config still holds %q: %s", leak, text)
		}
	}
	for _, kept := range []string{shown.String(), `"search":"x"`, `"direction":"desc"`, `"value":"a"`} {
		if !strings.Contains(text, kept) {
			t.Errorf("the narrowed config lost %q: %s", kept, text)
		}
	}
}
