package integration

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/kernel"
)

func TestGridSearchRespectsVisibleFieldsAndSavedFilters(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Search")
	table := createTable(admin, base.ID, "Notes")
	name := primary(admin, table)
	amount := addField(admin, table.ID, "Amount", "number", nil)
	stage := addField(admin, table.ID, "Stage choice", "singleSelect", map[string]any{
		"options": []map[string]string{{"name": "Needs review (100%)"}},
	})
	addRecordsWith(admin, table.ID, []api.RecordInput{
		{Values: map[string]any{
			name.ID.String():   "Proposal",
			amount.ID.String(): json.RawMessage("9007199254740993"),
			stage.ID.String():  optionIDs(stage)["Needs review (100%)"],
		}},
		{Values: map[string]any{name.ID.String(): "Needs review 100%", amount.ID.String(): 2}},
		{Values: map[string]any{name.ID.String(): "Notes without a match", amount.ID.String(): 3}},
	})

	viewConfig := map[string]any{
		"search": "  100% ",
		"filter": api.Filter{Operator: "and", Args: []api.Filter{
			{Operator: "gte", FieldID: &amount.ID, Value: 2},
			{Operator: "or", Args: []api.Filter{
				{Operator: "contains", FieldID: &name.ID, Value: "review"},
				{Operator: "eq", FieldID: &amount.ID, Value: json.RawMessage("9007199254740993")},
			}},
		}},
	}
	viewPath := url("views", table.Views[0].ID.String())
	var saved api.View
	result := admin.ok(http.MethodPatch, viewPath, map[string]any{"config": viewConfig}, &saved)
	config := saved.Config.(map[string]any)
	if got := config["search"]; got != "100%" {
		t.Fatalf("saved search = %v", got)
	}
	if !bytes.Contains(result.body, []byte("9007199254740993")) {
		t.Fatalf("saved filter rounded its integer: %s", result.body)
	}
	admin.send(http.MethodPatch, viewPath, map[string]any{"config": map[string]any{
		"filter": api.Filter{Operator: "contains", FieldID: &amount.ID, Value: "9"},
	}}).refused(http.StatusUnprocessableEntity, "operator")

	var filter api.Filter
	data, err := json.Marshal(viewConfig["filter"])
	if err != nil {
		t.Fatal(err)
	}
	// The production decoder preserves exact JSON numbers for nested filter values.
	if err := kernel.Unmarshal(data, &filter); err != nil {
		t.Fatal(err)
	}
	q := api.RecordsQuery{
		Search: "100%", Filter: &filter, IncludeCount: true,
		Sorts: []api.Sort{{FieldID: amount.ID, Direction: api.Descending}},
	}
	match := query(admin, table.ID, q)
	if match.Total == nil || *match.Total != 2 || len(match.Records) != 2 ||
		match.Records[0].Values[name.ID.String()] != "Proposal" {
		t.Fatalf("results with search and filter = %+v", match)
	}
	q.SearchFieldIds = []uuid.UUID{name.ID}
	visible := query(admin, table.ID, q)
	if visible.Total == nil || *visible.Total != 1 || visible.Records[0].Values[name.ID.String()] != "Needs review 100%" {
		t.Fatalf("search with a hidden select field = %+v", visible)
	}
}
