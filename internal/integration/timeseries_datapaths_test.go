package integration

// M7 fix pass (w3): the data paths of a time series: partitions made only
// where readings fall, what retention takes with the readings it drops.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/partition"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/timeseries/convert"
)

func partitionCount(t *testing.T, s *server, ts series) int {
	t.Helper()
	parts, err := partition.New(s.pool, nil).List(context.Background(), partition.Spec{
		Schema: ts.schema, Table: ts.physical, Key: "id", Kind: partition.KeyUUIDv7, Width: "month"})
	if err != nil {
		t.Fatal(err)
	}
	return len(parts)
}

// One stray old reading makes its own partition, not every month up to now,
// whether it comes through the batch endpoint or a single create.
func TestStrayOldReadingMakesOnePartition(t *testing.T) {
	s, c, _, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", nil)
	before := partitionCount(t, s, ts)
	now := time.Now().UTC()

	body := fmt.Sprintf("{\"At\":%q,\"Device\":\"a\",\"Value\":1}\n{\"At\":%q,\"Device\":\"a\",\"Value\":2}\n",
		now.AddDate(-4, 0, 0).Format(time.RFC3339), now.Format(time.RFC3339))
	if r := ingestOK(c, ts, "", ndjson, body, nil); r.Written != 2 {
		t.Fatalf("ingest: %+v", r)
	}
	if after := partitionCount(t, s, ts); after != before+1 {
		t.Fatalf("batch: %d partitions before, %d after: one stray reading must add one", before, after)
	}

	addRecordsWith(c, ts.table.ID, []api.RecordInput{ts.reading(now.AddDate(-9, 0, 0), "a", 3), ts.reading(now.Add(-time.Minute), "a", 4)})
	if after := partitionCount(t, s, ts); after != before+2 {
		t.Fatalf("create: %d partitions before, %d after: want %d", before, after, before+2)
	}
	if n := readingCount(s, ts); n != 4 {
		t.Fatalf("%d readings", n)
	}
}

// Retention takes along what hangs on the dropped readings by id: comments,
// per-record history, notifications and trash entries. Those of readings it
// keeps stay.
func TestRetentionRemovesWhatHangsOnDroppedReadings(t *testing.T) {
	s, c, ws, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", map[string]any{"partitionWidth": "month"})
	now := time.Now().UTC()
	recs := addRecordsWith(c, ts.table.ID, []api.RecordInput{
		ts.reading(monthStart(4).Add(36*time.Hour), "a", 1), ts.reading(monthStart(3).Add(5*time.Hour), "a", 2),
		ts.reading(now.Add(-time.Hour), "a", 3)})
	old1, old2, kept := recs[0].ID, recs[1].ID, recs[2].ID
	ctx := context.Background()
	o := s.owner()
	var user uuid.UUID
	if err := o.QueryRow(ctx, `SELECT id FROM deskdb.users LIMIT 1`).Scan(&user); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uuid.UUID{old1, old2, kept} {
		for _, q := range []string{
			`INSERT INTO deskdb.record_comments (workspace_id, table_id, record_id, body) VALUES ($1, $2, $3, 'x')`,
			`INSERT INTO deskdb.record_history (workspace_id, table_id, record_id, action, source) VALUES ($1, $2, $3, 'update', 'api')`,
			`INSERT INTO deskdb.notifications (user_id, kind, workspace_id, table_id, record_id, title) VALUES ($4, 'comment', $1, $2, $3, 'x')`,
			`INSERT INTO deskdb.trash (workspace_id, kind, object_id, parent_id, label, snapshot, deleted_by) VALUES ($1, 'record', $3, $2, 'x', '{}', $4)`,
		} {
			args := []any{ws.ID, ts.table.ID, id}
			if strings.Contains(q, "$4") { // notifications and trash take the user
				args = append(args, user)
			}
			if _, err := o.Exec(ctx, q, args...); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
	}
	// A reading of another table with the same shape stays.
	other := createSeries(c, s, base.ID, "Other", nil)
	if _, err := o.Exec(ctx, `INSERT INTO deskdb.record_comments (workspace_id, table_id, record_id, body) VALUES ($1, $2, $3, 'x')`,
		ws.ID, other.table.ID, old1); err != nil {
		t.Fatal(err)
	}

	path := retentionURL(ts.table.ID, base.ID, "/retention")
	c.ok(http.MethodPut, path, map[string]any{"days": 30, "confirm": "Readings"}, nil)
	if _, err := s.app.Retention.RunAll(ctx); err != nil {
		t.Fatal(err)
	}
	left := func(table, col string, id uuid.UUID) int {
		return s.count(`SELECT count(*) FROM deskdb.`+table+` WHERE `+col+` = $1 AND `+map[string]string{
			"record_comments": "table_id", "record_history": "table_id", "notifications": "table_id", "trash": "parent_id"}[table]+` = $2`, id, ts.table.ID)
	}
	for _, x := range [][2]string{{"record_comments", "record_id"}, {"record_history", "record_id"}, {"notifications", "record_id"}, {"trash", "object_id"}} {
		if n := left(x[0], x[1], old1) + left(x[0], x[1], old2); n != 0 {
			t.Errorf("%s: %d rows of dropped readings are left", x[0], n)
		}
		if n := left(x[0], x[1], kept); n != 1 {
			t.Errorf("%s: %d rows of the kept reading, want 1", x[0], n)
		}
	}
	if n := s.count(`SELECT count(*) FROM deskdb.record_comments WHERE table_id = $1`, other.table.ID); n != 1 {
		t.Errorf("another table lost its comment: %d", n)
	}
	var details []byte
	if err := s.pool.QueryRow(ctx, `SELECT details FROM deskdb.audit_events WHERE action = $1 AND object_id = $2`,
		string(audit.TableRetentionDropped), ts.table.ID.String()).Scan(&details); err != nil {
		t.Fatal(err)
	}
	var d struct{ Comments, History, Notifications, Trash int64 }
	_ = json.Unmarshal(details, &d)
	if d.Comments != 2 || d.History != 2 || d.Notifications != 2 || d.Trash != 2 {
		t.Fatalf("the event does not count them: %s", details)
	}
}

// A table the size class calls large is not duplicated with its records
// (the copy would hold every id in memory); without records it is.
func TestDuplicateWithRecordsIsRefusedOnALargeTable(t *testing.T) {
	h := newHealthBase(t)
	ctx := context.Background()
	h.fill(300)
	tbl, err := h.s.app.Tables.Load(ctx, h.table.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.s.app.Settings.Update(ctx, userID(h.s, adminEmail), map[string]any{tablehealth.KeyLargeRows: int64(300)}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(40 * time.Second)
	for h.svc().SizeClass(ctx, tbl) != tablehealth.Large {
		if time.Now().After(deadline) {
			t.Fatal("the table never became large")
		}
		time.Sleep(time.Second)
	}
	dup := url("tables", h.table.ID.String(), "duplicate")
	tablesBefore := h.s.count(`SELECT count(*) FROM deskdb.tables WHERE base_id = $1 AND deleted_at IS NULL`, h.base.ID)
	h.ada.send(http.MethodPost, dup, map[string]any{"includeRecords": true}).refused(http.StatusUnprocessableEntity, "too large to duplicate")
	if n := h.s.count(`SELECT count(*) FROM deskdb.tables WHERE base_id = $1 AND deleted_at IS NULL`, h.base.ID); n != tablesBefore {
		t.Fatalf("%d tables after the refusal", n)
	}
	h.ada.ok(http.MethodPost, dup, map[string]any{"includeRecords": false}, nil)
}

// A word that most records hold is found through the order of the ids, not a
// scan of the index: the pages are complete, in order, and the same as the
// plain search of the same word.
func TestFullTextCommonWordPages(t *testing.T) {
	f := newFTFixture(t, ftWordsRows)
	f.index(f.textFields()...)
	seen := map[uuid.UUID]bool{}
	var cursor string
	pages := 0
	for {
		var page api.RecordsPage
		f.admin.ok(http.MethodPost, url("tables", f.table.ID.String(), "records", "query"),
			api.RecordsQuery{Search: "gardening", Limit: 500, Cursor: cursor}, &page)
		if page.Matching != "words" {
			t.Fatalf("matching = %q", page.Matching)
		}
		for _, r := range page.Records {
			if seen[r.ID] {
				t.Fatalf("record %s on two pages", r.ID)
			}
			seen[r.ID] = true
		}
		pages++
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	if len(seen) != ftWordsRows || pages != ftWordsRows/500 {
		t.Fatalf("%d records on %d pages, want %d on %d", len(seen), pages, ftWordsRows, ftWordsRows/500)
	}
}

// A table with a field searched by meaning has a side table of vectors in the
// base's schema. SQL access lists one view per table and reaches neither the
// side table nor the physical table (review S11: the fixture of the shapes
// test had no embedding field, so the claim was never checked).
func TestSQLViewsHideTheSideTablesOfMeaningSearch(t *testing.T) {
	s := startSQL(t)
	e := newEmbFixtureOn(t, s)
	e.enable(e.notes.ID)
	e.addNotes("The pump rattles when it starts", "Invoice is overdue")
	e.settle()
	enableMCP(e.admin)
	setSQLAccess(e.admin, e.base.ID.String(), true).wantStatus(http.StatusOK)
	f := &sqlFixture{s: s, ada: e.admin, ws: e.ws, base: e.base,
		agent: mcpClient{t: t, s: s, token: createToken(e.admin, "agent", accessRead, e.ws.ID).Secret}}

	part := sqlPart(t, f.agent, f.base.ID.String())
	var listed []string
	for _, v := range part["views"].([]any) {
		listed = append(listed, fmt.Sprint(v.(map[string]any)["view"]))
	}
	if len(listed) != 2 || !slices.Contains(listed, "Tickets") || !slices.Contains(listed, "Table 1") {
		t.Fatalf("the views are %v, want one per table", listed)
	}
	side := e.side(e.notes.ID)
	schema, physical := f.s.physical(e.table.ID)
	for _, q := range []string{
		fmt.Sprintf(`SELECT * FROM %q.%q`, schema, side),
		fmt.Sprintf(`SELECT * FROM %q`, side),
		fmt.Sprintf(`SELECT * FROM %q.%q`, schema, physical),
	} {
		f.refused(t, q)
	}
	if n := f.count(t, `SELECT "Description" FROM "Tickets"`); n != 2 {
		t.Fatalf("the table reads %d rows through its view", n)
	}
}

// Cancel through the API at the start of each phase before the swap (review
// S11: only the copy was tested): the table is writable and unchanged, and
// nothing of the new table is left.
func TestConvertCancelAtEachPhase(t *testing.T) {
	f := newConvFixture(t)
	f.bulk(3_000)
	ctx := context.Background()
	svc := f.s.app.Convert
	t.Cleanup(func() { svc.SetTestHooks(nil, nil) })
	for _, phase := range []string{"snapshot", "block", "copy", "verify"} {
		t.Run(phase, func(t *testing.T) {
			once := atomic.Bool{}
			svc.SetTestHooks(func(p string) error {
				if p == phase && once.CompareAndSwap(false, true) {
					f.ada.ok(http.MethodPost, url("tables", f.table.ID.String(), "convert", "cancel"), nil, nil)
				}
				return nil
			}, nil)
			c, err := svc.StartWithoutJob(ctx, f.actor(), f.table.ID, convert.ConversionStart{TypedName: f.table.Name})
			if err != nil {
				t.Fatal(err)
			}
			_ = svc.Run(ctx, c.ID)
			if !once.Load() {
				t.Fatalf("the phase %s was never reached", phase)
			}
			end := f.wait()
			if end.Phase != convert.PhaseCancelled {
				t.Fatalf("cancelled at %s: %+v", phase, end)
			}
			tbl := f.loadTable()
			if tbl.IsTimeSeries() || tbl.WriteBlock != nil || tbl.PhysicalName != f.physical {
				t.Fatalf("the table changed: %+v", tbl)
			}
			if f.s.count(`SELECT count(*) FROM pg_class WHERE relnamespace = to_regnamespace($1) AND obj_description(oid, 'pg_class') LIKE 'deskdb conversion%'`, f.schema) != 0 {
				t.Fatal("the new table or the mapping is left")
			}
			addRecordsWith(f.ada, f.table.ID, []api.RecordInput{f.record("writable after "+phase, time.Now())})
		})
	}
}
