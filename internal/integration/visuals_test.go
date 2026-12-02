package integration

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
)

func TestGridColorRulesAndExactColumnSummaries(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Research")
	table := createTable(admin, base.ID, "Experiments")
	name := primary(admin, table)
	amount := addField(admin, table.ID, "Amount", "number", nil)
	stage := addField(admin, table.ID, "Stage choice", "singleSelect", map[string]any{
		"options": []map[string]string{{"name": "Queued", "color": "#127f9b"}},
	})
	due := addField(admin, table.ID, "Due", "date", nil)
	done := addField(admin, table.ID, "Done", "checkbox", nil)
	stageValue := optionIDs(stage)["Queued"]
	addRecordsWith(admin, table.ID, []api.RecordInput{
		{Values: map[string]any{
			name.ID.String(): "Visible first", stage.ID.String(): stageValue, due.ID.String(): "2026-09-20",
			amount.ID.String(): json.RawMessage("9007199254740993"), done.ID.String(): true,
		}},
		{Values: map[string]any{
			name.ID.String(): "Visible second", stage.ID.String(): stageValue, due.ID.String(): "2026-09-19",
			amount.ID.String(): json.RawMessage("9007199254740994"),
		}},
		{Values: map[string]any{name.ID.String(): "Excluded", amount.ID.String(): 5}},
	})

	rules := []api.GridColorRule{
		{Color: "#3b6ded", Filter: &api.Filter{FieldID: &name.ID, Operator: "eq", Value: "Visible first"}},
		{FieldID: &amount.ID, Color: "#da3636", Filter: &api.Filter{
			FieldID: &amount.ID, Operator: "gte", Value: json.RawMessage("9007199254740994"),
		}},
	}
	result := query(admin, table.ID, api.RecordsQuery{Search: "Visible", ColorByFieldID: &stage.ID, ColorRules: rules})
	if len(result.Records) != 2 || result.Records[0].RowColor != "#3b6ded" ||
		result.Records[1].RowColor != "#127f9b" || result.Records[1].CellColors[amount.ID.String()] != "#da3636" ||
		len(result.Records[0].CellColors) != 0 {
		t.Fatalf("unexpected matched colors: %+v", result.Records)
	}

	summaries := []api.ColumnSummary{
		{FieldID: amount.ID, Operator: "average"}, {FieldID: stage.ID, Operator: "unique"},
		{FieldID: due.ID, Operator: "earliest"}, {FieldID: done.ID, Operator: "checked"},
	}
	var totals map[string]any
	response := admin.ok(http.MethodPost, url("tables", table.ID.String(), "records", "summaries"),
		api.RecordSummariesQuery{Search: "Visible", Columns: summaries}, &totals)
	if !bytes.Contains(response.body, []byte(`9007199254740993.5`)) ||
		totals[stage.ID.String()] != float64(1) || totals[done.ID.String()] != float64(1) || totals[due.ID.String()] != "2026-09-19" {
		t.Fatalf("unexpected full-result summaries: %s", response.body)
	}
	var view api.View
	admin.ok(http.MethodPatch, url("views", table.Views[0].ID.String()), map[string]any{
		"config": map[string]any{"summaries": summaries, "colorByFieldId": stage.ID, "colorRules": rules},
	}, &view)
	config := view.Config.(map[string]any)
	if config["colorByFieldId"] != stage.ID.String() || len(config["summaries"].([]any)) != 4 ||
		len(config["colorRules"].([]any)) != 2 {
		t.Fatalf("visual settings did not persist: %+v", config)
	}
	admin.send(http.MethodPost, url("tables", table.ID.String(), "records", "summaries"), api.RecordSummariesQuery{
		Columns: []api.ColumnSummary{{FieldID: stage.ID, Operator: "average"}},
	}).refused(http.StatusUnprocessableEntity, "numeric")
}
