package tables

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/kernel"
)

func mustID(t *testing.T, text string) uuid.UUID {
	t.Helper()
	id, err := uuid.Parse(text)
	if err != nil {
		t.Fatalf("parse %q: %v", text, err)
	}
	return id
}

func TestCopyIDsRemapRewritesKnownIDsWhereverTheySit(t *testing.T) {
	state, copiedState := mustID(t, "0192a000-0000-7000-8000-000000000001"), mustID(t, "0192b000-0000-7000-8000-000000000001")
	priority, copiedPriority := mustID(t, "0192a000-0000-7000-8000-000000000002"), mustID(t, "0192b000-0000-7000-8000-000000000002")
	source, copyOfTable := mustID(t, "0192a000-0000-7000-8000-00000000000a"), mustID(t, "0192b000-0000-7000-8000-00000000000a")
	otherTable := mustID(t, "0192a000-0000-7000-8000-0000000000ff")
	option := mustID(t, "0192a000-0000-7000-8000-000000000100")
	ids := CopyIDs{
		Fields: map[uuid.UUID]uuid.UUID{state: copiedState, priority: copiedPriority},
		Tables: map[uuid.UUID]uuid.UUID{source: copyOfTable},
	}

	// A grid configuration as the web app saves it, next to what the options
	// of a select field and of a field that refers to its own table hold.
	raw := json.RawMessage(`{
		"columns": {"order": ["` + state.String() + `", "` + priority.String() + `"],
			"sizes": {"` + priority.String() + `": 18014398509482619}},
		"sorts": [{"fieldId": "` + priority.String() + `", "direction": "desc"}],
		"filter": {"operator": "and", "args": [{"fieldId": "` + state.String() + `", "operator": "eq", "value": "` + option.String() + `"}]},
		"locked": true, "search": "", "rowHeight": null,
		"targetTableId": "` + source.String() + `", "otherTableId": "` + otherTable.String() + `",
		"select": {"options": [{"id": "` + option.String() + `", "name": "To do"}]}
	}`)
	got, err := ids.Remap(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"columns": map[string]any{
			"order": []any{copiedState.String(), copiedPriority.String()},
			"sizes": map[string]any{copiedPriority.String(): json.Number("18014398509482619")},
		},
		"sorts":         []any{map[string]any{"fieldId": copiedPriority.String(), "direction": "desc"}},
		"filter":        map[string]any{"operator": "and", "args": []any{map[string]any{"fieldId": copiedState.String(), "operator": "eq", "value": option.String()}}},
		"locked":        true,
		"search":        "",
		"rowHeight":     nil,
		"targetTableId": copyOfTable.String(),
		"otherTableId":  otherTable.String(),
		"select":        map[string]any{"options": []any{map[string]any{"id": option.String(), "name": "To do"}}},
	}
	var decoded any
	if err := kernel.Unmarshal(got, &decoded); err != nil {
		t.Fatalf("the result is not JSON: %v", err)
	}
	if !containsAll(decoded, want) {
		t.Fatalf("the result is %s", got)
	}
}

// containsAll reports whether every value of want is in got, deeply, with
// numbers compared by their digits.
func containsAll(got, want any) bool {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok || len(g) != len(w) {
			return false
		}
		for key, value := range w {
			other, present := g[key]
			if !present || !containsAll(other, value) {
				return false
			}
		}
		return true
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			return false
		}
		for i := range w {
			if !containsAll(g[i], w[i]) {
				return false
			}
		}
		return true
	case json.Number:
		number, ok := got.(json.Number)
		return ok && number == w
	case nil:
		return got == nil
	default:
		return got == want
	}
}

func TestCopyIDsRemapLeavesADocumentAloneThatNamesNothing(t *testing.T) {
	ids := CopyIDs{Fields: map[uuid.UUID]uuid.UUID{
		mustID(t, "0192a000-0000-7000-8000-000000000001"): mustID(t, "0192b000-0000-7000-8000-000000000001"),
	}}
	for _, raw := range []json.RawMessage{
		nil,
		json.RawMessage(`null`),
		json.RawMessage(`{"format":"integer","precision":0}`),
		json.RawMessage(`{"options":[{"id":"0192a000-0000-7000-8000-000000000100","name":"To do","color":"#a3a3a3"}]}`),
		json.RawMessage(`{"format":"integer","precision":0}`),
	} {
		got, err := ids.Remap(raw)
		if err != nil {
			t.Fatalf("remap %s: %v", raw, err)
		}
		if string(got) != string(raw) {
			t.Fatalf("remap %s gave %s, want it unchanged", raw, got)
		}
	}
}

func TestCopyIDsRemapRefusesWhatIsNotJSON(t *testing.T) {
	ids := CopyIDs{}
	if _, err := ids.Remap(json.RawMessage(`{"a":`)); err == nil {
		t.Fatal("a broken document was accepted")
	}
}

func TestCopyIDsRemapRewritesRecordsOfALinkValue(t *testing.T) {
	link, copiedLink := mustID(t, "0192a000-0000-7000-8000-000000000003"), mustID(t, "0192b000-0000-7000-8000-000000000003")
	record, copiedRecord := mustID(t, "0192a000-0000-7000-8000-0000000000aa"), mustID(t, "0192b000-0000-7000-8000-0000000000aa")
	stranger := mustID(t, "0192a000-0000-7000-8000-0000000000bb")
	ids := CopyIDs{
		Fields:  map[uuid.UUID]uuid.UUID{link: copiedLink},
		Records: map[uuid.UUID]uuid.UUID{record: copiedRecord},
	}
	// A record of a template: its values keyed by field, its link naming
	// records by id.
	raw, err := ids.Remap(json.RawMessage(`{"` + link.String() + `": ["` + record.String() + `", "` + stranger.String() + `"]}`))
	if err != nil {
		t.Fatal(err)
	}
	var values map[string][]string
	if err := kernel.Unmarshal(raw, &values); err != nil {
		t.Fatal(err)
	}
	got := values[copiedLink.String()]
	if len(got) != 2 || got[0] != copiedRecord.String() || got[1] != stranger.String() {
		t.Fatalf("got %v: the record the map knows must be rewritten and the other left alone", got)
	}
	if _, ok := values[link.String()]; ok {
		t.Fatal("the key was not rewritten to the copied field")
	}
}
