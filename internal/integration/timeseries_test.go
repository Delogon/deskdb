package integration

// M7-D07: time series tables. Creation, ids, the write and read paths, the
// limits, the reference field, and what every existing feature does on such a
// table (the lead's design note, section 6).

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/partition"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/timeseries"
)

// series is a time series table as a test uses it.
type series struct {
	table               api.Table
	time, device, value api.Field
	schema, physical    string
}

// createSeries makes a time series with a text series field "Device" and
// returns it with its fields. storage may set more of the storage object.
func createSeries(c *client, s *server, baseID uuid.UUID, name string, storage map[string]any) series {
	c.t.Helper()
	st := map[string]any{
		"kind": "time_series", "timeFieldName": "At",
		"seriesFields": []map[string]any{{"name": "Device", "type": "text"}},
	}
	for k, v := range storage {
		st[k] = v
	}
	var created api.Table
	c.ok(http.MethodPost, apiPrefix+"/bases/"+baseID.String()+"/tables", map[string]any{"name": name, "storage": st}, &created)
	table := getTable(c, created.ID)
	out := series{table: table, time: fieldNamed(c, table, "At"), device: fieldNamed(c, table, "Device"), value: fieldNamed(c, table, "Value")}
	out.schema, out.physical = s.physical(table.ID)
	return out
}

// reading is the input of one reading.
func (ts series) reading(at time.Time, device string, value float64) api.RecordInput {
	return api.RecordInput{Values: map[string]any{
		ts.time.ID.String(): at.UTC().Format(time.RFC3339Nano), ts.device.ID.String(): device, ts.value.ID.String(): value,
	}}
}

func timeSeriesStart(t *testing.T) (*server, *client, api.WorkspaceInfo, api.Base) {
	t.Helper()
	s := start(t)
	c, ws := s.admin()
	base := createBase(c, ws.ID, "Sensors")
	return s, c, ws, base
}

func init() {
	auditedElsewhere[audit.TableStorageCreated] = "TestTimeSeriesCreateWriteRead"
}

func TestTimeSeriesCreateWriteRead(t *testing.T) {
	s, c, _, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", nil)

	// The storage object, the time field and the parent.
	st := ts.table.Storage
	if st.Kind != "time_series" || st.TimeFieldID == nil || *st.TimeFieldID != ts.time.ID ||
		!slices.Equal(st.SeriesFieldIDs, []uuid.UUID{ts.device.ID}) || st.PartitionWidth != "month" || st.HistoryPerRecord || st.Dedupe {
		t.Fatalf("storage %+v", st)
	}
	if !ts.time.Required || !ts.time.IsPrimary || ts.time.Type != "dateTime" {
		t.Fatalf("time field %+v", ts.time)
	}
	if n := s.count(`SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind = 'p'`, ts.schema, ts.physical); n != 1 {
		t.Fatalf("the table is not a partitioned parent")
	}
	// Partitions around now, made after the commit.
	parts, err := partition.New(s.pool, nil).List(context.Background(), partition.Spec{
		Schema: ts.schema, Table: ts.physical, Key: "id", Kind: partition.KeyUUIDv7, Width: "month"})
	if err != nil || len(parts) < 4 {
		t.Fatalf("partitions %v %v", parts, err)
	}
	// The series index is a ready managed index.
	if n := s.count(`SELECT count(*) FROM deskdb.managed_indexes WHERE table_id = $1 AND state = 'ready' AND field_ids = $2::uuid[]`,
		ts.table.ID, []uuid.UUID{ts.device.ID}); n != 1 {
		t.Fatal("no managed index on the series field")
	}
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = $1 AND object_id = $2`, string(audit.TableStorageCreated), ts.table.ID.String()); n != 1 {
		t.Fatalf("%d table.storage.created events", n)
	}
	var summaries []api.TableSummary
	c.ok(http.MethodGet, apiPrefix+"/bases/"+base.ID.String()+"/tables", nil, &summaries)
	if summaries[len(summaries)-1].StorageKind != "time_series" {
		t.Fatalf("summaries %+v", summaries)
	}

	// Late, out of order, and future readings, each in its own partition:
	// two years back is outside the premade range, so the write makes it.
	now := time.Now().UTC().Truncate(time.Microsecond)
	at := []time.Time{now.AddDate(-2, 0, 0), now.Add(-time.Hour), now.AddDate(0, 0, 400), now.Add(-90 * time.Minute)}
	client := uuid.New()
	inputs := []api.RecordInput{ts.reading(at[0], "a", 1), ts.reading(at[1], "a", 2), ts.reading(at[2], "b", 3), ts.reading(at[3], "b", 4)}
	inputs[0].ID = &client // a client's id is not used
	stored := addRecordsWith(c, ts.table.ID, inputs)
	for i, r := range stored {
		if r.ID == client {
			t.Fatal("the client's id was used")
		}
		if got := timeseries.TimeOf(r.ID); !got.Equal(at[i].Truncate(time.Millisecond)) {
			t.Fatalf("record %d: id time %s, want %s", i, got, at[i])
		}
		v, _ := r.Values[ts.time.ID.String()].(string)
		if parsed, _ := time.Parse(time.RFC3339Nano, v); !parsed.Equal(at[i]) {
			t.Fatalf("record %d: time %s, want %s (full precision)", i, v, at[i])
		}
		// The row lies in the partition of its time.
		var part string
		if err := s.pool.QueryRow(context.Background(), `SELECT tableoid::regclass::text FROM `+quoteIdent(ts.schema)+`.`+quoteIdent(ts.physical)+` WHERE id = $1`, r.ID).Scan(&part); err != nil {
			t.Fatal(err)
		}
		if want := ts.physical + "_p" + at[i].Format("200601") + "01"; !strings.HasSuffix(part, want) {
			t.Fatalf("record %d is in %s, want %s", i, part, want)
		}
	}

	// A reading without a time is one of now; one outside the range is refused.
	single := addRecordsWith(c, ts.table.ID, []api.RecordInput{{Values: map[string]any{ts.device.ID.String(): "c"}}})
	if d := time.Since(timeseries.TimeOf(single[0].ID)); d < 0 || d > time.Minute {
		t.Fatalf("a reading without a time got the id of %s", timeseries.TimeOf(single[0].ID))
	}
	c.send(http.MethodPost, apiPrefix+"/tables/"+ts.table.ID.String()+"/records",
		api.RecordsCreate{Records: []api.RecordInput{ts.reading(time.Date(1969, 12, 31, 0, 0, 0, 0, time.UTC), "a", 1)}}).
		refused(http.StatusUnprocessableEntity, "between 1970 and")
	c.send(http.MethodPost, apiPrefix+"/tables/"+ts.table.ID.String()+"/records",
		api.RecordsCreate{Records: []api.RecordInput{ts.reading(now.AddDate(3, 0, 0), "a", 1)}}).
		refused(http.StatusUnprocessableEntity, "between 1970 and")

	// Newest first by default.
	page := query(c, ts.table.ID, api.RecordsQuery{})
	var got []uuid.UUID
	for _, r := range page.Records {
		got = append(got, r.ID)
	}
	want := []uuid.UUID{stored[2].ID, single[0].ID, stored[1].ID, stored[3].ID, stored[0].ID}
	if !slices.Equal(got, want) {
		t.Fatalf("default order %v, want %v", got, want)
	}
	// Pages continue newest first.
	first := query(c, ts.table.ID, api.RecordsQuery{Limit: 2})
	second := query(c, ts.table.ID, api.RecordsQuery{Limit: 2, Cursor: first.NextCursor})
	third := query(c, ts.table.ID, api.RecordsQuery{Limit: 2, Cursor: second.NextCursor})
	var paged []uuid.UUID
	for _, p := range []api.RecordsPage{first, second, third} {
		for _, r := range p.Records {
			paged = append(paged, r.ID)
		}
	}
	if !slices.Equal(paged, want) {
		t.Fatalf("paged %v, want %v", paged, want)
	}
	// A sort on the time, ascending, with pages.
	asc := query(c, ts.table.ID, api.RecordsQuery{Limit: 3, Sorts: []api.Sort{{FieldID: ts.time.ID, Direction: api.Ascending}}})
	asc2 := query(c, ts.table.ID, api.RecordsQuery{Limit: 3, Sorts: []api.Sort{{FieldID: ts.time.ID, Direction: api.Ascending}}, Cursor: asc.NextCursor})
	var ascIDs []uuid.UUID
	for _, r := range append(asc.Records, asc2.Records...) {
		ascIDs = append(ascIDs, r.ID)
	}
	slices.Reverse(want)
	if !slices.Equal(ascIDs, want) {
		t.Fatalf("ascending %v, want %v", ascIDs, want)
	}

	// A time filter.
	tf := ts.time.ID
	recent := query(c, ts.table.ID, api.RecordsQuery{Filter: &api.Filter{Operator: "and", Args: []api.Filter{
		{FieldID: &tf, Operator: "gte", Value: now.Add(-100 * time.Minute).Format(time.RFC3339Nano)},
		{FieldID: &tf, Operator: "lt", Value: now.Add(-time.Hour).Add(time.Microsecond).Format(time.RFC3339Nano)},
	}}})
	if len(recent.Records) != 2 || recent.Records[0].ID != stored[1].ID || recent.Records[1].ID != stored[3].ID {
		t.Fatalf("time filter %+v", recent.Records)
	}
	exact := query(c, ts.table.ID, api.RecordsQuery{Filter: &api.Filter{FieldID: &tf, Operator: "eq", Value: at[1].Format(time.RFC3339Nano)}})
	if len(exact.Records) != 1 || exact.Records[0].ID != stored[1].ID {
		t.Fatalf("exact time %+v", exact.Records)
	}

	// The time cannot be changed; other values can.
	c.send(http.MethodPatch, apiPrefix+"/tables/"+ts.table.ID.String()+"/records",
		api.RecordsUpdate{Records: []api.RecordPatch{{ID: stored[1].ID, Values: map[string]any{tf.String(): now.Format(time.RFC3339)}}}}).
		refused(http.StatusUnprocessableEntity, "The time of a reading cannot be changed")
	var updated []api.Record
	c.ok(http.MethodPatch, apiPrefix+"/tables/"+ts.table.ID.String()+"/records",
		api.RecordsUpdate{Records: []api.RecordPatch{{ID: stored[1].ID, Values: map[string]any{ts.value.ID.String(): 9}}}}, &updated)
	if len(updated) != 1 || updated[0].Values[ts.value.ID.String()] != float64(9) {
		t.Fatalf("update %+v", updated)
	}

	// History is off: no entries for any of it.
	if n := s.count(`SELECT count(*) FROM deskdb.record_history WHERE table_id = $1`, ts.table.ID); n != 0 {
		t.Fatalf("%d history entries with history off", n)
	}
	// Fetch by id, delete into the trash, restore with the same id.
	getRecord(c, ts.table.ID, stored[0].ID).wantStatus(http.StatusOK)
	if deleteRecords(c, ts.table.ID, stored[0].ID) != 1 {
		t.Fatal("delete")
	}
	getRecord(c, ts.table.ID, stored[0].ID).wantStatus(http.StatusNotFound)
	// The partition of a restored reading is made again if it went away.
	if _, err := s.owner().Exec(context.Background(), `DROP TABLE `+quoteIdent(ts.schema)+`.`+quoteIdent(ts.physical+"_p"+at[0].Format("200601")+"01")); err != nil {
		t.Fatal(err)
	}
	restore(c, trashItem(c, base.WorkspaceID, "record", stored[0].ID)).wantStatus(http.StatusOK)
	var back api.Record
	getRecord(c, ts.table.ID, stored[0].ID).into(&back)
	if back.Values[ts.device.ID.String()] != "a" {
		t.Fatalf("restored %+v", back)
	}
}

func quoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func TestTimeSeriesLimits(t *testing.T) {
	s, c, _, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", nil)
	people := createTable(c, base.ID, "People")
	fields := apiPrefix + "/tables/" + ts.table.ID.String() + "/fields"

	c.send(http.MethodPost, fields, map[string]any{"name": "Owner", "type": "link", "options": linkBody(people.ID, "", "")}).
		refused(http.StatusUnprocessableEntity, "Use a reference field")
	c.send(http.MethodPost, fields, map[string]any{"name": "No", "type": "autoNumber"}).
		refused(http.StatusUnprocessableEntity, "auto number")
	c.send(http.MethodPost, fields, map[string]any{"name": "Serial", "type": "text", "unique": true}).
		refused(http.StatusUnprocessableEntity, "unique")
	updateField(c, ts.value.ID, map[string]any{"unique": true}).refused(http.StatusUnprocessableEntity, "unique")
	// The time field: no conversion, no delete, stays required.
	updateField(c, ts.time.ID, map[string]any{"type": "date"}).refused(http.StatusUnprocessableEntity, "time field")
	updateField(c, ts.time.ID, map[string]any{"required": false}).refused(http.StatusUnprocessableEntity, "required")
	c.send(http.MethodDelete, apiPrefix+"/fields/"+ts.time.ID.String(), nil).refused(http.StatusUnprocessableEntity, "time field")
	c.send(http.MethodDelete, apiPrefix+"/fields/"+ts.device.ID.String(), nil).refused(http.StatusUnprocessableEntity, "series field")
	// Other fields convert and go as usual.
	note := addField(c, ts.table.ID, "Note", "text", nil)
	updateField(c, note.ID, map[string]any{"type": "longText"}).wantStatus(http.StatusOK)
	c.send(http.MethodDelete, apiPrefix+"/fields/"+note.ID.String(), nil).wantStatus(http.StatusNoContent)
	// A time series is not a link target; a reference lives only in a time series.
	c.send(http.MethodPost, apiPrefix+"/tables/"+people.ID.String()+"/fields",
		map[string]any{"name": "Readings", "type": "link", "options": linkBody(ts.table.ID, "", "")}).
		refused(http.StatusUnprocessableEntity, "cannot be linked to")
	c.send(http.MethodPost, apiPrefix+"/tables/"+people.ID.String()+"/fields",
		map[string]any{"name": "Ref", "type": "reference", "options": map[string]any{"tableId": people.ID}}).
		refused(http.StatusUnprocessableEntity, "only available in time series tables")
	c.send(http.MethodPost, fields, map[string]any{"name": "Self", "type": "reference", "options": map[string]any{"tableId": ts.table.ID}}).
		refused(http.StatusUnprocessableEntity, "standard table")
	// A series field has a series type.
	c.send(http.MethodPost, apiPrefix+"/bases/"+base.ID.String()+"/tables", map[string]any{"name": "Bad", "storage": map[string]any{
		"kind": "time_series", "seriesFields": []map[string]any{{"name": "When", "type": "date"}}}}).wantStatus(http.StatusUnprocessableEntity)
}

func TestTimeSeriesReferenceField(t *testing.T) {
	s, c, _, base := timeSeriesStart(t)
	devices := createTable(c, base.ID, "Devices")
	recs := addRecords(c, devices, "Boiler", "Pump")
	var created api.Table
	c.ok(http.MethodPost, apiPrefix+"/bases/"+base.ID.String()+"/tables", map[string]any{"name": "Readings", "storage": map[string]any{
		"kind": "time_series", "dedupe": true,
		"seriesFields": []map[string]any{{"name": "Device", "type": "reference", "options": map[string]any{"tableId": devices.ID}}},
	}}, &created)
	table := getTable(c, created.ID)
	at, device, value := fieldNamed(c, table, "Time"), fieldNamed(c, table, "Device"), fieldNamed(c, table, "Value")
	if device.Type != "reference" {
		t.Fatalf("device %+v", device)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	in := func(when time.Time, dev uuid.UUID, v int) api.RecordInput {
		return api.RecordInput{Values: map[string]any{at.ID.String(): when.Format(time.RFC3339Nano), device.ID.String(): dev.String(), value.ID.String(): v}}
	}
	batch := []api.RecordInput{in(now.Add(-time.Minute), recs[0].ID, 1), in(now.Add(-time.Minute), recs[1].ID, 2), in(now, recs[0].ID, 3)}
	first := addRecordsWith(c, table.ID, batch)
	// Dedupe: the same batch again changes nothing but the values.
	batch[2].Values[value.ID.String()] = 30
	again := addRecordsWith(c, table.ID, batch)
	for i := range first {
		if first[i].ID != again[i].ID {
			t.Fatalf("dedupe: record %d got a new id", i)
		}
	}
	if n := s.count(`SELECT count(*) FROM ` + quoteIdent(s.schemaOf(base.ID)) + `.` + quoteIdent(physicalOf(s, table.ID))); n != 3 {
		t.Fatalf("%d rows after the second batch, want 3", n)
	}
	if again[2].Values[value.ID.String()] != float64(30) {
		t.Fatalf("the second write did not change the value: %+v", again[2].Values)
	}
	// One record per series and millisecond within a batch, too.
	var collapsed []api.Record
	c.ok(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/records", api.RecordsCreate{Records: []api.RecordInput{
		in(now.Add(time.Second), recs[1].ID, 1), in(now.Add(time.Second), recs[1].ID, 2)}}, &collapsed)
	if len(collapsed) != 1 || collapsed[0].Values[value.ID.String()] != float64(2) {
		t.Fatalf("two readings of one series and millisecond: %+v", collapsed)
	}
	if n := s.count(`SELECT count(*) FROM ` + quoteIdent(s.schemaOf(base.ID)) + `.` + quoteIdent(physicalOf(s, table.ID))); n != 4 {
		t.Fatalf("%d rows, want 4", n)
	}

	// Shown by the target's label.
	ref := again[0].References[device.ID.String()]
	if ref.State != "ok" || ref.Label != "Boiler" || ref.ID != recs[0].ID {
		t.Fatalf("reference %+v", again[0].References)
	}
	// Filter by target record, one or any of several.
	df := device.ID
	one := query(c, table.ID, api.RecordsQuery{Filter: &api.Filter{FieldID: &df, Operator: "eq", Value: recs[1].ID.String()}})
	if len(one.Records) != 2 {
		t.Fatalf("filter by one device: %d records", len(one.Records))
	}
	both := query(c, table.ID, api.RecordsQuery{Filter: &api.Filter{FieldID: &df, Operator: "eq", Value: []string{recs[0].ID.String(), recs[1].ID.String()}}})
	if len(both.Records) != 4 {
		t.Fatalf("filter by any of two devices: %d records", len(both.Records))
	}
	// A record that does not exist is refused.
	c.send(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/records",
		api.RecordsCreate{Records: []api.RecordInput{in(now, uuid.New(), 1)}}).refused(http.StatusUnprocessableEntity, "does not exist")
	// Deleting the target does not block; the reference reads as deleted.
	if deleteRecords(c, devices.ID, recs[0].ID) != 1 {
		t.Fatal("delete the device")
	}
	var after api.Record
	getRecord(c, table.ID, first[0].ID).into(&after)
	if r := after.References[device.ID.String()]; r.State != "deleted" || r.Label != "" {
		t.Fatalf("after delete %+v", r)
	}
	// Without read access to the target table the label is hidden.
	c.ok(http.MethodPut, url("tables", devices.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "hide", Commenter: "edit", Viewer: "edit"}, Fields: []api.FieldAccessRule{},
	}, nil)
	editor := s.member(base.WorkspaceID, "eve@example.org", "Eve", authz.RoleEditor)
	var seen api.Record
	getRecord(editor, table.ID, first[1].ID).into(&seen)
	if r := seen.References[device.ID.String()]; r.State != "hidden" || r.Label != "" {
		t.Fatalf("hidden target %+v", r)
	}
	editor.send(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/records",
		api.RecordsCreate{Records: []api.RecordInput{in(now.Add(time.Hour), recs[1].ID, 1)}}).refused(http.StatusUnprocessableEntity, "cannot read")
}

// physicalOf is the physical name of a table.
func physicalOf(s *server, tableID uuid.UUID) string {
	_, table := s.physical(tableID)
	return table
}

func TestTimeSeriesPlansPrune(t *testing.T) {
	s, c, _, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", nil)
	now := time.Now().UTC()
	months := []time.Time{now.AddDate(0, -2, 0), now.AddDate(0, -1, 0), now}
	var ids []uuid.UUID
	for _, m := range months {
		for _, r := range addRecordsWith(c, ts.table.ID, []api.RecordInput{ts.reading(m, "a", 1), ts.reading(m.Add(-time.Second), "b", 2)}) {
			ids = append(ids, r.ID)
		}
	}
	actor := auth.Actor{UserID: userID(s, adminEmail)}
	ctx := context.Background()
	scanned := func(plan string) int {
		n := 0
		for _, line := range strings.Split(plan, "\n") {
			if strings.Contains(line, ts.physical+"_p") && strings.Contains(line, "Scan") {
				n++
			}
		}
		return n
	}
	// older reports whether the plan reads a partition of the oldest month.
	older := func(plan string) bool {
		for _, m := range months[:1] {
			if strings.Contains(plan, ts.physical+"_p"+m.Format("200601")+"01") {
				return true
			}
		}
		return false
	}
	// Fetch by id: one partition.
	plan, err := s.app.Records.Explain(ctx, actor, ts.table.ID, records.Query{}, ids[:1])
	if err != nil {
		t.Fatal(err)
	}
	if n := scanned(plan); n != 1 {
		t.Fatalf("fetch by id scans %d partitions:\n%s", n, plan)
	}
	// A time filter: the partitions of its range. (The day before now can
	// lie in the month before; it never lies two months back.)
	tf := ts.time.ID
	plan, err = s.app.Records.Explain(ctx, actor, ts.table.ID, records.Query{Filter: &api.Filter{FieldID: &tf, Operator: "gte",
		Value: now.Add(-24 * time.Hour).Format(time.RFC3339Nano)}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if older(plan) || scanned(plan) == 0 {
		t.Fatalf("a filter on the last day reads older partitions:\n%s", plan)
	}
	// The default order reads the primary key backwards, without a sort.
	plan, err = s.app.Records.Explain(ctx, actor, ts.table.ID, records.Query{Limit: 10}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plan, "Sort Key") || !strings.Contains(plan, "Backward") {
		t.Fatalf("newest first is not an index read:\n%s", plan)
	}
	// One series in a time range: the series index.
	df := ts.device.ID
	plan, err = s.app.Records.Explain(ctx, actor, ts.table.ID, records.Query{Limit: 10, Filter: &api.Filter{Operator: "and", Args: []api.Filter{
		{FieldID: &df, Operator: "eq", Value: "a"},
		{FieldID: &tf, Operator: "gte", Value: now.AddDate(0, 0, -7).Format(time.RFC3339Nano)},
	}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plan, ts.physical+"_p"+months[0].Format("200601")+"01") || !strings.Contains(plan, "Index Scan Backward") || strings.Contains(plan, "Sort Key") {
		t.Fatalf("one series of the last week does not read the series index of the recent partitions:\n%s", plan)
	}
}

// threeMonths writes a reading in each of three months and returns them.
func (ts series) threeMonths(c *client) []api.Record {
	c.t.Helper()
	now := time.Now().UTC()
	return addRecordsWith(c, ts.table.ID, []api.RecordInput{
		ts.reading(now.AddDate(0, -2, 0), "a", 1), ts.reading(now.AddDate(0, -1, 0), "b", 2), ts.reading(now, "a", 3),
	})
}

func TestTimeSeriesDuplicateAndTemplates(t *testing.T) {
	s, c, ws, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", map[string]any{"historyPerRecord": true, "partitionWidth": "week"})
	stored := ts.threeMonths(c)

	// Duplicate table: the same storage on the copy's fields, the readings
	// with their ids, in partitions of their own.
	dup := duplicateTable(c, ts.table.ID, "Copy", true)
	st := dup.Storage
	dupTime := fieldNamed(c, dup, "At")
	if st.Kind != "time_series" || st.TimeFieldID == nil || *st.TimeFieldID != dupTime.ID || st.PartitionWidth != "week" ||
		!st.HistoryPerRecord || len(st.SeriesFieldIDs) != 1 || st.SeriesFieldIDs[0] != fieldNamed(c, dup, "Device").ID {
		t.Fatalf("copy storage %+v", st)
	}
	page := query(c, dup.ID, api.RecordsQuery{})
	if len(page.Records) != 3 || page.Records[0].ID != stored[2].ID || page.Records[2].ID != stored[0].ID {
		t.Fatalf("copied readings %+v", page.Records)
	}
	dupSchema, dupPhysical := s.physical(dup.ID)
	if n := s.count(`SELECT count(*) FROM pg_inherits WHERE inhparent = to_regclass($1)`, quoteIdent(dupSchema)+"."+quoteIdent(dupPhysical)); n < 3 {
		t.Fatalf("the copy has %d partitions", n)
	}
	addRecordsWith(c, dup.ID, []api.RecordInput{{Values: map[string]any{dupTime.ID.String(): time.Now().UTC().Format(time.RFC3339)}}})

	// A template from the base carries the storage; a base made from it
	// (with its records: a copy of the base) has a time series again.
	doc, _, _ := exportTemplate(c, base.ID, true)
	var tmpl *api.TemplateTable
	for i := range doc.Tables {
		if doc.Tables[i].Name == "Readings" {
			tmpl = &doc.Tables[i]
		}
	}
	if tmpl == nil || tmpl.Storage == nil || tmpl.Storage.Kind != "time_series" || len(tmpl.Records) != 3 {
		t.Fatalf("template table %+v", tmpl)
	}
	copied := importOK(c, ws.ID, api.ImportBaseRequest{Template: doc, Name: "Sensors copy", IncludeRecords: true})
	var readings api.Table
	for _, sum := range listTables(c, copied.ID) {
		if sum.Name == "Readings" {
			readings = getTable(c, sum.ID)
		}
	}
	if readings.Storage.Kind != "time_series" || *readings.Storage.TimeFieldID != fieldNamed(c, readings, "At").ID {
		t.Fatalf("imported storage %+v", readings.Storage)
	}
	imported := query(c, readings.ID, api.RecordsQuery{})
	if len(imported.Records) != 3 {
		t.Fatalf("%d imported readings", len(imported.Records))
	}
	for _, r := range imported.Records {
		v, _ := r.Values[fieldNamed(c, readings, "At").ID.String()].(string)
		at, _ := time.Parse(time.RFC3339Nano, v)
		if !timeseries.TimeOf(r.ID).Equal(at.Truncate(time.Millisecond)) {
			t.Fatalf("an imported reading's id %s does not follow its time %s", r.ID, v)
		}
	}
	// Without records, then a write.
	empty := importOK(c, ws.ID, api.ImportBaseRequest{Template: doc, Name: "Sensors empty"})
	for _, sum := range listTables(c, empty.ID) {
		if sum.StorageKind == "time_series" {
			table := getTable(c, sum.ID)
			addRecordsWith(c, table.ID, []api.RecordInput{{Values: map[string]any{fieldNamed(c, table, "Device").ID.String(): "x"}}})
		}
	}
}
