package integration

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/google/uuid"
)

func TestFormulaRecordRead(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Formula test")
	table := createTable(admin, base.ID, "Items")
	price := addField(admin, table.ID, "Price", "number", map[string]any{"format": "decimal", "precision": 2})
	formula := addField(admin, table.ID, "Total", "formula", map[string]any{"formula": "{Price} + 0.1"})
	chained := addField(admin, table.ID, "Double", "formula", map[string]any{"formula": "{Total} * 2"})
	stored := addRecordsWith(admin, table.ID, []api.RecordInput{{Values: map[string]any{price.ID.String(): 0.2}}})
	page := query(admin, table.ID, api.RecordsQuery{})
	if len(page.Records) != 1 {
		t.Fatalf("got %d records", len(page.Records))
	}
	got, err := json.Marshal(page.Records[0].Values[formula.ID.String()])
	if err != nil || string(got) != "0.3" {
		t.Fatalf("formula = %s, error %v", got, err)
	}
	if got := page.Records[0].Values[chained.ID.String()]; got != 0.6 {
		t.Fatalf("chained formula = %v", got)
	}
	updateField(admin, price.ID, map[string]any{"name": "Renamed"}).wantStatus(http.StatusOK)
	updateRecords(admin, table.ID, api.RecordPatch{ID: stored[0].ID, Values: map[string]any{price.ID.String(): 0.4}})
	filter := condition(fieldtypes.OpEq, chained, 1)
	page = query(admin, table.ID, api.RecordsQuery{Filter: &filter, Sorts: []api.Sort{{FieldID: formula.ID}}, Limit: 1})
	if len(page.Records) != 1 {
		t.Fatalf("formula filter returned %d records", len(page.Records))
	}
	var groupResult api.RecordGroupsResult
	admin.ok(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/records/groups", api.RecordGroupsQuery{GroupFields: []uuid.UUID{formula.ID}, SummaryFields: []uuid.UUID{chained.ID}}, &groupResult)
	groups := groupResult.Groups
	if len(groups) != 1 || groups[0].Count != 1 {
		t.Fatalf("groups = %+v", groups)
	}
	var summaries map[string]any
	answer := admin.ok(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/records/summaries", api.RecordSummariesQuery{Columns: []api.ColumnSummary{{FieldID: formula.ID, Operator: "sum"}}}, &summaries)
	if !bytes.Contains(answer.body, []byte("0.5")) {
		t.Fatalf("summary = %s", answer.body)
	}
	exported := admin.send(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/export", api.ExportRequest{Format: "json", FieldIDs: []uuid.UUID{formula.ID}})
	exported.wantStatus(http.StatusOK)
	if !bytes.Contains(exported.body, []byte(`"Total":0.5`)) {
		t.Fatalf("export = %s", exported.body)
	}
	addRecordsWith(admin, table.ID, []api.RecordInput{{Values: map[string]any{price.ID.String(): 0.9}}})
	first := query(admin, table.ID, api.RecordsQuery{Sorts: []api.Sort{{FieldID: formula.ID}}, Limit: 1})
	if first.NextCursor == "" {
		t.Fatal("missing cursor")
	}
	second := query(admin, table.ID, api.RecordsQuery{Sorts: []api.Sort{{FieldID: formula.ID}}, Limit: 1, Cursor: first.NextCursor})
	if len(second.Records) != 1 || second.Records[0].ID == first.Records[0].ID {
		t.Fatalf("bad formula pagination: %+v", second)
	}
	admin.send(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/fields", map[string]any{"name": "Invalid", "type": "formula", "options": map[string]any{"formula": "{Missing} + 1"}}).refused(http.StatusUnprocessableEntity, "Missing")
	admin.send(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/records", api.RecordsCreate{Records: []api.RecordInput{{Values: map[string]any{formula.ID.String(): 2}}}}).refused(http.StatusUnprocessableEntity, "automatically")
	updateField(admin, formula.ID, map[string]any{"options": map[string]any{"formula": "{Double} + 1"}}).refused(http.StatusUnprocessableEntity, "depend on itself")
	deleteRecords(admin, table.ID, stored[0].ID)
	restore(admin, trashItem(admin, ws.ID, "record", stored[0].ID)).wantStatus(http.StatusOK)
	var restored api.Record
	getRecord(admin, table.ID, stored[0].ID).into(&restored)
	if restored.Values[formula.ID.String()] != 0.5 {
		t.Fatalf("restored formula = %v", restored.Values[formula.ID.String()])
	}
}

func TestFormulaExactAndRuntimeNull(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Exact")
	table := createTable(admin, base.ID, "Items")
	input := addField(admin, table.ID, "Input", "number", map[string]any{"format": "decimal", "precision": 2})
	formula := addField(admin, table.ID, "Result", "formula", map[string]any{"formula": "{Input} + 0.1"})
	blank := addField(admin, table.ID, "Undefined", "formula", map[string]any{"formula": "1 / 0"})
	addRecordsWith(admin, table.ID, []api.RecordInput{{Values: map[string]any{input.ID.String(): json.RawMessage("9007199254740993.20")}}})
	exported := admin.send(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/export", api.ExportRequest{Format: "json", FieldIDs: []uuid.UUID{formula.ID, blank.ID}})
	exported.wantStatus(http.StatusOK)
	if !bytes.Contains(exported.body, []byte(`"Result":9007199254740993.3`)) || !bytes.Contains(exported.body, []byte(`"Undefined":null`)) {
		t.Fatalf("export = %s", exported.body)
	}
}

func TestFormulaRuntimeDiagnostics(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Formula errors")
	table := createTable(admin, base.ID, "Items")
	name := primary(admin, table)
	input := addField(admin, table.ID, "Divisor", "number", nil)
	formula := addField(admin, table.ID, "Ratio", "formula", map[string]any{"formula": "12 / {Divisor}"})
	if !formula.ReadOnly {
		t.Fatal("the record UI must receive formula fields as read-only")
	}
	chained := addField(admin, table.ID, "Double", "formula", map[string]any{"formula": "{Ratio} * 2"})
	conditional := addField(admin, table.ID, "Guarded", "formula", map[string]any{"formula": "IF({Divisor} = 0, BLANK(), {Ratio})"})
	stored := addRecordsWith(admin, table.ID, []api.RecordInput{
		{Values: map[string]any{name.ID.String(): "Zero", input.ID.String(): 0}},
		{Values: map[string]any{name.ID.String(): "Blank"}},
		{Values: map[string]any{name.ID.String(): "Two", input.ID.String(): 2}},
	})

	page := query(admin, table.ID, api.RecordsQuery{
		ColorRules: []api.GridColorRule{
			{Color: "#3b6ded", Filter: &api.Filter{FieldID: &name.ID, Operator: "eq", Value: "Zero"}},
		},
	})
	if len(page.Records) != 3 {
		t.Fatalf("got %d records, want 3", len(page.Records))
	}
	zero, blank, two := page.Records[0], page.Records[1], page.Records[2]
	if zero.RowColor != "#3b6ded" || zero.Values[input.ID.String()] != float64(0) ||
		len(zero.Errors) != 2 || zero.Errors[formula.ID.String()].Code != "divisionByZero" ||
		zero.Errors[chained.ID.String()].Code != "divisionByZero" {
		t.Fatalf("zero record = %+v", zero)
	}
	for _, row := range []api.Record{zero, blank} {
		if row.Values[formula.ID.String()] != nil || row.Values[conditional.ID.String()] != nil {
			t.Fatalf("blank formula values = %+v", row.Values)
		}
	}
	if len(blank.Errors) != 0 || len(two.Errors) != 0 || two.Values[formula.ID.String()] != float64(6) {
		t.Fatalf("blank and valid records = %+v, %+v", blank, two)
	}
	projected := query(admin, table.ID, api.RecordsQuery{FieldIds: []uuid.UUID{name.ID}})
	if len(projected.Records[0].Errors) != 0 {
		t.Fatalf("the projection returned unrequested diagnostics: %+v", projected.Records[0].Errors)
	}

	var detail api.Record
	path := apiPrefix + "/tables/" + table.ID.String() + "/records/" + stored[0].ID.String()
	admin.ok(http.MethodGet, path, nil, &detail)
	if detail.Errors[formula.ID.String()].Message == "" {
		t.Fatalf("single-record response = %+v", detail)
	}

	updateRecords(admin, table.ID, api.RecordPatch{ID: zero.ID, Values: map[string]any{input.ID.String(): 3}})
	var recovered api.Record
	admin.ok(http.MethodGet, path, nil, &recovered)
	if len(recovered.Errors) != 0 || recovered.Values[chained.ID.String()] != float64(8) {
		t.Fatalf("corrected record = %+v", recovered)
	}
}
