package integration

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
)

func TestGridGroupingSummarizesTheFullFilteredResult(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Research")
	table := createTable(admin, base.ID, "Experiments")
	name := primary(admin, table)
	stage := addField(admin, table.ID, "Stage choice", "singleSelect", map[string]any{
		"options": []map[string]string{{"name": "Queued"}, {"name": "Done"}},
	})
	amount := addField(admin, table.ID, "Amount", "number", nil)
	category := addField(admin, table.ID, "Category", "text", nil)
	options := optionIDs(stage)
	addRecordsWith(admin, table.ID, []api.RecordInput{
		{Values: map[string]any{name.ID.String(): "Visible first", stage.ID.String(): options["Queued"], category.ID.String(): "One", amount.ID.String(): json.RawMessage("9007199254740993")}},
		{Values: map[string]any{name.ID.String(): "Visible second", stage.ID.String(): options["Queued"], category.ID.String(): "Two", amount.ID.String(): json.RawMessage("9007199254740993")}},
		{Values: map[string]any{name.ID.String(): "Visible third", stage.ID.String(): options["Done"], category.ID.String(): "One", amount.ID.String(): 3}},
		{Values: map[string]any{name.ID.String(): "Excluded", stage.ID.String(): options["Queued"], category.ID.String(): "Two", amount.ID.String(): 10}},
		{Values: map[string]any{name.ID.String(): "Visible empty", category.ID.String(): "Three"}},
	})

	spec := api.RecordGroupsQuery{
		GroupFields: []uuid.UUID{stage.ID, category.ID}, SummaryFields: []uuid.UUID{amount.ID},
		Search: "visible", SearchFieldIDs: []uuid.UUID{name.ID},
	}
	var result api.RecordGroupsResult
	url := apiPrefix + "/tables/" + table.ID.String() + "/records/groups"
	answer := admin.ok(http.MethodPost, url, spec, &result)
	groups := result.Groups
	if !bytes.Contains(answer.body, []byte("18014398509481986")) {
		t.Fatalf("group summary did not preserve the exact sum: %s", answer.body)
	}
	var matchedParent, matchedChild, matchedEmpty bool
	for _, group := range groups {
		switch {
		case sameJSON(group.Values, []any{options["Queued"]}):
			matchedParent = group.Count == 2
		case sameJSON(group.Values, []any{options["Queued"], "Two"}):
			matchedChild = group.Count == 1
		case sameJSON(group.Values, []any{nil, "Three"}):
			matchedEmpty = group.Count == 1
		}
	}
	if !matchedParent || !matchedChild || !matchedEmpty {
		t.Fatalf("missing grouped prefixes: %+v", groups)
	}

	config := map[string]any{"groups": []map[string]string{
		{"fieldId": stage.ID.String(), "direction": api.Descending},
		{"fieldId": category.ID.String(), "direction": api.Ascending},
	}}
	var view api.View
	admin.ok(http.MethodPatch, apiPrefix+"/views/"+table.Views[0].ID.String(),
		map[string]any{"config": config}, &view)
	if !sameJSON(view.Config.(map[string]any)["groups"], config["groups"]) {
		t.Fatalf("group levels did not persist: %+v", view.Config)
	}
}
