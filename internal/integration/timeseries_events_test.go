package integration

// M7-D07: what a time series tells others, and what it keeps of its writes.

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/backupops"
	"github.com/Delogon/deskdb/internal/snapshots"
	"github.com/Delogon/deskdb/internal/timeseries"
	"github.com/Delogon/deskdb/internal/webhooks"
)

func TestTimeSeriesEventsAreOnePerBatch(t *testing.T) {
	s := startWebhooks(t)
	c, ws := s.admin()
	base := createBase(c, ws.ID, "Sensors")
	ts := createSeries(c, s, base.ID, "Readings", nil)
	rc := newReceiver(t)
	hook := createWebhook(c, base.ID, api.WebhookCreate{
		Name: "Sink", URL: rc.srv.URL + "/hook", Events: []string{webhooks.EventRecordCreated},
	})

	// A batch of readings is one bulk delivery; a single reading is one
	// delivery that names it.
	now := time.Now().UTC()
	batch := make([]api.RecordInput, 0, 50)
	for i := range 50 {
		batch = append(batch, ts.reading(now.Add(-time.Duration(i)*time.Minute), "a", float64(i)))
	}
	addRecordsWith(c, ts.table.ID, batch)
	waitFor(t, s, 0, "the batch delivery", func() bool { return len(rc.all()) >= 1 })
	one := addRecordsWith(c, ts.table.ID, []api.RecordInput{ts.reading(now.Add(time.Second), "b", 1)})[0]
	waitFor(t, s, 0, "the single delivery", func() bool { return len(rc.all()) >= 2 })
	time.Sleep(300 * time.Millisecond)

	got := rc.all()
	if len(got) != 2 {
		t.Fatalf("%d deliveries, want 2", len(got))
	}
	if got[0].event() != webhooks.EventRecordCreated || got[0].doc["bulk"] != true {
		t.Fatalf("batch delivery: %s", got[0].body)
	}
	rec, _ := got[1].doc["record"].(map[string]any)
	if got[1].doc["bulk"] == true || rec == nil || rec["id"] != one.ID.String() {
		t.Fatalf("single delivery: %s", got[1].body)
	}
	if n := len(deliveries(c, hook.Webhook.ID)); n != 2 {
		t.Fatalf("%d deliveries logged", n)
	}

	// History is off: no record history and no change of the writes.
	if n := s.count(`SELECT count(*) FROM deskdb.record_history WHERE table_id = $1`, ts.table.ID); n != 0 {
		t.Fatalf("%d history rows on a table without history", n)
	}
	var page api.RecordHistoryPage
	c.ok(http.MethodGet, apiPrefix+"/tables/"+ts.table.ID.String()+"/records/"+one.ID.String()+"/history", nil, &page)
	if len(page.Entries) != 0 {
		t.Fatalf("history %+v", page.Entries)
	}
}

func TestTimeSeriesMCPWritesKeepHistory(t *testing.T) {
	f := newMCPWriteFixture(t)
	ctx := context.Background()
	ts := createSeries(f.ada, f.s, f.base.ID, "Readings", nil)
	at := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)

	created := data(f.rw.call("deskdb_create_records", map[string]any{
		"base": "CRM", "table": "Readings",
		"records": []any{
			map[string]any{"At": at, "Device": "a", "Value": 1.5},
			map[string]any{"At": at, "Device": "b", "Value": 2.5},
		},
	}))
	ids := strs(created["createdIds"])
	change, _ := created["changeId"].(string)
	if len(ids) != 2 || change == "" {
		t.Fatalf("create answer: %v", created)
	}
	var source string
	if err := f.s.pool.QueryRow(ctx, `SELECT source FROM deskdb.record_history WHERE record_id = $1`, ids[0]).Scan(&source); err != nil || source != "mcp" {
		t.Fatalf("history of an MCP write: %q %v", source, err)
	}

	// The agent can take the write back.
	undone := data(f.rw.call("deskdb_undo", map[string]any{"change_id": change}))
	if undone["undone"] != float64(2) || undone["state"] != "done" {
		t.Fatalf("undo: %v", undone)
	}
	if n := f.s.count(`SELECT count(*) FROM ` + quoteIdent(ts.schema) + `.` + quoteIdent(ts.physical)); n != 0 {
		t.Fatalf("%d readings left after the undo", n)
	}
}

func TestTimeSeriesImportAndExport(t *testing.T) {
	s, c, _, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", nil)
	importURL := url("tables", ts.table.ID.String(), "import")
	plan, _ := json.Marshal(api.ImportPlan{
		Mode: "append", HasHeader: true,
		Columns: []api.ImportColumnMap{
			{Index: 0, Action: "map", FieldID: &ts.time.ID},
			{Index: 1, Action: "map", FieldID: &ts.device.ID},
			{Index: 2, Action: "map", FieldID: &ts.value.ID},
		},
	})

	// A row without a time is refused with its line; nothing is written.
	bad := "At,Device,Value\n2026-01-05T10:00:00Z,a,1\n,b,2\n"
	var refused api.ImportResult
	r := sendMultipart(c, importURL, map[string]string{"text": bad, "plan": string(plan)}, "", "", nil)
	r.wantStatus(http.StatusOK)
	r.into(&refused)
	if refused.Applied || len(refused.Errors) != 1 || refused.Errors[0].Row != 3 { // the line, counting the header
		t.Fatalf("import of a row without a time: %+v", refused)
	}

	// Readings over three months, two outside the premade partitions.
	good := "At,Device,Value\n2024-03-05T10:00:00Z,a,1\n2024-04-05T10:00:00.123Z,a,2\n2024-05-05T10:00:00Z,b,3\n"
	var imported api.ImportResult
	r = sendMultipart(c, importURL, map[string]string{"text": good, "plan": string(plan)}, "", "", nil)
	r.wantStatus(http.StatusOK)
	r.into(&imported)
	if !imported.Applied || imported.Created != 3 {
		t.Fatalf("import: %+v", imported)
	}
	var page api.RecordsPage
	c.ok(http.MethodPost, url("tables", ts.table.ID.String(), "records", "query"), api.RecordsQuery{}, &page)
	if len(page.Records) != 3 || !timeseries.TimeOf(page.Records[0].ID).Equal(time.Date(2024, 5, 5, 10, 0, 0, 0, time.UTC)) ||
		!timeseries.TimeOf(page.Records[1].ID).Equal(time.Date(2024, 4, 5, 10, 0, 0, 123e6, time.UTC)) {
		t.Fatalf("imported readings, newest first: %+v", page.Records)
	}

	// The export has every reading, newest first.
	csv := c.send(http.MethodPost, url("tables", ts.table.ID.String(), "export"), api.ExportRequest{Format: "csv"})
	csv.wantStatus(http.StatusOK)
	body := string(csv.body)
	may, april := strings.Index(body, "2024-05-05"), strings.Index(body, "2024-04-05")
	if may < 0 || april < 0 || may > april || !strings.Contains(body, "2024-03-05") {
		t.Fatalf("export:\n%s", body)
	}
}

// A snapshot of a base with a time series, its restore and a fork from it:
// the readings come back in their partitions, and the fork's table is a time
// series that takes new readings in months it has no partition for.
func TestTimeSeriesSnapshotsAndForks(t *testing.T) {
	in := buildSnapInstance(t)
	c, s := in.admin, in.s
	ts := createSeries(c, s, in.base.ID, "Readings", nil)
	stored := ts.threeMonths(c)
	sn := in.take("with readings")

	deleteRecords(c, ts.table.ID, stored[0].ID)
	var run snapshots.SnapshotRun
	c.ok(http.MethodPost, url("snapshots", sn.ID.String(), "restore"), nil, &run)
	if r := waitSnapRun(t, c, run.ID); r.State != "done" {
		t.Fatalf("restore: %s", r.Error)
	}
	if page := query(c, ts.table.ID, api.RecordsQuery{}); len(page.Records) != 3 || page.Records[2].ID != stored[0].ID {
		t.Fatalf("readings after the restore: %+v", page.Records)
	}
	if n := s.count(`SELECT count(*) FROM pg_inherits WHERE inhparent = to_regclass($1)`, quoteIdent(ts.schema)+"."+quoteIdent(ts.physical)); n < 3 {
		t.Fatalf("%d partitions after the restore", n)
	}

	c.ok(http.MethodPost, url("snapshots", sn.ID.String(), "fork"), map[string]any{"name": "Forked"}, &run)
	r := waitSnapRun(t, c, run.ID)
	if r.State != "done" || r.ResultBaseID == nil {
		t.Fatalf("fork: %+v", r)
	}
	var forked api.Table
	for _, sum := range listTables(c, *r.ResultBaseID) {
		if sum.Name == "Readings" {
			forked = getTable(c, sum.ID)
		}
	}
	if forked.Storage.Kind != "time_series" || len(query(c, forked.ID, api.RecordsQuery{}).Records) != 3 {
		t.Fatalf("forked table %+v", forked.Storage)
	}
	at := fieldNamed(c, forked, "At")
	old := time.Now().UTC().AddDate(-3, 0, 0)
	got := addRecordsWith(c, forked.ID, []api.RecordInput{{Values: map[string]any{at.ID.String(): old.Format(time.RFC3339)}}})
	if !timeseries.TimeOf(got[0].ID).Equal(old.Truncate(time.Second)) {
		t.Fatalf("a reading in the fork has the id time %s", timeseries.TimeOf(got[0].ID))
	}
}

// An instance backup with readings in three partitions restores into an empty
// database; the restored instance reads them and writes new ones, and the
// restore drill passes.
func TestTimeSeriesBackupRestoreAndDrill(t *testing.T) {
	in := buildBackupInstance(t)
	ctx := context.Background()
	ts := createSeries(in.admin, in.s, in.base.ID, "Readings", nil)
	stored := ts.threeMonths(in.admin)

	path, _ := writeArchive(t, in.s.engine(in.dataDir), backup.Instance())
	target := restoreTarget(t, "ts")
	eng := &backup.Engine{Pool: target, Tools: toolsFor(target), DataDir: t.TempDir()}
	if _, err := eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{}); err != nil {
		t.Fatalf("restore: %v", err)
	}
	s2 := startOn(t, target, t.TempDir())
	c2 := s2.signIn(adminEmail)
	restored := getTable(c2, ts.table.ID)
	if restored.Storage.Kind != "time_series" || restored.Storage.TimeFieldID == nil || *restored.Storage.TimeFieldID != ts.time.ID {
		t.Fatalf("restored storage %+v", restored.Storage)
	}
	page := query(c2, ts.table.ID, api.RecordsQuery{})
	if len(page.Records) != 3 || page.Records[0].ID != stored[2].ID {
		t.Fatalf("restored readings %+v", page.Records)
	}
	addRecordsWith(c2, ts.table.ID, []api.RecordInput{ts.reading(time.Now().AddDate(-4, 0, 0), "z", 1)})

	s3 := startOn(t, in.s.pool, in.dataDir)
	ada := s3.signIn(adminEmail)
	scratchTemplate(s3)
	run := backupAndWait(t, s3, ada)
	d, err := s3.app.Backups.RunDrill(ctx)
	if err != nil || d.Status != backupops.DrillSucceeded || d.Archive != run.Name {
		t.Fatalf("drill: %+v %v", d, err)
	}
}

// A form, comments with attachments, and the table's trash on a time series.
func TestTimeSeriesFormsCommentsAndTrash(t *testing.T) {
	s, c, ws, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", nil)

	// A form without the time stores a reading of now.
	var form api.View
	c.ok(http.MethodPost, url("tables", ts.table.ID.String(), "views"), map[string]any{"name": "Log", "kind": "form", "personal": true}, &form)
	c.ok(http.MethodPatch, url("views", form.ID.String()), map[string]any{"config": map[string]any{"form": map[string]any{
		"fields": []any{map[string]any{"fieldId": ts.device.ID}, map[string]any{"fieldId": ts.value.ID}},
	}}}, nil)
	var submitted []api.Record
	c.ok(http.MethodPost, url("tables", ts.table.ID.String(), "records"), api.RecordsCreate{
		FormViewID: &form.ID, Records: []api.RecordInput{{Values: map[string]any{ts.device.ID.String(): "f", ts.value.ID.String(): 7}}},
	}, &submitted)
	if len(submitted) != 1 || time.Since(timeseries.TimeOf(submitted[0].ID)) > time.Minute {
		t.Fatalf("form reading %+v", submitted)
	}

	// Comments and their attachments work on a reading.
	var comment api.Comment
	c.ok(http.MethodPost, url("tables", ts.table.ID.String(), "records", submitted[0].ID.String(), "comments"),
		api.CommentInput{Body: "<p>Spike</p>"}, &comment)
	uploadAttachment(c, url("comments", comment.ID.String(), "attachments"), "trace.txt", []byte("trace")).wantStatus(http.StatusCreated)

	// The table goes to the trash and comes back with its readings and its
	// partitions; purged, its parent and partitions are gone.
	trashTable(c, ts.table.ID).wantStatus(http.StatusNoContent)
	restore(c, trashItem(c, ws.ID, "table", ts.table.ID)).wantStatus(http.StatusOK)
	if len(query(c, ts.table.ID, api.RecordsQuery{}).Records) != 1 {
		t.Fatal("the restored table lost its reading")
	}
	addRecordsWith(c, ts.table.ID, []api.RecordInput{ts.reading(time.Now().AddDate(-5, 0, 0), "old", 1)})
	trashTable(c, ts.table.ID).wantStatus(http.StatusNoContent)
	purge(c, trashItem(c, ws.ID, "table", ts.table.ID)).wantStatus(http.StatusNoContent)
	if n := s.count(`SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relname LIKE $2`, ts.schema, ts.physical+"%"); n != 0 {
		t.Fatalf("%d relations of the purged table are left", n)
	}
}
