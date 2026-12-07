package integration

// M7-D18: read-only SQL on the data shapes (contracts section 15). A
// time series table is one view, its partitions do not appear, and a
// reference field reads as the id of the record it points at. A summary table
// is a view like any table, with a row per bucket and series.

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/timeseries/manage"
)

func TestSQLViewsOnATimeSeriesAndItsReference(t *testing.T) {
	f := newSQLFixture(t)
	ada := f.ada
	machines := createTable(ada, f.base.ID, "Machines")
	pump := addRecords(ada, machines, "Pump 1")[0]

	var created api.Table
	ada.ok(http.MethodPost, apiPrefix+"/bases/"+f.base.ID.String()+"/tables", map[string]any{"name": "Readings", "storage": map[string]any{
		"kind": "time_series", "timeFieldName": "At", "partitionWidth": "day",
		"seriesFields": []map[string]any{{"name": "Machine", "type": "reference", "options": map[string]any{"tableId": machines.ID.String()}}},
	}}, &created)
	readings := getTable(ada, created.ID)
	at, machine, value := fieldNamed(ada, readings, "At"), fieldNamed(ada, readings, "Machine"), fieldNamed(ada, readings, "Value")
	// Readings on three days: a partition each (the write makes the ones that are missing).
	day := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
	var inputs []api.RecordInput
	for i := 0; i < 3; i++ {
		inputs = append(inputs, api.RecordInput{Values: map[string]any{
			at.ID.String(): day.AddDate(0, 0, i*40).Format(time.RFC3339), machine.ID.String(): pump.ID.String(), value.ID.String(): 1.5 + float64(i),
		}})
	}
	addRecordsWith(ada, readings.ID, inputs)
	if n := f.s.count(`SELECT count(*) FROM pg_inherits i JOIN pg_class p ON p.oid = i.inhparent WHERE p.relname = (SELECT physical_name FROM deskdb.tables WHERE id = $1)`, readings.ID); n < 3 {
		t.Fatalf("the table has %d partitions, the test needs several", n)
	}
	// The setting of the base has to see the new table: the next statement refreshes the views.
	if n := f.count(t, `SELECT "At", "Value" FROM "Readings" ORDER BY "At"`); n != 3 {
		t.Fatalf("the time series reads %d rows through its view", n)
	}
	if v := f.one(t, `SELECT count(*) FROM "Readings"`); fmt.Sprint(v) != "3" {
		t.Errorf("count through the view: %v", v)
	}
	// The reference is the id of the record it points at, so it joins.
	if v := f.one(t, `SELECT "Machine"::text FROM "Readings" LIMIT 1`); fmt.Sprint(v) != pump.ID.String() {
		t.Errorf("the reference reads %v, want the id %s", v, pump.ID)
	}
	if v := f.one(t, `SELECT count(*) FROM "Readings" r JOIN "Machines" m ON m.id = r."Machine" WHERE m."Name" = 'Pump 1'`); fmt.Sprint(v) != "3" {
		t.Errorf("a join through the reference: %v", v)
	}

	// One view per table: neither the partitions nor any side table is listed or readable.
	part := sqlPart(t, f.agent, f.base.ID.String())
	var names []string
	for _, v := range part["views"].([]any) {
		names = append(names, fmt.Sprint(v.(map[string]any)["view"]))
	}
	got := strings.Join(names, ",")
	for _, want := range []string{"Readings", "Machines", "Tasks"} {
		if strings.Count(","+got+",", ","+want+",") != 1 {
			t.Errorf("the views %q lack exactly one %q", got, want)
		}
	}
	if len(names) != 3 {
		t.Errorf("%d views for three tables: %s", len(names), got)
	}
	// Partitions and the physical names are out of reach.
	schema, physical := f.s.physical(readings.ID)
	f.refused(t, fmt.Sprintf(`SELECT * FROM %q.%q`, schema, physical))
	var partition string
	if err := f.s.pool.QueryRow(t.Context(), `SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
		JOIN pg_class p ON p.oid = i.inhparent WHERE p.relname = $1 LIMIT 1`, physical).Scan(&partition); err != nil {
		t.Fatal(err)
	}
	f.refused(t, fmt.Sprintf(`SELECT * FROM %q.%q`, schema, partition))
	f.refused(t, fmt.Sprintf(`SELECT * FROM %q`, partition))
}

// A summary table is one view with a row per bucket and series; it reads like
// the records it summarises, and nothing can be written through it.
func TestSQLViewsOnASummaryTable(t *testing.T) {
	f := newSQLFixture(t)
	ada := f.ada
	var created api.Table
	ada.ok(http.MethodPost, apiPrefix+"/bases/"+f.base.ID.String()+"/tables", map[string]any{"name": "Readings", "storage": map[string]any{
		"kind": "time_series", "timeFieldName": "At", "seriesFields": []map[string]any{{"name": "Sensor", "type": "text"}},
	}}, &created)
	readings := getTable(ada, created.ID)
	at, sensor, value := fieldNamed(ada, readings, "At"), fieldNamed(ada, readings, "Sensor"), fieldNamed(ada, readings, "Value")
	day := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	var inputs []api.RecordInput
	for d := 0; d < 3; d++ {
		for h := 0; h < 24; h++ {
			inputs = append(inputs, api.RecordInput{Values: map[string]any{
				at.ID.String(): day.AddDate(0, 0, d).Add(time.Duration(h) * time.Hour).Format(time.RFC3339), sensor.ID.String(): "S-1",
				value.ID.String(): 10*(d+1) + h%2,
			}})
		}
	}
	addRecordsWith(ada, readings.ID, inputs)
	var made api.TableSummary
	ada.ok(http.MethodPost, retentionURL(readings.ID, f.base.ID, "/summaries"), manage.SummaryInput{
		Name: "Readings by day", Bucket: "day", Series: []uuid.UUID{sensor.ID},
		Values: []manage.SummaryPick{{FieldID: value.ID, Aggregates: []string{"avg", "max"}}},
	}, &made)
	deadline := time.Now().Add(30 * time.Second)
	for {
		if err := f.s.app.Summaries.Refresh(t.Context(), made.ID); err != nil {
			t.Fatal(err)
		}
		var st manage.SummaryState
		ada.ok(http.MethodGet, retentionURL(made.ID, f.base.ID, "/summary"), nil, &st)
		if st.State == "current" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the summary is %s", st.State)
		}
		time.Sleep(100 * time.Millisecond)
	}

	if n := f.count(t, `SELECT "Time", "Sensor", "Value (avg)", "Value (max)" FROM "Readings by day" ORDER BY "Time"`); n != 3 {
		t.Fatalf("the summary reads %d rows through its view, want one per day", n)
	}
	if v := f.one(t, `SELECT max("Value (max)") FROM "Readings by day"`); fmt.Sprint(v) != "31" {
		t.Errorf("the highest maximum through the view: %v", v)
	}
	// The average of the day, as the records give it (10, 11, 10, 11 ... gives 10.5).
	if v := f.one(t, `SELECT round("Value (avg)", 1)::text FROM "Readings by day" ORDER BY "Time" LIMIT 1`); fmt.Sprint(v) != "10.5" {
		t.Errorf("the first daily average through the view: %v", v)
	}
	// The same through the source, so that the summary is a way to the same answer.
	if v := f.one(t, `SELECT round(avg("Value"), 1)::text FROM "Readings" WHERE "At" < '2026-02-02'`); fmt.Sprint(v) != "10.5" {
		t.Errorf("the average through the source view: %v", v)
	}
	part := sqlPart(t, f.agent, f.base.ID.String())
	count := 0
	for _, v := range part["views"].([]any) {
		if fmt.Sprint(v.(map[string]any)["view"]) == "Readings by day" {
			count++
		}
	}
	if count != 1 {
		t.Errorf("the summary is listed %d times, want once", count)
	}
	f.refused(t, `DELETE FROM "Readings by day"`)
	f.refused(t, `UPDATE "Readings by day" SET "Sensor" = 'x'`)
}
