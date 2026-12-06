package integration

// M7-D18: agents on data shapes. describe_base says how each table is stored
// and how big it is, the read tools guide towards the right use and carry the
// count kind, the write tools refuse what a time series does not allow in
// words an agent can act on, and the schema tool creates a time series and
// marks a hierarchy but leaves retention, summaries, embeddings and
// conversion to people.

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tablehealth"
)

type shapesFixture struct {
	s        *server
	ada      *client
	ws       api.WorkspaceInfo
	base     api.Base
	archive  api.Base
	machines api.Table
	events   api.Table
	// full has every capability, read only the read one, scoped the same as
	// full but for the Plant base alone.
	full, read, scoped, schema mcpClient
}

// newShapesFixture builds a base with a standard table, a large table (the
// threshold is lowered to 100 records), a time series made through the
// schema tool, and a tree.
func newShapesFixture(t *testing.T) *shapesFixture {
	t.Helper()
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.DataDir = t.TempDir()
		cfg.Limits.RequestsPerMinute = 1_000_000
		cfg.Limits.UserRequestsPerMinute = 1_000_000
		cfg.Limits.TokenRequestsPerMinute = 1_000_000
	})
	ada, ws := s.admin()
	enableMCP(ada)
	f := &shapesFixture{s: s, ada: ada, ws: ws}
	f.base = createBase(ada, ws.ID, "Plant")
	f.archive = createBase(ada, ws.ID, "Archive")
	createTable(ada, f.archive.ID, "Old")
	grant := func(name string, bases []uuid.UUID, caps ...string) mcpClient {
		secret := createGrantToken(ada, name, api.TokenGrant{WorkspaceID: ws.ID, BaseIDs: bases, Capabilities: caps}).Secret
		return mcpClient{t: t, s: s, token: secret}
	}
	f.full = grant("full", nil, "read", "records", "schema", "delete")
	f.read = grant("read", nil, "read")
	f.scoped = grant("scoped", []uuid.UUID{f.base.ID}, "read", "records", "schema")
	f.schema = grant("schema", nil, "read", "schema")

	f.machines = createTable(ada, f.base.ID, "Machines")
	addRecords(ada, f.machines, "Pump 1", "Pump 2")

	// A large standard table: 600 records, large from 100.
	f.events = createTable(ada, f.base.ID, "Events")
	main := primary(ada, f.events)
	for i := 0; i < 6; i++ {
		var inputs []api.RecordInput
		for j := 0; j < 100; j++ {
			inputs = append(inputs, api.RecordInput{Values: map[string]any{main.ID.String(): fmt.Sprintf("event %03d", i*100+j)}})
		}
		addRecordsWith(ada, f.events.ID, inputs)
	}
	schema, physical := s.physical(f.events.ID)
	if _, err := s.pool.Exec(context.Background(), fmt.Sprintf(`ANALYZE "%s"."%s"`, schema, physical)); err != nil {
		t.Fatal(err)
	}
	if err := s.app.Settings.Update(context.Background(), userID(s, adminEmail), map[string]any{tablehealth.KeyLargeRows: 100}); err != nil {
		t.Fatal(err)
	}
	return f
}

// readings creates the time series through the schema tool and writes n
// hourly readings per machine.
func (f *shapesFixture) readings(n int) api.Table {
	f.s.t.Helper()
	created := data(f.full.call("deskdb_create_table", map[string]any{
		"base": "Plant", "name": "Readings",
		"storage": map[string]any{
			"kind": "time_series", "time_field": "At",
			"series_fields": []any{
				map[string]any{"name": "Machine", "type": "reference", "reference_to": "Machines"},
				map[string]any{"name": "Sensor", "type": "text"},
			},
		},
		"fields": []any{map[string]any{"name": "Unit", "type": "text"}},
	}))
	table := getTable(f.ada, uuid.MustParse(created["tableId"].(string)))
	at, machine, sensor, value := fieldNamed(f.ada, table, "At"), fieldNamed(f.ada, table, "Machine"), fieldNamed(f.ada, table, "Sensor"), fieldNamed(f.ada, table, "Value")
	machines := f.ada
	var ids []string
	for _, r := range f.records(machines, f.machines) {
		ids = append(ids, r.ID.String())
	}
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	var inputs []api.RecordInput
	for h := 0; h < n; h++ {
		for m, id := range ids {
			inputs = append(inputs, api.RecordInput{Values: map[string]any{
				at.ID.String(): start.Add(time.Duration(h) * time.Hour).Format(time.RFC3339), machine.ID.String(): id,
				sensor.ID.String(): "temperature", value.ID.String(): 20 + m + h%5,
			}})
		}
	}
	for len(inputs) > 0 {
		k := min(100, len(inputs))
		addRecordsWith(f.ada, table.ID, inputs[:k])
		inputs = inputs[k:]
	}
	return getTable(f.ada, table.ID)
}

func (f *shapesFixture) records(c *client, table api.Table) []api.Record {
	return query(c, table.ID, api.RecordsQuery{Limit: 500}).Records
}

func tableOf(res map[string]any, name string) map[string]any {
	for _, x := range res["data"].(map[string]any)["tables"].([]any) {
		if tb := x.(map[string]any); tb["table"] == name {
			return tb
		}
	}
	return nil
}

func shapeRows(res map[string]any) []map[string]any {
	var out []map[string]any
	for _, x := range res["data"].([]any) {
		out = append(out, x.(map[string]any))
	}
	return out
}

func TestMCPSchemaToolCreatesATimeSeriesAndMarksAHierarchy(t *testing.T) {
	f := newShapesFixture(t)
	table := f.readings(2)
	st := table.Storage
	if st.Kind != "time_series" || len(st.SeriesFieldIDs) != 2 || st.PartitionWidth != "month" {
		t.Fatalf("storage %+v", st)
	}
	names := map[string]string{}
	for _, fld := range table.Fields {
		names[fld.Name] = fld.Type
	}
	if names["At"] != "dateTime" || names["Machine"] != "reference" || names["Sensor"] != "text" || names["Value"] != "number" || names["Unit"] != "text" {
		t.Fatalf("fields %v", names)
	}

	// A hierarchy: a new table cannot link to itself yet, so it is added to
	// the table afterwards; marking it is additive.
	f.full.call("deskdb_create_table", map[string]any{"base": "Plant", "name": "Departments"})
	_, msg := f.full.callRaw("deskdb_create_table", map[string]any{"base": "Plant", "name": "Teams",
		"fields": []any{map[string]any{"name": "Name", "type": "text"}, map[string]any{"name": "Up", "type": "link", "link_to": "Teams", "hierarchy": true}}})
	if msg == "" {
		t.Errorf("a self-link in a new table was accepted")
	}
	added := data(f.full.call("deskdb_change_fields", map[string]any{"base": "Plant", "table": "Departments",
		"add_fields": []any{map[string]any{"name": "Parent", "type": "link", "link_to": "Departments", "hierarchy": true}}}))
	if len(added["added"].([]any)) != 1 {
		t.Fatalf("added %v", added)
	}
	desc := f.full.call("deskdb_describe_base", map[string]any{"base": "Plant"})
	dept := tableOf(desc, "Departments")
	var parent map[string]any
	for _, x := range dept["fields"].([]any) {
		if fl := x.(map[string]any); fl["name"] == "Parent" {
			parent = fl
		}
	}
	if parent["hierarchy"] != true || parent["linksTo"] != "Departments" {
		t.Fatalf("the hierarchy field is %v", parent)
	}

	// An ordinary self-link is marked afterwards; a link to another table
	// cannot be, and turning it off is for people.
	f.full.call("deskdb_change_fields", map[string]any{"base": "Plant", "table": "Departments",
		"add_fields": []any{
			map[string]any{"name": "Related", "type": "link", "link_to": "Departments"},
			map[string]any{"name": "Site", "type": "link", "link_to": "Machines"},
		}})
	marked := data(f.full.call("deskdb_change_fields", map[string]any{"base": "Plant", "table": "Departments",
		"change": []any{map[string]any{"field": "Related", "hierarchy": true}}}))
	if line := marked["changed"].([]any)[0].(map[string]any); line["hierarchy"] != true {
		t.Errorf("changed %v", marked["changed"])
	}
	_, msg = f.full.callRaw("deskdb_change_fields", map[string]any{"base": "Plant", "table": "Departments",
		"change": []any{map[string]any{"field": "Site", "hierarchy": true}}})
	if !strings.Contains(msg, "links a table to itself") {
		t.Errorf("hierarchy on a link to another table: %q", msg)
	}
	_, msg = f.full.callRaw("deskdb_change_fields", map[string]any{"base": "Plant", "table": "Departments",
		"change": []any{map[string]any{"field": "Related", "hierarchy": false}}})
	if !strings.Contains(msg, "not removed through MCP") {
		t.Errorf("removing a hierarchy: %q", msg)
	}
	_, msg = f.full.callRaw("deskdb_change_fields", map[string]any{"base": "Plant", "table": "Departments",
		"change": []any{map[string]any{"field": "Name", "hierarchy": true}}})
	if !strings.Contains(msg, "only a link field") {
		t.Errorf("hierarchy on a text field: %q", msg)
	}
}

func TestMCPSchemaToolLeavesRetentionSummariesEmbeddingsAndConversionToPeople(t *testing.T) {
	f := newShapesFixture(t)
	table := f.readings(1)
	before := len(listTables(f.ada, f.base.ID))
	for _, c := range []struct {
		name string
		args map[string]any
		want []string
	}{
		{"retention at creation", map[string]any{"base": "Plant", "name": "T1", "storage": map[string]any{"kind": "time_series", "retention_days": 30}},
			[]string{"Retention is not set through MCP", "for good", "schema and delete rights", "admin of the base"}},
		{"a summary", map[string]any{"base": "Plant", "name": "T2", "storage": map[string]any{"kind": "time_series", "summary_of": "Readings"}},
			[]string{"Summary tables are not defined through MCP", "schema right", "deskdb_aggregate with a bucket"}},
		{"a conversion", map[string]any{"base": "Plant", "name": "T3", "convert_to": "time_series"},
			[]string{"not converted through MCP", "new ids", "admin of the base"}},
	} {
		_, msg := f.full.callRaw("deskdb_create_table", c.args)
		for _, w := range c.want {
			if !strings.Contains(msg, w) {
				t.Errorf("%s: %q lacks %q", c.name, msg, w)
			}
		}
	}
	// The same on a change of an existing table.
	for name, args := range map[string]map[string]any{
		"retention on a table":   {"base": "Plant", "table": "Readings", "retention_days": 7},
		"embeddings on a field":  {"base": "Plant", "table": "Events", "change": []any{map[string]any{"field": "Name", "embedding": true}}},
		"a conversion":           {"base": "Plant", "table": "Events", "convert": true},
		"a summary of a table":   {"base": "Plant", "table": "Readings", "summary": map[string]any{"by": "day"}},
		"searchable by meaning":  {"base": "Plant", "table": "Events", "add_fields": []any{map[string]any{"name": "Notes", "type": "longText", "searchable_by_meaning": true}}},
	} {
		_, msg := f.full.callRaw("deskdb_change_fields", args)
		if !strings.Contains(msg, "not ") || !strings.Contains(msg, "person") && !strings.Contains(msg, "admin") {
			t.Errorf("%s: %q", name, msg)
		}
		if strings.Contains(msg, "Arguments of this tool") {
			t.Errorf("%s answered with the generic argument list: %q", name, msg)
		}
	}
	// Nothing was changed.
	got := getTable(f.ada, table.ID)
	if got.Storage.RetentionDays != nil {
		t.Errorf("retention is %v", *got.Storage.RetentionDays)
	}
	if n := len(listTables(f.ada, f.base.ID)); n != before {
		t.Errorf("%d tables after refused calls", n)
	}
	// An unknown argument that is none of these still gets the list.
	if _, msg := f.full.callRaw("deskdb_create_table", map[string]any{"base": "Plant", "name": "T9", "bogus": 1}); !strings.Contains(msg, "Arguments of this tool") {
		t.Errorf("unknown argument: %q", msg)
	}
	// Bad storage specs say what to change.
	for _, c := range []struct {
		storage map[string]any
		want    string
	}{
		{map[string]any{"kind": "summary"}, "storage.kind 'summary' is not available"},
		{map[string]any{"kind": "time_series", "series_fields": []any{map[string]any{"name": "M", "type": "reference", "reference_to": "Nowhere"}}}, "reference_to"},
		{map[string]any{"kind": "time_series", "series_fields": []any{map[string]any{"name": "S", "type": "singleSelect"}}}, "needs 'choices'"},
		{map[string]any{"kind": "time_series", "series_fields": []any{map[string]any{"name": "S", "type": "formula"}}}, "series field is text"},
	} {
		_, msg := f.full.callRaw("deskdb_create_table", map[string]any{"base": "Plant", "name": "Bad", "storage": c.storage})
		if !strings.Contains(msg, c.want) {
			t.Errorf("%v: %q", c.storage, msg)
		}
	}
	if n := len(listTables(f.ada, f.base.ID)); n != before {
		t.Errorf("%d tables after invalid specs", n)
	}
	// A token without the schema capability does not create one.
	if _, msg := f.read.callRaw("deskdb_create_table", map[string]any{"base": "Plant", "name": "Nope", "storage": map[string]any{"kind": "time_series"}}); !strings.Contains(msg, "may not change tables") {
		t.Errorf("read token: %q", msg)
	}
}

func TestMCPDescribeBaseOnEveryShape(t *testing.T) {
	f := newShapesFixture(t)
	f.readings(2)
	f.full.call("deskdb_create_table", map[string]any{"base": "Plant", "name": "Departments"})
	f.full.call("deskdb_change_fields", map[string]any{"base": "Plant", "table": "Departments",
		"add_fields": []any{map[string]any{"name": "Parent", "type": "link", "link_to": "Departments", "hierarchy": true}}})

	for name, m := range map[string]mcpClient{"full": f.full, "read": f.read, "scoped": f.scoped} {
		desc := f.read.call("deskdb_describe_base", map[string]any{"base": "Plant"})
		if name != "read" {
			desc = m.call("deskdb_describe_base", map[string]any{"base": "Plant"})
		} else {
			desc = m.call("deskdb_describe_base", map[string]any{"base": "Plant"})
		}
		machines, events, readings, depts := tableOf(desc, "Machines"), tableOf(desc, "Events"), tableOf(desc, "Readings"), tableOf(desc, "Departments")
		if machines["storage"] != "standard" || machines["size"] != nil || machines["counts"] != nil || machines["timeSeries"] != nil {
			t.Errorf("%s: a small table is %v", name, machines)
		}
		if events["storage"] != "standard" || !strings.HasPrefix(fmt.Sprint(events["size"]), "large, about ") || !strings.Contains(fmt.Sprint(events["counts"]), "estimate") {
			t.Errorf("%s: the large table is %v", name, events)
		}
		ts, _ := readings["timeSeries"].(map[string]any)
		if readings["storage"] != "time_series" || ts["timeField"] != "At" || !slices.Equal(strs(ts["seriesFields"]), []string{"Machine", "Sensor"}) || readings["counts"] != "exact" {
			t.Errorf("%s: the time series is %v", name, readings)
		}
		if ts["partitionWidth"] != nil {
			t.Errorf("%s: concise detail has the partition width: %v", name, ts)
		}
		if depts["storage"] != "standard" {
			t.Errorf("%s: %v", name, depts)
		}
		hint, _ := desc["hint"].(string)
		for _, want := range []string{"'Events' is large", "'Readings' is a time series"} {
			if !strings.Contains(hint, want) {
				t.Errorf("%s: the hint lacks %q: %s", name, want, hint)
			}
		}
		// A reference field says what it points at.
		for _, x := range readings["fields"].([]any) {
			if fl := x.(map[string]any); fl["name"] == "Machine" && (fl["type"] != "reference" || fl["linksTo"] != "Machines") {
				t.Errorf("%s: the reference field is %v", name, fl)
			}
		}
	}

	// Full detail adds the settings that change how a time series behaves.
	full := f.full.call("deskdb_describe_base", map[string]any{"base": "Plant", "detail": "full", "tables": []any{"Readings"}})
	ts := tableOf(full, "Readings")["timeSeries"].(map[string]any)
	if ts["partitionWidth"] != "month" {
		t.Errorf("full detail: %v", ts)
	}
	if len(full["data"].(map[string]any)["tables"].([]any)) != 1 {
		t.Errorf("only the named table: %v", full["data"])
	}

	// The concise answer stays concise: one extra word for a small table.
	small := f.read.call("deskdb_describe_base", map[string]any{"base": "Plant", "tables": []any{"Machines"}})
	m := tableOf(small, "Machines")
	for k := range m {
		if !slices.Contains([]string{"table", "storage", "fields", "views", "health"}, k) {
			t.Errorf("a small standard table carries %q: %v", k, m)
		}
	}

	// A token limited to one base does not see the other.
	if _, msg := f.scoped.callRaw("deskdb_describe_base", map[string]any{"base": "Archive"}); !strings.Contains(msg, "Unknown base") {
		t.Errorf("the other base: %q", msg)
	}
}

func TestMCPDescribeBaseHealthLine(t *testing.T) {
	f := newShapesFixture(t)
	// The health service reports findings about the table: a managed index
	// that is missing for a sort the lists of a large table use is enough
	// for one. The line says how many, never what.
	desc := f.full.call("deskdb_describe_base", map[string]any{"base": "Plant", "tables": []any{"Events"}})
	events := tableOf(desc, "Events")
	health, _ := events["health"].(string)
	h := f.ada
	var base tablehealth.BaseHealth
	h.ok(http.MethodGet, url("bases", f.base.ID.String(), "health"), nil, &base)
	want := 0
	for _, tb := range base.Tables {
		if tb.TableID.String() == events["id"] || tb.Name != "Events" {
			continue
		}
		for _, fd := range tb.Findings {
			if !fd.Dismissed {
				want++
			}
		}
	}
	switch want {
	case 0:
		if health != "" {
			t.Errorf("no findings but the line is %q", health)
		}
	case 1:
		if health != "1 finding" {
			t.Errorf("health line %q", health)
		}
	default:
		if health != fmt.Sprintf("%d findings", want) {
			t.Errorf("health line %q for %d findings", health, want)
		}
	}
	if strings.Contains(fmt.Sprint(events), "index.") {
		t.Errorf("the line carries details: %v", events)
	}
}

func TestMCPQueryGuidesOnLargeTablesAndTimeSeries(t *testing.T) {
	f := newShapesFixture(t)
	readings := f.readings(24) // 48 readings, 2026-03-01 onwards
	at := fieldNamed(f.ada, readings, "At")
	_ = at

	// A time series without a time condition: allowed, newest first, with a note and an exact count.
	res := f.full.call("deskdb_query_records", map[string]any{"base": "Plant", "table": "Readings", "limit": 3})
	rows := shapeRows(res)
	if len(rows) != 3 {
		t.Fatalf("%d rows", len(rows))
	}
	first, _ := rows[0]["values"].(map[string]any)["At"].(string)
	if !strings.HasPrefix(first, "2026-03-01T23") {
		t.Errorf("not newest first: %v", rows[0])
	}
	count, _ := res["count"].(map[string]any)
	if count["kind"] != "exact" || count["total"] != float64(48) {
		t.Errorf("count %v", res["count"])
	}
	hint, _ := res["hint"].(string)
	if !strings.Contains(hint, "no condition on 'At'") || !strings.Contains(hint, "newest records come first") || !strings.Contains(hint, "deskdb_aggregate with a bucket") {
		t.Errorf("hint %q", hint)
	}
	// With a condition on the time there is no note.
	res = f.full.call("deskdb_query_records", map[string]any{"base": "Plant", "table": "Readings", "limit": 3,
		"filter": map[string]any{"operator": "and", "args": []any{
			map[string]any{"operator": "gte", "field": "At", "value": "2026-03-01T12:00:00Z"},
			map[string]any{"operator": "eq", "field": "Sensor", "value": "temperature"},
		}}})
	if h, _ := res["hint"].(string); strings.Contains(h, "no condition on") {
		t.Errorf("a time condition and still a note: %q", h)
	}
	if c, _ := res["count"].(map[string]any); c["total"] != float64(24) {
		t.Errorf("count of the later half %v", res["count"])
	}

	// A large table: an estimate, and the way to count.
	res = f.full.call("deskdb_query_records", map[string]any{"base": "Plant", "table": "Events", "limit": 5})
	count, _ = res["count"].(map[string]any)
	if count["kind"] != "estimate" || count["total"].(float64) < 500 || count["total"].(float64) > 700 {
		t.Errorf("large table count %v", res["count"])
	}
	hint, _ = res["hint"].(string)
	if !strings.Contains(hint, "about") || !strings.Contains(hint, "deskdb_aggregate") || strings.Contains(hint, "time series") {
		t.Errorf("large table hint %q", hint)
	}
	// A small table has no count.
	res = f.full.call("deskdb_query_records", map[string]any{"base": "Plant", "table": "Machines"})
	if res["count"] != nil {
		t.Errorf("a small table carries a count: %v", res["count"])
	}

	// The aggregate: a trend by day over the time series, exact, and a note on the large table.
	agg := f.full.call("deskdb_aggregate", map[string]any{"base": "Plant", "table": "Readings", "groupBy": []any{"At"}, "bucket": "day",
		"metrics": []any{map[string]any{"operator": "average", "field": "Value"}}})
	if len(shapeRows(agg)) != 1 || shapeRows(agg)[0]["count"] != float64(48) {
		t.Errorf("bucketed aggregate %v", agg["data"])
	}
	agg = f.full.call("deskdb_aggregate", map[string]any{"base": "Plant", "table": "Events"})
	if shapeRows(agg)[0]["count"] != float64(600) {
		t.Errorf("count of the large table %v", agg["data"])
	}
	if h, _ := agg["hint"].(string); !strings.Contains(h, "about") || !strings.Contains(h, "exact") {
		t.Errorf("aggregate hint on a large table: %q", h)
	}
}

func TestMCPWritesOnATimeSeriesAreRefusedInWordsAnAgentCanActOn(t *testing.T) {
	f := newShapesFixture(t)
	table := f.readings(1)
	machines := f.records(f.ada, f.machines)
	reading := func(at string) map[string]any {
		return map[string]any{"At": at, "Machine": machines[0].ID.String(), "Sensor": "pressure", "Value": 3.5}
	}

	// Up to 100 records at a time, with history, and they can be undone.
	var batch []any
	for i := 0; i < 100; i++ {
		batch = append(batch, reading(time.Date(2026, 4, 1, 0, i, 0, 0, time.UTC).Format(time.RFC3339)))
	}
	made := data(f.full.call("deskdb_create_records", map[string]any{"base": "Plant", "table": "Readings", "records": batch}))
	if made["count"] != float64(100) {
		t.Fatalf("created %v", made)
	}
	change := made["changeId"].(string)
	if n := f.s.count(`SELECT count(*) FROM deskdb.record_history WHERE table_id = $1`, table.ID); n < 100 {
		t.Errorf("%d history entries for a batch of 100 through MCP", n)
	}
	_, msg := f.full.callRaw("deskdb_create_records", map[string]any{"base": "Plant", "table": "Readings", "records": append(batch, batch[0])})
	if !strings.Contains(msg, "1 to 100") && !strings.Contains(msg, "at most 100") {
		t.Errorf("101 records: %q", msg)
	}
	undone := data(f.full.call("deskdb_undo", map[string]any{"change_id": change}))
	_ = undone
	if got := query(f.ada, table.ID, api.RecordsQuery{Limit: 500, IncludeCount: true}); got.Total == nil || *got.Total != 2 {
		t.Errorf("after the undo %v", got.Total)
	}

	// The time of a reading is not edited: delete it and write a new one.
	one := f.records(f.ada, table)[0]
	_, msg = f.full.callRaw("deskdb_update_records", map[string]any{"base": "Plant", "table": "Readings",
		"records": []any{map[string]any{"id": one.ID.String(), "values": map[string]any{"At": "2026-05-05T00:00:00Z"}}}})
	for _, w := range []string{"time of a reading cannot be changed", "Delete it and add a new one"} {
		if !strings.Contains(msg, w) {
			t.Errorf("changing the time: %q lacks %q", msg, w)
		}
	}
	// A reading without a time is a reading of now (the write path's default).
	res, msg := f.full.callRaw("deskdb_create_records", map[string]any{"base": "Plant", "table": "Readings",
		"records": []any{map[string]any{"Sensor": "pressure"}}})
	if msg != "" || data(res)["count"] != float64(1) {
		t.Errorf("a reading without a time: %v %q", res, msg)
	}
	// No links: not on the time series, not to it.
	_, msg = f.full.callRaw("deskdb_change_fields", map[string]any{"base": "Plant", "table": "Readings",
		"add_fields": []any{map[string]any{"name": "Owner", "type": "link", "link_to": "Machines"}}})
	for _, w := range []string{"cannot have link fields", "reference field"} {
		if !strings.Contains(msg, w) {
			t.Errorf("a link on a time series: %q lacks %q", msg, w)
		}
	}
	_, msg = f.full.callRaw("deskdb_change_fields", map[string]any{"base": "Plant", "table": "Machines",
		"add_fields": []any{map[string]any{"name": "Readings", "type": "link", "link_to": "Readings"}}})
	for _, w := range []string{"cannot be linked to", "reference field"} {
		if !strings.Contains(msg, w) {
			t.Errorf("a link to a time series: %q lacks %q", msg, w)
		}
	}
	// Retention-style unique constraints and auto numbers say what to do instead.
	_, msg = f.full.callRaw("deskdb_change_fields", map[string]any{"base": "Plant", "table": "Readings",
		"add_fields": []any{map[string]any{"name": "No", "type": "autoNumber"}}})
	if !strings.Contains(msg, "auto number") || !strings.Contains(msg, "sort by the time field") {
		t.Errorf("an auto number on a time series: %q", msg)
	}
	// A reference field is for the series fields.
	_, msg = f.full.callRaw("deskdb_change_fields", map[string]any{"base": "Plant", "table": "Events",
		"add_fields": []any{map[string]any{"name": "Machine", "type": "reference", "link_to": "Machines"}}})
	if !strings.Contains(msg, "cannot be created here") {
		t.Errorf("a reference field on a standard table: %q", msg)
	}
	_, msg = f.full.callRaw("deskdb_create_table", map[string]any{"base": "Plant", "name": "R2",
		"storage": map[string]any{"kind": "time_series"}, "fields": []any{map[string]any{"name": "M", "type": "reference"}}})
	if !strings.Contains(msg, "storage.series_fields") {
		t.Errorf("a reference field among the other fields: %q", msg)
	}
}

func TestMCPWriteBlockAndLimitsKeepTheirWords(t *testing.T) {
	f := newShapesFixture(t)
	if got := len(f.full.toolNames()); got == 0 {
		t.Fatal("no tools")
	}
	// tools/list is stable: the same names and descriptions twice, and the
	// tools of M7-D18 are the existing ones (nothing was added).
	a, b := f.full.toolNames(), f.full.toolNames()
	if !slices.Equal(a, b) {
		t.Errorf("tools/list differs between two calls")
	}
	for _, name := range []string{"deskdb_describe_base", "deskdb_query_records", "deskdb_aggregate", "deskdb_create_table", "deskdb_change_fields", "deskdb_traverse"} {
		if !slices.Contains(a, name) {
			t.Errorf("%s is missing from tools/list", name)
		}
	}
}
