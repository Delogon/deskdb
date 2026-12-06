package integration

// Large-table mode (M7-D08): counts, the list timeout, bounded groups, edits
// and deletes over a filter, a table's own history retention, streamed export.
// The tests lower storage.large_rows instead of loading millions of rows; the
// scale rig (scripts/scale) runs the same paths at 1 and 10 million.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/largetable"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tablehealth"
)

// largeFrom makes the table large from this many records (storage.large_rows).
func (f *advisorFixture) largeFrom(rows int64) {
	f.s.t.Helper()
	if err := f.s.app.Settings.Update(context.Background(), userID(f.s, adminEmail), map[string]any{tablehealth.KeyLargeRows: rows}); err != nil {
		f.s.t.Fatal(err)
	}
}

func (f *advisorFixture) filter(field api.Field, op string, value any) map[string]any {
	return map[string]any{"fieldId": field.ID.String(), "operator": op, "value": value}
}

func (f *advisorFixture) page(body map[string]any) (api.RecordsPage, response) {
	f.s.t.Helper()
	r := f.admin.send(http.MethodPost, url("tables", f.table.ID.String(), "records", "query"), body)
	var page api.RecordsPage
	if r.status == http.StatusOK {
		r.into(&page)
	}
	return page, r
}

func (f *advisorFixture) counted(filter any) api.RecordsPage {
	f.s.t.Helper()
	body := map[string]any{"limit": 10, "includeCount": true}
	if filter != nil {
		body["filter"] = filter
	}
	page, r := f.page(body)
	r.wantStatus(http.StatusOK)
	return page
}

func (f *advisorFixture) sql(query string, args ...any) {
	f.s.t.Helper()
	if _, err := f.s.pool.Exec(context.Background(), query, args...); err != nil {
		f.s.t.Fatalf("%s: %v", query, err)
	}
}

func TestLargeTableCountKinds(t *testing.T) {
	f := newAdvisorFixture(t, 30000)
	small := f.counted(nil)
	if small.CountKind != records.CountExact || small.Total == nil || *small.Total != 30000 {
		t.Fatalf("a small table counts exactly: %v %q", small.Total, small.CountKind)
	}

	f.largeFrom(20000)
	// Nothing filters: the estimate, shown as "about".
	all := f.counted(nil)
	if all.CountKind != records.CountEstimate || all.Total == nil || *all.Total < 27000 || *all.Total > 33000 {
		t.Fatalf("unfiltered count = %v %q, want an estimate near 30000", all.Total, all.CountKind)
	}
	// A filter that matches few records is counted exactly.
	few := f.counted(f.filter(f.customer, "eq", "c42"))
	if few.CountKind != records.CountExact || few.Total == nil || *few.Total != 6 {
		t.Fatalf("filtered count = %v %q, want 6 exact", few.Total, few.CountKind)
	}
	// A filter that matches most of the table stops at the cap.
	many := f.counted(f.filter(f.amount, "gte", 0))
	if many.CountKind != records.CountCapped || many.Total == nil || *many.Total != records.CountCap {
		t.Fatalf("broad count = %v %q, want %d capped", many.Total, many.CountKind, records.CountCap)
	}
	// The thresholds: exactly the cap is exact, one more is capped.
	amount := pgx.Identifier{f.column[f.amount.ID]}.Sanitize()
	f.sql(fmt.Sprintf(`UPDATE %s SET %s = -7 WHERE ctid IN (SELECT ctid FROM %s LIMIT %d)`, f.qualified(), amount, f.qualified(), records.CountCap))
	edge := f.counted(f.filter(f.amount, "eq", -7))
	if edge.CountKind != records.CountExact || *edge.Total != records.CountCap {
		t.Fatalf("count at the cap = %v %q, want %d exact", edge.Total, edge.CountKind, records.CountCap)
	}
	f.sql(fmt.Sprintf(`UPDATE %s SET %s = -7 WHERE ctid IN (SELECT ctid FROM %s WHERE %s <> -7 LIMIT 1)`, f.qualified(), amount, f.qualified(), amount))
	over := f.counted(f.filter(f.amount, "eq", -7))
	if over.CountKind != records.CountCapped || *over.Total != records.CountCap {
		t.Fatalf("count above the cap = %v %q, want %d capped", over.Total, over.CountKind, records.CountCap)
	}
}

// fuse makes the list timeout of a large table short.
type fuse struct {
	records.LargeMode
	d time.Duration
}

func (f fuse) ListTimeout(context.Context) time.Duration { return f.d }

func TestSlowListAnswersWithARefusalThatNamesTheSortAndTheFilter(t *testing.T) {
	f := newAdvisorFixture(t, 40000)
	f.largeFrom(20000)
	f.s.app.Records.SetLargeMode(fuse{f.s.app.LargeTable, time.Millisecond})
	body := map[string]any{
		"limit": 50, "sorts": []map[string]any{{"fieldId": f.amount.ID.String(), "direction": "desc"}},
		"filter": map[string]any{"operator": "and", "args": []any{f.filter(f.customer, "eq", "c42")}},
	}
	_, r := f.page(body)
	r.wantStatus(http.StatusServiceUnavailable)
	var problem struct {
		Type    string   `json:"type"`
		Detail  string   `json:"detail"`
		TableID string   `json:"tableId"`
		Sorts   []string `json:"sorts"`
		Filters []string `json:"filters"`
		Index   string   `json:"index"`
	}
	r.into(&problem)
	if problem.Type != records.ProblemTypeSlowList || problem.TableID != f.table.ID.String() ||
		len(problem.Sorts) != 1 || problem.Sorts[0] != "Amount" || len(problem.Filters) != 1 || problem.Filters[0] != "Customer code" ||
		problem.Index != "none" || !strings.Contains(problem.Detail, "health") {
		t.Fatalf("the refusal = %+v", problem)
	}
	// While an index for the sort is being built, the refusal says so.
	f.sql(`INSERT INTO deskdb.managed_indexes (base_id, table_id, schema_name, field_ids, kind, index_name, definition, state)
		VALUES ($1, $2, $3, $4, 'btree', 'di_d08test0001', 'x', 'building')`, f.base.ID, f.table.ID, f.schema, []uuid.UUID{f.amount.ID})
	_, r = f.page(body)
	r.wantStatus(http.StatusServiceUnavailable)
	r.into(&problem)
	if problem.Index != "building" || !strings.Contains(problem.Detail, "being built") {
		t.Fatalf("the refusal while an index is built = %+v", problem)
	}
	// The same list on a small table is not limited.
	f.largeFrom(10_000_000)
	if _, r = f.page(body); r.status != http.StatusOK {
		t.Fatalf("a small table's list: %d %s", r.status, r.body)
	}
}

func TestLargeTableGroupsAndFootersAreBounded(t *testing.T) {
	f := newAdvisorFixture(t, 0)
	customer := pgx.Identifier{f.column[f.customer.ID]}.Sanitize()
	amount := pgx.Identifier{f.column[f.amount.ID]}.Sanitize()
	f.sql(fmt.Sprintf(`INSERT INTO %s (id, %s, %s) SELECT gen_random_uuid(), i, 'g' || lpad(i::text, 7, '0') FROM generate_series(1, 100000) i`,
		f.qualified(), amount, customer))
	f.sql("ANALYZE " + f.qualified())
	groupsPath := url("tables", f.table.ID.String(), "records", "groups")
	spec := api.RecordGroupsQuery{GroupFields: []uuid.UUID{f.customer.ID}, SummaryFields: []uuid.UUID{f.amount.ID}}

	// A small table lists every group.
	var all api.RecordGroupsResult
	f.admin.ok(http.MethodPost, groupsPath, spec, &all)
	if len(all.Groups) != 100000 || all.Truncated {
		t.Fatalf("a small table: %d groups, truncated %v", len(all.Groups), all.Truncated)
	}

	f.largeFrom(50000)
	started := time.Now()
	var cut api.RecordGroupsResult
	f.admin.ok(http.MethodPost, groupsPath, spec, &cut)
	if len(cut.Groups) != records.GroupCap || !cut.Truncated || cut.Limit != records.GroupCap {
		t.Fatalf("a large table: %d groups, truncated %v, limit %d", len(cut.Groups), cut.Truncated, cut.Limit)
	}
	if first := fmt.Sprint(cut.Groups[0].Values[0]); first != "g0000001" || cut.Groups[0].Count != 1 {
		t.Fatalf("the first group is %q (%d records)", first, cut.Groups[0].Count)
	}
	if took := time.Since(started); took > 20*time.Second {
		t.Fatalf("100,000 groups took %v", took)
	}

	// Footers: the estimate for the plain count, a capped count under a filter.
	sums := url("tables", f.table.ID.String(), "records", "summaries")
	var out map[string]any
	f.admin.ok(http.MethodPost, sums, api.RecordSummariesQuery{Columns: []api.ColumnSummary{{FieldID: f.customer.ID, Operator: "count"}}}, &out)
	kinds, _ := out[records.SummaryKindsKey].(map[string]any)
	if kinds[f.customer.ID.String()] != records.CountEstimate {
		t.Fatalf("the footer count of a large table: %v", out)
	}
	filter := api.Filter{FieldID: &f.amount.ID, Operator: "gte", Value: 0}
	out = nil
	f.admin.ok(http.MethodPost, sums, api.RecordSummariesQuery{Filter: &filter, Columns: []api.ColumnSummary{{FieldID: f.customer.ID, Operator: "count"}}}, &out)
	kinds, _ = out[records.SummaryKindsKey].(map[string]any)
	if kinds[f.customer.ID.String()] != records.CountCapped || fmt.Sprint(out[f.customer.ID.String()]) != fmt.Sprint(records.CountCap) {
		t.Fatalf("the filtered footer count of a large table: %v", out)
	}
	// A footer that cannot finish in time says so instead of waiting.
	f.s.app.Records.SetLargeMode(fuse{f.s.app.LargeTable, time.Millisecond})
	out = nil
	f.admin.ok(http.MethodPost, sums, api.RecordSummariesQuery{Columns: []api.ColumnSummary{{FieldID: f.amount.ID, Operator: "sum"}}}, &out)
	kinds, _ = out[records.SummaryKindsKey].(map[string]any)
	if kinds[f.amount.ID.String()] != records.SummaryTooSlow || out[f.amount.ID.String()] != nil {
		t.Fatalf("a slow footer: %v", out)
	}
}

// waitBulk polls a bulk job until it ends.
func waitBulk(t *testing.T, c *client, tableID, jobID uuid.UUID) api.BulkJob {
	t.Helper()
	deadline := time.Now().Add(3 * time.Minute)
	for {
		var job api.BulkJob
		c.ok(http.MethodGet, url("tables", tableID.String(), "bulk-jobs", jobID.String()), nil, &job)
		if job.State != "running" {
			return job
		}
		if time.Now().After(deadline) {
			t.Fatalf("the job is still running: %+v", job)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func TestBulkEditOverAFilterIsOneUndoableChange(t *testing.T) {
	f := newAdvisorFixture(t, 12000)
	f.largeFrom(5000)
	start := url("tables", f.table.ID.String(), "bulk-jobs")
	everything := f.filter(f.amount, "gte", 0)

	// Over the cap: refused with the reason, nothing queued.
	f.s.app.Records.SetBulkLimit(100)
	r := f.admin.send(http.MethodPost, start, map[string]any{"kind": "update", "filter": everything, "values": map[string]any{f.customer.ID.String(): "bulk"}})
	r.wantStatus(http.StatusUnprocessableEntity)
	if !strings.Contains(string(r.body), "more than 100 records") {
		t.Fatalf("the refusal does not say why: %s", r.body)
	}
	f.s.app.Records.SetBulkLimit(0)
	if n := f.s.count(`SELECT count(*) FROM deskdb.changes WHERE table_id = $1`, f.table.ID); n != 0 {
		t.Fatalf("%d changes after a refusal", n)
	}

	var job api.BulkJob
	f.admin.ok(http.MethodPost, start, map[string]any{"kind": "update", "filter": everything, "values": map[string]any{f.customer.ID.String(): "bulk"}}, &job)
	if job.State != "running" && job.State != "done" || job.Total != 12000 {
		t.Fatalf("the job at the start: %+v", job)
	}
	job = waitBulk(t, f.admin, f.table.ID, job.ID)
	if job.State != "done" || job.Done != 12000 {
		t.Fatalf("the job: %+v", job)
	}
	if n := f.s.count(fmt.Sprintf(`SELECT count(*) FROM %s WHERE %s = 'bulk'`, f.qualified(), pgx.Identifier{f.column[f.customer.ID]}.Sanitize())); n != 12000 {
		t.Fatalf("%d records were edited", n)
	}
	// One change set for all 12,000 records, in batches.
	if n := f.s.count(`SELECT count(*) FROM deskdb.changes WHERE table_id = $1`, f.table.ID); n != 1 {
		t.Fatalf("%d change sets", n)
	}
	d := readChange(f.admin, job.ID)
	if d.Change.RecordCount != 12000 || d.Change.State != "done" || d.Change.Kind != "update" {
		t.Fatalf("the change: %+v", d.Change)
	}

	// And one undo reverses it, as a job (more than 5,000 records).
	r = f.admin.send(http.MethodPost, undoPath(job.ID), api.UndoRequest{})
	r.wantStatus(http.StatusAccepted)
	var undo api.UndoResult
	r.into(&undo)
	deadline := time.Now().Add(3 * time.Minute)
	for {
		if c := readChange(f.admin, *undo.ChangeID); c.Change.State == "done" || c.Change.State == "failed" {
			if c.Change.State != "done" {
				t.Fatalf("the undo: %+v", c.Change)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the undo is still running")
		}
		time.Sleep(300 * time.Millisecond)
	}
	if n := f.s.count(fmt.Sprintf(`SELECT count(*) FROM %s WHERE %s = 'bulk'`, f.qualified(), pgx.Identifier{f.column[f.customer.ID]}.Sanitize())); n != 0 {
		t.Fatalf("%d records are still edited after the undo", n)
	}

	// A delete over a filter moves the matching records to the trash.
	f.admin.ok(http.MethodPost, start, map[string]any{"kind": "delete", "filter": f.filter(f.customer, "eq", "c42")}, &job)
	job = waitBulk(t, f.admin, f.table.ID, job.ID)
	if job.State != "done" || job.Done == 0 || job.Done != job.Total {
		t.Fatalf("the delete job: %+v", job)
	}
	if n := f.s.count(fmt.Sprintf(`SELECT count(*) FROM %s WHERE %s = 'c42'`, f.qualified(), pgx.Identifier{f.column[f.customer.ID]}.Sanitize())); n != 0 {
		t.Fatalf("%d records match after the delete", n)
	}
	// A filter that selects nothing starts nothing.
	f.admin.send(http.MethodPost, start, map[string]any{"kind": "delete", "filter": f.filter(f.customer, "eq", "no such")}).wantStatus(http.StatusUnprocessableEntity)
}

func init() {
	auditedElsewhere[audit.RecordsBulkFinished] = "TestBulkEditOverAFilterIsOneUndoableChange"
}

func TestAHistoryKeepOfATableRemovesOnlyItsOwnOldHistory(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.HistoryRetention = 365 * 24 * time.Hour })
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Projects")
	table := createTable(ada, base.ID, "Tasks")
	name := primary(ada, table)
	other := createTable(ada, base.ID, "Other")
	otherName := primary(ada, other)
	create := func(tableID uuid.UUID, field api.Field, value string) (api.Record, uuid.UUID) {
		r := ada.send(http.MethodPost, url("tables", tableID.String(), "records"),
			api.RecordsCreate{Records: []api.RecordInput{{Values: map[string]any{field.ID.String(): value}}}})
		r.wantStatus(http.StatusCreated)
		var out []api.Record
		r.into(&out)
		return out[0], changeOfResponse(t, r)
	}
	_, keptChange := create(table.ID, name, "Recent")
	_, oldChange := create(table.ID, name, "Old")
	otherRec, _ := create(other.ID, otherName, "Elsewhere")
	ensureHistoryBack(t, s, 120)
	owner := s.owner()
	ctx := context.Background()
	for _, q := range []string{
		`UPDATE deskdb.record_history SET created_at = now() - interval '90 days' WHERE change_id = $1`,
		`UPDATE deskdb.changes SET created_at = now() - interval '90 days' WHERE id = $1`,
	} {
		if _, err := owner.Exec(ctx, q, oldChange); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := owner.Exec(ctx, `UPDATE deskdb.record_history SET created_at = now() - interval '90 days' WHERE table_id = $1`, other.ID); err != nil {
		t.Fatal(err)
	}

	path := url("bases", base.ID.String(), "tables", table.ID.String(), "history-keep")
	var keep largetable.HistoryKeep
	ada.ok(http.MethodGet, path, nil, &keep)
	if keep.Days != nil || keep.Oldest == nil || keep.Effective != 365 || keep.InstanceDays != 365 {
		t.Fatalf("before: %+v", keep)
	}
	ada.ok(http.MethodPut, path, map[string]any{"days": 30}, &keep)
	if keep.Days == nil || *keep.Days != 30 || keep.Effective != 30 {
		t.Fatalf("after setting: %+v", keep)
	}
	if n, err := s.app.LargeTable.Prune(ctx); err != nil || n == 0 {
		t.Fatalf("Prune = %d, %v", n, err)
	}
	ada.send(http.MethodGet, url("changes", oldChange.String()), nil).wantStatus(http.StatusNotFound)
	readChange(ada, keptChange)
	// The other table has no setting of its own: its old history stays.
	if n := s.count(`SELECT count(*) FROM deskdb.record_history WHERE table_id = $1 AND record_id = $2`, other.ID, otherRec.ID); n == 0 {
		t.Fatal("the history of a table without a setting was removed")
	}
	// Longer than the instance keeps it is refused; null follows the instance again.
	ada.send(http.MethodPut, path, map[string]any{"days": 366}).wantStatus(http.StatusUnprocessableEntity)
	ada.send(http.MethodPut, path, map[string]any{"days": 0}).wantStatus(http.StatusUnprocessableEntity)
	ada.ok(http.MethodPut, path, map[string]any{"days": nil}, &keep)
	if keep.Days != nil || keep.Effective != 365 {
		t.Fatalf("after clearing: %+v", keep)
	}
}

// exportFlat streams an export of more records than the old cap and checks
// that all of them arrive while the heap stays flat.
func TestExportStreamsEveryRecordWithFlatMemory(t *testing.T) {
	if testing.Short() {
		t.Skip("exports 250,000 records")
	}
	const rows = 250000
	f := newAdvisorFixture(t, rows)
	f.largeFrom(100000)
	ctx := context.Background()
	actor := aiActor(f.s)
	job, err := f.s.app.Transfer.PrepareExport(ctx, actor, f.table.ID, api.ExportRequest{Format: "csv", FieldIDs: []uuid.UUID{f.customer.ID, f.amount.ID}, Locale: "en"})
	if err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	var base runtime.MemStats
	runtime.ReadMemStats(&base)
	var peak uint64
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			case <-time.After(10 * time.Millisecond):
				var m runtime.MemStats
				runtime.ReadMemStats(&m)
				peak = max(peak, m.HeapInuse)
			}
		}
	}()
	counter := &lineCounter{}
	err = job.Run(ctx, counter)
	close(stop)
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if counter.lines != rows+1 {
		t.Fatalf("the export has %d lines, want %d (header and every record)", counter.lines, rows+1)
	}
	// The old export held every record of a page set in memory: 100,000 records took about 400 MB.
	if grown := int64(peak) - int64(base.HeapInuse); grown > 120<<20 {
		t.Fatalf("the heap grew by %d MB while exporting %d records", grown>>20, rows)
	}
	t.Logf("exported %d records, %d bytes, heap grew by at most %d MB", rows, counter.bytes, (int64(peak)-int64(base.HeapInuse))>>20)
}

type lineCounter struct{ lines, bytes int }

func (c *lineCounter) Write(p []byte) (int, error) {
	c.lines += bytes.Count(p, []byte{'\n'})
	c.bytes += len(p)
	return len(p), nil
}

func TestSpreadsheetAndJSONExportsStreamToo(t *testing.T) {
	f := newAdvisorFixture(t, 20)
	// The check reads the count of the table; a table this small passes, and a json export works.
	r := f.admin.send(http.MethodPost, url("tables", f.table.ID.String(), "export"), api.ExportRequest{Format: "xlsx"})
	r.wantStatus(http.StatusOK)
	if !bytes.HasPrefix(r.body, []byte("PK")) {
		t.Fatalf("not a spreadsheet: %q", r.body[:min(len(r.body), 20)])
	}
	var out []map[string]any
	j := f.admin.send(http.MethodPost, url("tables", f.table.ID.String(), "export"), api.ExportRequest{Format: "json"})
	j.wantStatus(http.StatusOK)
	if err := json.Unmarshal(j.body, &out); err != nil || len(out) != 20 {
		t.Fatalf("json export: %d records, %v", len(out), err)
	}
}

// The new endpoints are in the role matrix.
var largeTableRoleCases = []roleCase{
	{"startBulkRecords", authz.ActionRecordWrite, send(http.MethodPost,
		func(f *roleFixture) string { return url("tables", f.table.ID.String(), "bulk-jobs") },
		func(f *roleFixture) any {
			return api.BulkRecordsRequest{Kind: "update", Values: map[string]any{f.number.ID.String(): 4}}
		})},
	{"getBulkRecords", authz.ActionRead, func(f *roleFixture, c *client) response {
		var job api.BulkJob
		f.ada.ok(http.MethodPost, url("tables", f.table.ID.String(), "bulk-jobs"),
			api.BulkRecordsRequest{Kind: "update", Values: map[string]any{f.number.ID.String(): 5}}, &job)
		return c.send(http.MethodGet, url("tables", f.table.ID.String(), "bulk-jobs", job.ID.String()), nil)
	}},
	{"cancelBulkRecords", authz.ActionRecordWrite, func(f *roleFixture, c *client) response {
		var job api.BulkJob
		f.ada.ok(http.MethodPost, url("tables", f.table.ID.String(), "bulk-jobs"),
			api.BulkRecordsRequest{Kind: "update", Values: map[string]any{f.number.ID.String(): 6}}, &job)
		return c.send(http.MethodPost, url("tables", f.table.ID.String(), "bulk-jobs", job.ID.String(), "cancel"), nil)
	}},
	{"getTableHistoryKeep", authz.ActionRead, send(http.MethodGet,
		func(f *roleFixture) string {
			return url("bases", f.base.ID.String(), "tables", f.table.ID.String(), "history-keep")
		}, nil)},
	{"setTableHistoryKeep", authz.ActionTrashPurge, send(http.MethodPut,
		func(f *roleFixture) string {
			return url("bases", f.base.ID.String(), "tables", f.table.ID.String(), "history-keep")
		},
		func(*roleFixture) any { return map[string]any{"days": nil} })},
}

func init() {
	roleCases = append(roleCases, largeTableRoleCases...)
	auditedBy["startBulkRecords"] = audit.RecordsBulkStarted
	auditedBy["setTableHistoryKeep"] = audit.TableHistoryKeepSet
	// Cancelling only asks the job to stop; the job's own end is recorded as records.bulk.finished.
	auditReadOnly = append(auditReadOnly, "getBulkRecords", "cancelBulkRecords", "getTableHistoryKeep")
}

var _ = fmt.Sprintf
