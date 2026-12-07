package integration

// M7-D14: retention of time-series tables and summary tables. Retention
// across partition boundaries, the confirmation and the role rules, the audit
// event before the drop, the skip while a table is converted; summaries
// against direct aggregation (late data, edits, deletes), their automatic use
// by the aggregate API, flags that follow the source, frozen ranges.

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/timeseries/manage"
)

func retentionURL(tableID, baseID uuid.UUID, tail string) string {
	return apiPrefix + "/bases/" + baseID.String() + "/tables/" + tableID.String() + tail
}

// monthStart is the first day, 00:00 UTC, of the month n months before now.
func monthStart(n int) time.Time {
	now := time.Now().UTC()
	return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -n, 0)
}

func TestRetentionDropsWholePartitions(t *testing.T) {
	s, c, ws, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", map[string]any{"partitionWidth": "month"})
	now := time.Now().UTC()
	old1, old2 := monthStart(4).Add(36*time.Hour), monthStart(3).Add(5*time.Hour)
	keepA, keepB := now.Add(-48*time.Hour), now.Add(-time.Hour)
	addRecordsWith(c, ts.table.ID, []api.RecordInput{
		ts.reading(old1, "a", 1), ts.reading(old2, "a", 2), ts.reading(keepA, "a", 3), ts.reading(keepB, "b", 4)})
	count := func() int {
		return s.count(`SELECT count(*) FROM ` + quoteIdent(ts.schema) + `.` + quoteIdent(ts.physical))
	}
	if count() != 4 {
		t.Fatalf("%d records", count())
	}

	// The confirmation is the table's name.
	path := retentionURL(ts.table.ID, base.ID, "/retention")
	c.send(http.MethodPut, path, map[string]any{"days": 30}).refused(http.StatusUnprocessableEntity, "Type the name")
	c.send(http.MethodPut, path, map[string]any{"days": 30, "confirm": "readings"}).refused(http.StatusUnprocessableEntity, "Type the name")
	var prev manage.Preview
	c.ok(http.MethodGet, path+"/preview?days=30", nil, &prev)
	if prev.Partitions < 2 || prev.PartitionWidth != "month" {
		t.Fatalf("preview %+v", prev)
	}
	var st manage.RetentionState
	c.ok(http.MethodPut, path, map[string]any{"days": 30, "confirm": "Readings"}, &st)
	if st.Days == nil || *st.Days != 30 || st.Next == nil || st.Next.Partitions < 2 {
		t.Fatalf("state %+v", st)
	}
	if got := getTable(c, ts.table.ID).Storage.RetentionDays; got == nil || *got != 30 {
		t.Fatalf("storage retention %v", got)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = $1 AND object_id = $2`, string(audit.TableRetentionSet), ts.table.ID.String()); n != 1 {
		t.Fatalf("%d table.retention.set events", n)
	}

	// A table that is being converted is skipped.
	if _, err := s.owner().Exec(context.Background(), `UPDATE deskdb.tables SET write_block = $2 WHERE id = $1`, ts.table.ID,
		`{"reason":"convert","jobId":"`+uuid.NewString()+`"}`); err != nil {
		t.Fatal(err)
	}
	skips, err := s.app.Retention.RunAll(context.Background())
	if err != nil || len(skips) != 1 || !strings.Contains(skips[0].Reason, "converted") || count() != 4 {
		t.Fatalf("skips %+v err %v records %d", skips, err, count())
	}
	if _, err := s.owner().Exec(context.Background(), `UPDATE deskdb.tables SET write_block = NULL WHERE id = $1`, ts.table.ID); err != nil {
		t.Fatal(err)
	}

	// The event is written before the drop: when it cannot be, nothing goes.
	fail, stop := failAudit(s)
	fail(audit.TableRetentionDropped)
	if _, err := s.app.Retention.RunAll(context.Background()); err == nil || count() != 4 {
		t.Fatalf("the drop went on without its event: %v, %d records", err, count())
	}
	fail("")
	stop()

	skips, err = s.app.Retention.RunAll(context.Background())
	if err != nil || len(skips) != 0 {
		t.Fatalf("run: %v %+v", err, skips)
	}
	if count() != 2 {
		t.Fatalf("%d records left, want the 2 younger than the cutoff", count())
	}
	var details []byte
	if err := s.pool.QueryRow(context.Background(), `SELECT details FROM deskdb.audit_events WHERE action = $1 AND object_id = $2 AND workspace_id = $3`,
		string(audit.TableRetentionDropped), ts.table.ID.String(), ws.ID).Scan(&details); err != nil {
		t.Fatal(err)
	}
	var d struct {
		Records    int64
		Days       int
		Partitions []string
	}
	_ = json.Unmarshal(details, &d)
	if d.Records != 2 || d.Days != 30 || len(d.Partitions) < 2 {
		t.Fatalf("dropped event %s", details)
	}
	// Nothing more to remove the next day.
	if _, err := s.app.Retention.RunAll(context.Background()); err != nil || count() != 2 {
		t.Fatalf("second run %v, %d", err, count())
	}
	// Raising the number brings nothing back; turning it off needs no name.
	c.ok(http.MethodPut, path, map[string]any{"days": nil}, &st)
	if st.Days != nil {
		t.Fatalf("%+v", st)
	}
	if count() != 2 {
		t.Fatal("records came back")
	}
	// Retention is for time series.
	std := createTable(c, base.ID, "Plain")
	c.send(http.MethodPut, retentionURL(std.ID, base.ID, "/retention"), map[string]any{"days": 5, "confirm": "Plain"}).refused(http.StatusUnprocessableEntity, "time-series")
}

// A summary table's rows, as the API shows them.
type summaryFixture struct {
	s       *server
	c       *client
	base    api.Base
	ts      series
	day0    time.Time
	records []api.Record
}

func (f *summaryFixture) aggregate(q records.AggregateQuery) records.AggregateAnswer {
	f.c.t.Helper()
	var a records.AggregateAnswer
	f.c.ok(http.MethodPost, url("tables", f.ts.table.ID.String(), "records", "aggregate"), q, &a)
	return a
}

func (f *summaryFixture) dayQuery() records.AggregateQuery {
	return records.AggregateQuery{
		GroupBy: []records.AggregateGroupBy{{FieldID: f.ts.time.ID, Bucket: "day"}, {FieldID: f.ts.device.ID}},
		Metrics: []records.AggregateMetricQuery{
			{Operator: "count"}, {Operator: "sum", FieldID: f.ts.value.ID}, {Operator: "average", FieldID: f.ts.value.ID},
			{Operator: "min", FieldID: f.ts.value.ID}, {Operator: "max", FieldID: f.ts.value.ID},
		},
	}
}

// settle runs the refresh until cond holds.
func (f *summaryFixture) settle(id uuid.UUID, what string, cond func() bool) {
	f.c.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if err := f.s.app.Summaries.Refresh(context.Background(), id); err != nil {
			f.c.t.Fatalf("refresh: %v", err)
		}
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			f.c.t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (f *summaryFixture) state(id uuid.UUID) manage.SummaryState {
	var st manage.SummaryState
	f.c.ok(http.MethodGet, retentionURL(id, f.base.ID, "/summary"), nil, &st)
	return st
}

func newSummaryFixture(t *testing.T) *summaryFixture {
	s, c, _, base := timeSeriesStart(t)
	f := &summaryFixture{s: s, c: c, base: base, day0: monthStart(3).Add(24 * time.Hour)}
	f.ts = createSeries(c, s, base.ID, "Readings", map[string]any{"partitionWidth": "month"})
	var in []api.RecordInput
	for day := range 2 {
		for h := range 24 {
			at := f.day0.Add(time.Duration(day*24+h) * time.Hour).Add(7 * time.Minute)
			in = append(in, f.ts.reading(at, "a", float64(day*24+h)*1.5), f.ts.reading(at.Add(time.Minute), "b", float64(h)*0.25))
		}
	}
	f.records = addRecordsWith(c, f.ts.table.ID, in)
	return f
}

func (f *summaryFixture) create(bucket string, aggs ...string) (api.TableSummary, manage.SummaryState) {
	var made api.TableSummary
	f.c.ok(http.MethodPost, retentionURL(f.ts.table.ID, f.base.ID, "/summaries"), manage.SummaryInput{
		Name: "Hourly", Bucket: bucket, Series: []uuid.UUID{f.ts.device.ID},
		Values: []manage.SummaryPick{{FieldID: f.ts.value.ID, Aggregates: aggs}},
	}, &made)
	f.settle(made.ID, "the first fill", func() bool { return f.state(made.ID).State == "current" })
	return made, f.state(made.ID)
}

func TestSummaryAnswersLikeTheRecords(t *testing.T) {
	f := newSummaryFixture(t)
	raw := f.aggregate(f.dayQuery())
	if raw.Source != "" || len(raw.Groups) != 4 {
		t.Fatalf("raw answer %+v", raw)
	}
	made, st := f.create("hour", "min", "max", "avg", "sum", "count", "first", "last")
	if st.CurrentUpTo == nil || st.Definition.Records == uuid.Nil {
		t.Fatalf("state %+v", st)
	}
	// The table is of kind summary, read-only for everyone.
	tbl := getTable(f.c, made.ID)
	if tbl.Storage.Kind != "summary" || tbl.Storage.SummaryOf == nil || *tbl.Storage.SummaryOf != f.ts.table.ID {
		t.Fatalf("storage %+v", tbl.Storage)
	}
	if n := f.s.count(`SELECT count(*) FROM ` + quoteIdent(tableSchema(f.s, made.ID)) + `.` + quoteIdent(tablePhysical(f.s, made.ID))); n != 96 {
		t.Fatalf("%d summary rows, want 96 (48 hours, 2 devices)", n)
	}
	f.c.send(http.MethodPost, apiPrefix+"/tables/"+made.ID.String()+"/records", api.RecordsCreate{Records: []api.RecordInput{{Values: map[string]any{}}}}).
		refused(http.StatusConflict, "summary table")
	f.c.send(http.MethodPatch, url("fields", tbl.Fields[0].ID.String()), map[string]any{"name": "Renamed"}).refused(http.StatusConflict, "summary table")

	// The aggregate comes from the summary, and equals the records' answer.
	got := f.aggregate(f.dayQuery())
	if got.Source != "summary" {
		t.Fatalf("source %q", got.Source)
	}
	got.Source = ""
	if a, b := jsonText(raw), jsonText(got); a != b {
		t.Fatalf("summary answer differs from the records:\n%s\n%s", a, b)
	}
	// Other zones: whole-hour offsets work from an hour summary.
	q := f.dayQuery()
	q.GroupBy[0].TimeZone = "Europe/Berlin"
	if a := f.aggregate(q); a.Source != "summary" {
		t.Fatalf("Berlin source %q", a.Source)
	}
	q.GroupBy[0].TimeZone = "Asia/Kolkata"
	if a := f.aggregate(q); a.Source != "" {
		t.Fatalf("Kolkata source %q: half-hour offsets cannot come from hours", a.Source)
	}
	// Reasons to read the records instead.
	val := f.ts.value.ID
	dev := f.ts.device.ID
	tf := f.ts.time.ID
	for name, mut := range map[string]func(*records.AggregateQuery){
		"a bucket finer than the summary": func(q *records.AggregateQuery) { q.GroupBy[0].Bucket = "minute" },
		"a filter on a field the summary lacks": func(q *records.AggregateQuery) {
			q.Filter = &api.Filter{FieldID: &val, Operator: "gt", Value: 3}
		},
		"a time that is not a bucket boundary": func(q *records.AggregateQuery) {
			q.Filter = &api.Filter{FieldID: &tf, Operator: "gte", Value: f.day0.Add(90 * time.Minute).Format(time.RFC3339)}
		},
		"no bucket": func(q *records.AggregateQuery) { q.GroupBy = q.GroupBy[1:] },
	} {
		q := f.dayQuery()
		mut(&q)
		if a := f.aggregate(q); a.Source != "" {
			t.Errorf("%s: answered from %q", name, a.Source)
		}
	}
	// An aligned time range and a series filter are fine, and equal the records.
	aligned := f.dayQuery()
	aligned.Filter = &api.Filter{Operator: "and", Args: []api.Filter{
		{FieldID: &tf, Operator: "gte", Value: f.day0.Add(24 * time.Hour).Format(time.RFC3339)},
		{FieldID: &dev, Operator: "eq", Value: "b"},
	}}
	fromSummary := f.aggregate(aligned)
	if fromSummary.Source != "summary" || len(fromSummary.Groups) != 1 {
		t.Fatalf("aligned %+v", fromSummary)
	}
	// Compare with the records by turning the summary off for a moment.
	if _, err := f.s.owner().Exec(context.Background(), `UPDATE deskdb.summaries SET state = 'failed' WHERE table_id = $1`, made.ID); err != nil {
		t.Fatal(err)
	}
	direct := f.aggregate(aligned)
	if direct.Source != "" || jsonText(direct.Groups) != jsonText(fromSummary.Groups) {
		t.Fatalf("records %s vs summary %s", jsonText(direct), jsonText(fromSummary))
	}
	if _, err := f.s.owner().Exec(context.Background(), `UPDATE deskdb.summaries SET state = 'current' WHERE table_id = $1`, made.ID); err != nil {
		t.Fatal(err)
	}

	// first and last are kept per bucket.
	var first, last string
	phys := fieldPhysical(f.s, st.Definition.Values[0].Cols["first"])
	physLast := fieldPhysical(f.s, st.Definition.Values[0].Cols["last"])
	dphys := fieldPhysical(f.s, st.Definition.Series[0].Field)
	if err := f.s.pool.QueryRow(context.Background(), `SELECT `+quoteIdent(phys)+`::text, `+quoteIdent(physLast)+`::text FROM `+
		quoteIdent(tableSchema(f.s, made.ID))+`.`+quoteIdent(tablePhysical(f.s, made.ID))+` WHERE `+quoteIdent(dphys)+` = 'a' ORDER BY id LIMIT 1`).Scan(&first, &last); err != nil {
		t.Fatal(err)
	}
	if first != "0" && first != "0.00" || last != "0" && last != "0.00" {
		t.Fatalf("first %s last %s for the first hour", first, last)
	}

	// Late data, an edit and a delete reach the summary.
	late := f.day0.Add(-26 * time.Hour)
	lateRec := addRecordsWith(f.c, f.ts.table.ID, []api.RecordInput{f.ts.reading(late, "a", 100)})[0]
	f.settle(made.ID, "the late reading", func() bool {
		return f.state(made.ID).PendingRanges == 0 && len(f.aggregate(f.dayQuery()).Groups) == 5
	})
	f.c.ok(http.MethodPatch, apiPrefix+"/tables/"+f.ts.table.ID.String()+"/records", api.RecordsUpdate{Records: []api.RecordPatch{
		{ID: lateRec.ID, Values: map[string]any{val.String(): 250}}}}, nil)
	sumOf := func() string {
		a := f.aggregate(f.dayQuery())
		return jsonText(a.Groups[0].Metrics)
	}
	f.settle(made.ID, "the edit", func() bool { return strings.Contains(sumOf(), "250") })
	deleteRecords(f.c, f.ts.table.ID, lateRec.ID)
	f.settle(made.ID, "the delete", func() bool { return len(f.aggregate(f.dayQuery()).Groups) == 4 })
	again := f.aggregate(f.dayQuery())
	again.Source = ""
	if jsonText(again) != jsonText(raw) {
		t.Fatalf("after the delete the answer is %s, want %s", jsonText(again), jsonText(raw))
	}

	// The summary's columns follow the source's flags.
	f.c.ok(http.MethodPatch, url("fields", f.ts.value.ID.String()), map[string]any{"personalData": true}, nil)
	f.settle(made.ID, "the flags", func() bool {
		return getField(f.c, getTable(f.c, made.ID), st.Definition.Values[0].Cols["sum"]).PersonalData
	})
	if a := f.aggregate(f.dayQuery()); a.Source != "" {
		t.Fatalf("a personal field was answered from a summary")
	}

	// A source with summaries is not trashed; deleting the field takes its columns along.
	f.c.send(http.MethodDelete, url("tables", f.ts.table.ID.String()), nil).refused(http.StatusConflict, "Summary tables")
	f.c.ok(http.MethodDelete, url("fields", f.ts.value.ID.String()), nil, nil)
	cols := getTable(f.c, made.ID)
	for _, fld := range cols.Fields {
		if strings.HasPrefix(fld.Name, "Value (") {
			t.Fatalf("column %q is still there", fld.Name)
		}
	}
	// Deleting the summary leaves the source alone.
	f.c.ok(http.MethodDelete, retentionURL(made.ID, f.base.ID, "/summary"), nil, nil)
	if n := f.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = $1 AND object_id = $2`, string(audit.TableSummaryDeleted), made.ID.String()); n != 1 {
		t.Fatalf("%d table.summary.deleted events", n)
	}
}

// The source's mark of the whole table and the flags of its time field reach
// the summary too, not only those of its series and number fields.
func TestSummaryFollowsTheTableMarkAndTheTimeField(t *testing.T) {
	f := newSummaryFixture(t)
	made, st := f.create("hour", "sum")
	marked := func() bool {
		return f.s.count(`SELECT count(*) FROM deskdb.tables WHERE id = $1 AND personal_data`, made.ID) == 1
	}
	if marked() || getField(f.c, getTable(f.c, made.ID), st.Definition.TimeField).PersonalData {
		t.Fatal("marked before the source")
	}
	f.c.ok(http.MethodPut, url("tables", f.ts.table.ID.String(), "personal-data"), map[string]any{"personalData": true}, nil)
	f.settle(made.ID, "the table mark", marked)
	f.c.ok(http.MethodPatch, url("fields", f.ts.time.ID.String()), map[string]any{"personalData": true}, nil)
	f.settle(made.ID, "the time field's mark", func() bool {
		return getField(f.c, getTable(f.c, made.ID), st.Definition.TimeField).PersonalData
	})
	f.c.ok(http.MethodPut, url("tables", f.ts.table.ID.String(), "personal-data"), map[string]any{"personalData": false}, nil)
	f.settle(made.ID, "the mark taken off", func() bool { return !marked() })
}

// Readings that arrive while a summary is in the trash are not lost on it:
// restored, it does not answer until it has computed them.
func TestSummaryRestoredFromTheTrashCatchesUp(t *testing.T) {
	f := newSummaryFixture(t)
	made, _ := f.create("hour", "min", "max", "avg")
	if a := f.aggregate(f.dayQuery()); a.Source != "summary" {
		t.Fatalf("the summary does not answer: %q", a.Source)
	}
	f.c.ok(http.MethodDelete, retentionURL(made.ID, f.base.ID, "/summary"), nil, nil)
	addRecordsWith(f.c, f.ts.table.ID, []api.RecordInput{f.ts.reading(f.day0.Add(3*time.Hour), "a", 1000)})
	deadline := time.Now().Add(30 * time.Second)
	for f.s.count(`SELECT count(*) FROM deskdb.summary_dirty WHERE summary_id = $1`, made.ID) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the reading never marked the summary in the trash")
		}
		time.Sleep(100 * time.Millisecond)
	}
	var items []api.TrashItem
	f.c.ok(http.MethodGet, url("workspaces", f.base.WorkspaceID.String(), "trash"), nil, &items)
	for _, it := range items {
		if it.ObjectID == made.ID {
			restore(f.c, it).wantStatus(http.StatusOK)
		}
	}
	if a := f.aggregate(f.dayQuery()); a.Source != "" {
		t.Fatal("the restored summary answered before it caught up")
	}
	raw := f.aggregate(f.dayQuery())
	f.settle(made.ID, "the catch-up", func() bool { return f.aggregate(f.dayQuery()).Source == "summary" })
	got := f.aggregate(f.dayQuery())
	got.Source = ""
	if jsonText(got) != jsonText(raw) {
		t.Fatalf("after the restore the summary answers %s, the records %s", jsonText(got), jsonText(raw))
	}
}

// Asking for a recomputation again and again queues one, and the refresh
// takes the smaller ranges inside it along.
func TestSummaryRecomputeIsQueuedOnce(t *testing.T) {
	f := newSummaryFixture(t)
	made, _ := f.create("hour", "sum")
	for range 5 {
		f.c.ok(http.MethodPost, retentionURL(made.ID, f.base.ID, "/summary/refresh"), nil, nil)
	}
	if n := f.s.count(`SELECT count(*) FROM deskdb.summary_dirty WHERE summary_id = $1`, made.ID); n != 1 {
		t.Fatalf("%d ranges wait after five requests", n)
	}
	if _, err := f.s.owner().Exec(context.Background(), `INSERT INTO deskdb.summary_dirty (summary_id, from_ts, to_ts)
		VALUES ($1, $2, $3), ($1, $3, $4)`, made.ID, f.day0, f.day0.Add(time.Hour), f.day0.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	f.settle(made.ID, "the recomputation", func() bool { return f.state(made.ID).State == "current" })
	if n := f.s.count(`SELECT count(*) FROM deskdb.summary_dirty WHERE summary_id = $1`, made.ID); n != 0 {
		t.Fatalf("%d ranges left", n)
	}
}

// The flag sync only adds rules to a summary: a stricter rule set on the
// summary itself survives a sync from the source.
func TestSummaryKeepsItsOwnStricterRules(t *testing.T) {
	f := newSummaryFixture(t)
	made, st := f.create("hour", "sum")
	sum := st.Definition.Values[0].Cols["sum"]
	f.c.ok(http.MethodPut, url("tables", made.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "hide", Viewer: "edit"},
		Fields: []api.FieldAccessRule{{FieldID: sum, Access: api.RoleFieldAccess{Editor: "edit", Commenter: "edit", Viewer: "hide"}}},
	}, nil)
	// A rule of the source: the sync copies it.
	f.c.ok(http.MethodPut, url("tables", f.ts.table.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"},
		Fields: []api.FieldAccessRule{{FieldID: f.ts.value.ID, Access: api.RoleFieldAccess{Editor: "hide", Commenter: "edit", Viewer: "edit"}}},
	}, nil)
	rule := func(sql string, args ...any) bool { return f.s.count(sql, args...) == 1 }
	f.settle(made.ID, "the copied rule", func() bool {
		return rule(`SELECT count(*) FROM deskdb.field_access WHERE field_id = $1 AND role = 'editor' AND access = 'hide'`, sum)
	})
	if !rule(`SELECT count(*) FROM deskdb.field_access WHERE field_id = $1 AND role = 'viewer' AND access = 'hide'`, sum) {
		t.Fatal("the sync took off the summary's own field rule")
	}
	if !rule(`SELECT count(*) FROM deskdb.table_access WHERE table_id = $1 AND role = 'commenter' AND access = 'hide'`, made.ID) {
		t.Fatal("the sync took off the summary's own table rule")
	}
}

func TestSummaryKeepsWhatRetentionDropped(t *testing.T) {
	f := newSummaryFixture(t)
	made, _ := f.create("day", "sum", "count", "avg", "min", "max")
	before := f.aggregate(f.dayQuery())
	if before.Source != "summary" {
		t.Fatalf("source %q", before.Source)
	}
	// The range is not dropped while a refresh waits for it.
	path := retentionURL(f.ts.table.ID, f.base.ID, "/retention")
	f.c.ok(http.MethodPut, path, map[string]any{"days": 30, "confirm": "Readings"}, nil)
	if _, err := f.s.owner().Exec(context.Background(), `INSERT INTO deskdb.summary_dirty (summary_id, from_ts, to_ts) VALUES ($1, $2, $3)`,
		made.ID, f.day0, f.day0.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	skips, err := f.s.app.Retention.RunAll(context.Background())
	if err != nil || len(skips) != 1 || !strings.Contains(skips[0].Reason, "summary") {
		t.Fatalf("skips %+v %v", skips, err)
	}
	f.settle(made.ID, "the refresh", func() bool { return f.state(made.ID).PendingRanges == 0 })
	if skips, err = f.s.app.Retention.RunAll(context.Background()); err != nil || len(skips) != 0 {
		t.Fatalf("run %+v %v", skips, err)
	}
	if n := f.s.count(`SELECT count(*) FROM ` + quoteIdent(f.ts.schema) + `.` + quoteIdent(f.ts.physical)); n != 0 {
		t.Fatalf("%d raw records are left", n)
	}
	st := f.state(made.ID)
	if st.FrozenBefore == nil {
		t.Fatalf("state %+v", st)
	}
	after := f.aggregate(f.dayQuery())
	if after.Source != "summary" || jsonText(after) != jsonText(before) {
		t.Fatalf("the summary lost its data: %s vs %s", jsonText(after), jsonText(before))
	}
	// A late reading for the dropped range is stored but never computed again.
	addRecordsWith(f.c, f.ts.table.ID, []api.RecordInput{f.ts.reading(f.day0.Add(time.Hour), "a", 9999)})
	f.settle(made.ID, "nothing to do", func() bool { return f.state(made.ID).PendingRanges == 0 })
	time.Sleep(300 * time.Millisecond)
	f.settle(made.ID, "nothing to do", func() bool { return f.state(made.ID).PendingRanges == 0 })
	if again := f.aggregate(f.dayQuery()); jsonText(again) != jsonText(before) {
		t.Fatalf("a frozen range changed: %s", jsonText(again))
	}
}

func jsonText(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func tableSchema(s *server, tableID uuid.UUID) string { sch, _ := s.physical(tableID); return sch }

func tablePhysical(s *server, tableID uuid.UUID) string { _, p := s.physical(tableID); return p }

func fieldPhysical(s *server, fieldID uuid.UUID) string {
	var p string
	if err := s.pool.QueryRow(context.Background(), `SELECT physical_name FROM deskdb.fields WHERE id = $1`, fieldID).Scan(&p); err != nil {
		s.t.Fatal(err)
	}
	return p
}

func getField(c *client, table api.Table, id uuid.UUID) api.Field {
	for _, f := range table.Fields {
		if f.ID == id {
			return f
		}
	}
	c.t.Fatalf("no field %s", id)
	return api.Field{}
}

// ----------------------------------------------------------- role matrix

var (
	retentionSeries   = map[*roleFixture]series{}
	retentionSeriesMu sync.Mutex
)

// seriesOf makes the fixture's time series once.
func (f *roleFixture) seriesOf() series {
	retentionSeriesMu.Lock()
	defer retentionSeriesMu.Unlock()
	if ts, ok := retentionSeries[f]; ok {
		return ts
	}
	ts := createSeries(f.ada, f.s, f.base.ID, "Sensor readings", nil)
	retentionSeries[f] = ts
	return ts
}

// summaryOf makes a summary of the fixture's time series.
func (f *roleFixture) summaryOf() api.TableSummary {
	ts := f.seriesOf()
	var made api.TableSummary
	f.ada.ok(http.MethodPost, retentionURL(ts.table.ID, f.base.ID, "/summaries"), manage.SummaryInput{
		Bucket: "hour", Series: []uuid.UUID{ts.device.ID},
		Values: []manage.SummaryPick{{FieldID: ts.value.ID, Aggregates: []string{"sum"}}},
	}, &made)
	return made
}

var retentionRoleCases = []roleCase{
	{"getTableRetention", authz.ActionRead, func(f *roleFixture, c *client) response {
		return c.send(http.MethodGet, retentionURL(f.seriesOf().table.ID, f.base.ID, "/retention"), nil)
	}},
	{"previewTableRetention", authz.ActionRead, func(f *roleFixture, c *client) response {
		return c.send(http.MethodGet, retentionURL(f.seriesOf().table.ID, f.base.ID, "/retention/preview?days=10"), nil)
	}},
	{"setTableRetention", authz.ActionTrashPurge, func(f *roleFixture, c *client) response {
		return c.send(http.MethodPut, retentionURL(f.seriesOf().table.ID, f.base.ID, "/retention"),
			map[string]any{"days": 90, "confirm": "Sensor readings"})
	}},
	{"createTableSummary", authz.ActionSchemaEdit, func(f *roleFixture, c *client) response {
		ts := f.seriesOf()
		return c.send(http.MethodPost, retentionURL(ts.table.ID, f.base.ID, "/summaries"), manage.SummaryInput{
			Bucket: "day", Series: []uuid.UUID{ts.device.ID}})
	}},
	{"listTableSummaries", authz.ActionRead, func(f *roleFixture, c *client) response {
		return c.send(http.MethodGet, retentionURL(f.seriesOf().table.ID, f.base.ID, "/summaries"), nil)
	}},
	{"getTableSummary", authz.ActionRead, func(f *roleFixture, c *client) response {
		return c.send(http.MethodGet, retentionURL(f.summaryOf().ID, f.base.ID, "/summary"), nil)
	}},
	{"refreshTableSummary", authz.ActionSchemaEdit, func(f *roleFixture, c *client) response {
		return c.send(http.MethodPost, retentionURL(f.summaryOf().ID, f.base.ID, "/summary/refresh"), nil)
	}},
	{"deleteTableSummary", authz.ActionSchemaEdit, func(f *roleFixture, c *client) response {
		return c.send(http.MethodDelete, retentionURL(f.summaryOf().ID, f.base.ID, "/summary"), nil)
	}},
}

func init() {
	roleCases = append(roleCases, retentionRoleCases...)
	alsoNeeds["setTableRetention"] = []authz.Action{authz.ActionSchemaEdit, authz.ActionRecordDelete, authz.ActionSchemaDelete}
	auditedBy["setTableRetention"] = audit.TableRetentionSet
	auditedBy["createTableSummary"] = audit.TableSummaryCreated
	auditedBy["deleteTableSummary"] = audit.TableSummaryDeleted
	auditReadOnly = append(auditReadOnly, "getTableRetention", "previewTableRetention", "listTableSummaries", "getTableSummary", "refreshTableSummary")
	auditedElsewhere[audit.TableRetentionDropped] = "TestRetentionDropsWholePartitions"
}

var _ = slices.Contains[[]string]

// A refresh that died in the middle leaves its range on the list: the next
// refresh computes it, and the summary is whole again.
func TestSummaryRefreshResumesAfterACrash(t *testing.T) {
	f := newSummaryFixture(t)
	made, _ := f.create("hour", "sum", "count")
	table := quoteIdent(tableSchema(f.s, made.ID)) + `.` + quoteIdent(tablePhysical(f.s, made.ID))
	want := f.s.count(`SELECT count(*) FROM ` + table)
	if want != 96 {
		t.Fatalf("%d rows", want)
	}
	// The crash: half the rows are missing, one is wrong, the range is listed.
	ctx := context.Background()
	if _, err := f.s.owner().Exec(ctx, `DELETE FROM `+table+` WHERE id IN (SELECT id FROM `+table+` ORDER BY id LIMIT 40)`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.owner().Exec(ctx, `INSERT INTO deskdb.summary_dirty (summary_id, from_ts, to_ts) VALUES ($1, $2, $3)`,
		made.ID, f.day0, f.day0.Add(72*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if st := f.state(made.ID); st.PendingRanges != 1 || st.State != "filling" {
		t.Fatalf("state %+v", st)
	}
	f.settle(made.ID, "the resumed refresh", func() bool { return f.state(made.ID).PendingRanges == 0 })
	if got := f.s.count(`SELECT count(*) FROM ` + table); got != want {
		t.Fatalf("%d rows after the refresh, want %d", got, want)
	}
	// Asking for the same range twice changes nothing.
	f.settle(made.ID, "nothing", func() bool { return true })
	if got := f.s.count(`SELECT count(*) FROM ` + table); got != want {
		t.Fatalf("%d rows", got)
	}
}
