package integration

// M7-D18: read-only SQL on the data shapes (contracts section 15). A
// time-series table is one view, its partitions do not appear, and a
// reference field reads as the id of the record it points at. (A summary
// table is a view like any table; its case waits for M7-D14.)

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/api"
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
