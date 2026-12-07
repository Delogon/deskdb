package integration

// M7-D17: the import proposes a time series and a hierarchy, and carries both
// out when asked.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
)

func sensorCSV(rows int) string {
	var sb strings.Builder
	sb.WriteString("Timestamp,Device,Temperature,Humidity\n")
	start := time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC)
	devices := 20
	for i := range rows {
		at := start.Add(time.Duration(i/devices) * 5 * time.Minute)
		d := i % devices
		fmt.Fprintf(&sb, "%s,dev-%02d,%.1f,%d\n", at.Format("2006-01-02 15:04:05"), d, 15+float64((i*7)%100)/10, 40+(i*3)%30)
	}
	return sb.String()
}

func previewOf(t *testing.T, c *client, tableID string, text string) api.ImportPreview {
	t.Helper()
	var out api.ImportPreview
	res := sendMultipart(c, url("tables", tableID, "import", "preview"), map[string]string{"text": text}, "", "", nil)
	res.wantStatus(http.StatusOK)
	res.into(&out)
	return out
}

func TestImportProposesATimeSeriesAndCreatesIt(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Plant")
	table := createTable(admin, base.ID, "Inbox")
	csv := sensorCSV(12000)

	pre := previewOf(t, admin, table.ID.String(), csv)
	ts := pre.Suggestions.TimeSeries
	if ts == nil {
		t.Fatalf("no time series proposed for a sensor log: %+v", pre.Suggestions)
	}
	if ts.TimeColumn != 0 || len(ts.SeriesColumns) != 1 || ts.SeriesColumns[0] != 1 || len(ts.MeasureColumns) != 2 || ts.Series != 20 || ts.IntervalSeconds != 300 {
		t.Fatalf("proposal: %+v", ts)
	}
	raw, _ := json.Marshal(pre.Suggestions)
	for _, secret := range []string{"dev-07", "2025-03-01"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("a suggestion carries a cell value (%s): %s", secret, raw)
		}
	}

	// Declined: the same file imported plainly makes an ordinary table's records.
	plain := api.ImportPlan{Mode: "append", HasHeader: true, Columns: []api.ImportColumnMap{
		{Index: 0, Action: "create", FieldName: "At", FieldType: "dateTime"},
		{Index: 1, Action: "create", FieldName: "Device", FieldType: "text"},
		{Index: 2, Action: "skip"}, {Index: 3, Action: "skip"},
	}}
	b, _ := json.Marshal(plain)
	var res api.ImportResult
	r := sendMultipart(admin, url("tables", table.ID.String(), "import"), map[string]string{"text": csv, "plan": string(b)}, "", "", nil)
	r.wantStatus(http.StatusOK)
	r.into(&res)
	if !res.Applied || res.CreatedTable != nil || res.Created != 12000 {
		t.Fatalf("plain import: %+v", res)
	}

	// Accepted.
	accept := api.ImportPlan{Mode: "append", HasHeader: true,
		TimeSeries: &api.ImportTimeSeriesPlan{TableName: "Readings", TimeColumn: 0, SeriesColumns: []int{1}},
		Columns: []api.ImportColumnMap{
			{Index: 2, Action: "create", FieldName: "Temperature", FieldType: "number"},
			{Index: 3, Action: "create", FieldName: "Humidity", FieldType: "number"},
		}}
	b, _ = json.Marshal(accept)
	res = api.ImportResult{}
	r = sendMultipart(admin, url("tables", table.ID.String(), "import"), map[string]string{"text": csv, "plan": string(b)}, "", "", nil)
	r.wantStatus(http.StatusOK)
	r.into(&res)
	if !res.Applied || res.CreatedTable == nil || !res.CreatedTable.TimeSeries || res.Created != 12000 {
		t.Fatalf("time-series import: %+v", res)
	}
	created := getTable(admin, res.CreatedTable.ID)
	if created.Storage.Kind != "time_series" || len(created.Storage.SeriesFieldIDs) != 1 {
		t.Fatalf("storage: %+v", created.Storage)
	}
	if f := fieldNamed(admin, created, "Temperature"); f.ID.String() == "" {
		t.Fatalf("the first measure should take the value field: %+v", created.Fields)
	}
}

func TestImportDoesNotProposeATimeSeriesWithoutTheRightToCreateTables(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Plant")
	table := createTable(admin, base.ID, "Inbox")
	editor := s.member(ws.ID, "ed@example.org", "Ed", authz.RoleEditor)
	if pre := previewOf(t, editor, table.ID.String(), sensorCSV(10000)); pre.Suggestions.TimeSeries == nil {
		t.Fatal("an editor may create tables and was not offered the time series")
	}
	// Personal data in the base keeps structure changes from a member without
	// the permission: they cannot create the table, so they are not offered it.
	other := createTable(admin, base.ID, "People")
	admin.ok(http.MethodPut, url("tables", other.ID.String(), "personal-data"), map[string]any{"personalData": true}, nil)
	if pre := previewOf(t, editor, table.ID.String(), sensorCSV(10000)); pre.Suggestions.TimeSeries != nil || pre.Suggestions.Hierarchy != nil {
		t.Fatalf("an editor was offered %+v", pre.Suggestions)
	}
	if pre := previewOf(t, admin, table.ID.String(), sensorCSV(10000)); pre.Suggestions.TimeSeries == nil {
		t.Fatal("the admin was not offered the time series")
	}
}

const orgChart = "Employee ID,Name,Manager ID\n1,Ada,\n2,Bob,1\n3,Cy,1\n4,Di,2\n5,Eve,9\n"

func hierarchyPlan(name api.Field, parent, key int) api.ImportPlan {
	return api.ImportPlan{Mode: "append", HasHeader: true, Hierarchy: &api.ImportHierarchyPlan{ParentColumn: parent, KeyColumn: key},
		Columns: []api.ImportColumnMap{
			{Index: 0, Action: "create", FieldName: "Employee ID", FieldType: "text"},
			{Index: 1, Action: "map", FieldID: &name.ID},
			{Index: 2, Action: "skip"},
		}}
}

func TestImportHierarchyReportsMissingParentsAndRefusesLoops(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Org")
	table := createTable(admin, base.ID, "People")

	pre := previewOf(t, admin, table.ID.String(), orgChart)
	h := pre.Suggestions.Hierarchy
	if h == nil || h.ParentColumn != 2 || h.KeyColumn != 0 || h.Missing != 1 || h.Loop {
		t.Fatalf("hierarchy proposal: %+v", h)
	}

	run := func(table api.Table, text string) api.ImportResult {
		b, _ := json.Marshal(hierarchyPlan(primary(admin, table), 2, 0))
		var res api.ImportResult
		r := sendMultipart(admin, url("tables", table.ID.String(), "import"), map[string]string{"text": text, "plan": string(b)}, "", "", nil)
		r.wantStatus(http.StatusOK)
		r.into(&res)
		return res
	}
	res := run(table, orgChart)
	if !res.Applied || res.Created != 5 || res.MissingParentCount != 1 || len(res.MissingParents) != 1 || res.MissingParents[0].Row != 6 {
		t.Fatalf("import: %+v", res)
	}
	parent := fieldNamed(admin, getTable(admin, table.ID), "Parent")
	if parent.Link == nil || !parent.Link.Hierarchy {
		t.Fatalf("the parent field is no hierarchy: %+v", parent)
	}
	withParent := 0
	for _, rec := range query(admin, table.ID, api.RecordsQuery{}).Records {
		if len(linked(t, rec, parent)) == 1 {
			withParent++
		}
	}
	if withParent != 3 {
		t.Fatalf("%d records have a parent, want 3", withParent)
	}

	loop := "Employee ID,Name,Manager ID\n1,Ada,3\n2,Bob,1\n3,Cy,2\n"
	if pre := previewOf(t, admin, table.ID.String(), loop); pre.Suggestions.Hierarchy == nil || !pre.Suggestions.Hierarchy.Loop {
		t.Fatalf("a loop must be flagged: %+v", pre.Suggestions.Hierarchy)
	}
	table = createTable(admin, base.ID, "Looped")
	res = run(table, loop)
	if res.Applied || len(res.Errors) == 0 || !strings.Contains(res.Errors[len(res.Errors)-1].Message, "circle") {
		t.Fatalf("a loop was imported: %+v", res)
	}
	if n := len(query(admin, table.ID, api.RecordsQuery{}).Records); n != 0 {
		t.Fatalf("a refused import left %d records", n)
	}
	for _, f := range getTable(admin, table.ID).Fields {
		if f.Name == "Parent" {
			t.Fatalf("a refused import left the parent field: %+v", f)
		}
	}
}
