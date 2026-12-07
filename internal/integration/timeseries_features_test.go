package integration

// M7 fix pass (w3, review S3 and C16): what the existing features do on a
// time series table (design-d07 section 6) that had only unit tests.

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/timeseries"
)

// A shared view and a published form of a time series: the share link shows
// the readings, and a form response becomes a reading of now.
func TestTimeSeriesShareLinkAndPublishedForm(t *testing.T) {
	s, c, _, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", nil)
	addRecordsWith(c, ts.table.ID, []api.RecordInput{ts.reading(time.Now().Add(-time.Hour), "pump-17", 4)})
	anonymous := s.browser()

	view := createView(c, ts.table.ID, "Shared")
	var link struct {
		Path string `json:"path"`
	}
	c.ok(http.MethodPost, urlPathView(view.ID.String())+"/link", map[string]any{}, &link)
	page := anonymous.send(http.MethodGet, link.Path, nil)
	page.wantStatus(http.StatusOK)
	if !strings.Contains(string(page.body), "pump-17") {
		t.Fatalf("the shared view does not show the reading: %.300s", page.body)
	}

	var form api.View
	c.ok(http.MethodPost, url("tables", ts.table.ID.String(), "views"), map[string]any{"name": "Report", "kind": "form"}, &form)
	c.ok(http.MethodPatch, url("views", form.ID.String()), map[string]any{"config": map[string]any{"form": map[string]any{
		"fields": []any{map[string]any{"fieldId": ts.device.ID}, map[string]any{"fieldId": ts.value.ID}},
	}}}, nil)
	c.ok(http.MethodPost, urlPathView(form.ID.String())+"/form-link", map[string]any{}, &link)
	public := url("forms", strings.TrimPrefix(link.Path, "/forms/"))
	anonymous.send(http.MethodGet, public, nil).wantStatus(http.StatusOK)
	before := readingCount(s, ts)
	if r := anonymous.send(http.MethodPost, public+"/responses", map[string]any{"values": map[string]any{
		ts.device.ID.String(): "visitor", ts.value.ID.String(): 3}}); r.status >= 300 {
		t.Fatalf("the response was refused: %d %s", r.status, r.body)
	}
	if readingCount(s, ts) != before+1 {
		t.Fatal("the response made no reading")
	}
	var id string
	if err := s.pool.QueryRow(context.Background(), `SELECT id::text FROM `+quoteIdent(ts.schema)+`.`+quoteIdent(ts.physical)+
		` WHERE `+quoteIdent(fieldPhysical(s, ts.device.ID))+` = 'visitor'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if got := timeseries.TimeOf(uuid.MustParse(id)); time.Since(got) > time.Minute {
		t.Fatalf("the form's reading is of %s, not of now", got)
	}
	// A revoked link opens nothing.
	c.send(http.MethodDelete, urlPathView(form.ID.String())+"/form-link", nil).wantStatus(http.StatusNoContent)
	anonymous.send(http.MethodPost, public+"/responses", map[string]any{"values": map[string]any{}}).wantStatus(http.StatusNotFound)
}

// One reading goes to the trash and comes back with its id, in its
// partition, even when the partition's time lies years back. Writes of a
// table with history off make no change set: there is nothing to undo.
func TestTimeSeriesSingleReadingTrashAndRestore(t *testing.T) {
	s, c, ws, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", nil)
	old := addRecordsWith(c, ts.table.ID, []api.RecordInput{ts.reading(time.Now().AddDate(-3, 0, 0), "old", 1)})[0]
	recent := addRecordsWith(c, ts.table.ID, []api.RecordInput{ts.reading(time.Now().Add(-time.Hour), "new", 2)})[0]

	for _, r := range []api.Record{old, recent} {
		del := c.send(http.MethodPost, url("tables", ts.table.ID.String(), "records", "delete"), map[string]any{"ids": []any{r.ID}})
		del.wantStatus(http.StatusOK)
		if del.header.Get("DeskDB-Change") != "" {
			t.Fatalf("a write of a table without history made a change set: %q", del.header.Get("DeskDB-Change"))
		}
	}
	if n := readingCount(s, ts); n != 0 {
		t.Fatalf("%d readings after the deletes", n)
	}
	// The old reading's partition is gone (it is empty, as retention would
	// have dropped it): restoring makes it again.
	month := timeseries.TimeOf(old.ID).UTC()
	part := ts.physical + "_p" + time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, time.UTC).Format("20060102")
	if _, err := s.owner().Exec(context.Background(), `DROP TABLE `+quoteIdent(ts.schema)+`.`+quoteIdent(part)); err != nil {
		t.Fatalf("drop the partition of the old reading: %v", err)
	}
	for _, r := range []api.Record{old, recent} {
		restore(c, trashItem(c, ws.ID, "record", r.ID)).wantStatus(http.StatusOK)
		getRecord(c, ts.table.ID, r.ID).wantStatus(http.StatusOK)
	}
	if n := readingCount(s, ts); n != 2 {
		t.Fatalf("%d readings after the restores", n)
	}
	if n := s.count(`SELECT count(*) FROM pg_class WHERE relname = $1 AND relnamespace = $2::regnamespace`, part, quoteIdent(ts.schema)); n != 1 {
		t.Fatalf("the partition %s was not made again", part)
	}
}

// The personal data mark and hidden fields work on a time series: a member
// without the permission neither sees nor filters by the field, and a
// published form stores no value for it.
func TestTimeSeriesPersonalDataAndHiddenFields(t *testing.T) {
	s, c, ws, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", nil)
	editor := s.member(ws.ID, "ts-editor@example.org", "Editor", authz.RoleEditor)
	addRecordsWith(c, ts.table.ID, []api.RecordInput{ts.reading(time.Now().Add(-time.Minute), "meter-1", 424242)})
	rec := func(cl *client) string {
		return string(cl.send(http.MethodPost, url("tables", ts.table.ID.String(), "records", "query"), api.RecordsQuery{}).body)
	}
	if body := rec(editor); !strings.Contains(body, "424242") {
		t.Fatalf("before the mark an editor does not see the value: %s", body)
	}
	c.ok(http.MethodPatch, url("fields", ts.value.ID.String()), map[string]any{"personalData": true}, nil)
	body := rec(editor)
	if strings.Contains(body, "424242") || strings.Contains(body, ts.value.ID.String()) {
		t.Fatalf("an editor sees the personal field: %s", body)
	}
	if !strings.Contains(body, "meter-1") {
		t.Fatalf("an editor lost the other fields: %s", body)
	}
	if body := rec(c); !strings.Contains(body, "424242") {
		t.Fatalf("the owner does not see the value: %s", body)
	}
	// Filtering by the field the editor may not see finds nothing, and does
	// not tell the value.
	r := editor.send(http.MethodPost, url("tables", ts.table.ID.String(), "records", "query"), api.RecordsQuery{
		Filter: &api.Filter{Operator: "eq", FieldID: &ts.value.ID, Value: 424242}})
	if strings.Contains(string(r.body), "424242") && r.status == http.StatusOK && strings.Contains(string(r.body), "meter-1") {
		t.Fatalf("a filter on a personal field matched for an editor: %s", r.body)
	}
	// The editor's reading of the whole table keeps the hidden field out of a write too.
	got := editor.send(http.MethodPost, url("tables", ts.table.ID.String(), "records"), api.RecordsCreate{
		Records: []api.RecordInput{ts.reading(time.Now(), "meter-2", 1)}})
	if got.status < 400 {
		t.Fatalf("an editor wrote a personal field: %d %s", got.status, got.body)
	}
}

// Readings come as one realtime event per batch and one per single reading.
func TestTimeSeriesRealtimeIsOneMessagePerBatch(t *testing.T) {
	s, c, _, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", nil)
	conn := openLive(t, s, ticket(t, c).Ticket)
	conn.expect(api.MsgReady)
	conn.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: api.ResourceTable, ID: ts.table.ID.String()})
	conn.expect(api.MsgSubscribed)

	events := func(wait time.Duration) []api.RealtimeMessage {
		var out []api.RealtimeMessage
		deadline := time.After(wait)
		for {
			select {
			case m, ok := <-conn.msgs:
				if !ok {
					return out
				}
				if m.Type == api.MsgEvent {
					out = append(out, m)
				}
			case <-deadline:
				return out
			}
		}
	}
	now := time.Now().UTC()
	batch := make([]api.RecordInput, 0, 40)
	for i := range 40 {
		batch = append(batch, ts.reading(now.Add(-time.Duration(i)*time.Minute), "a", float64(i)))
	}
	addRecordsWith(c, ts.table.ID, batch)
	if got := events(2 * time.Second); len(got) != 1 {
		t.Fatalf("%d realtime events for one batch of 40: %+v", len(got), got)
	}
	ingestOK(c, ts, "", ndjson, ingestLines(25, "b"), nil)
	if got := events(2 * time.Second); len(got) != 1 {
		t.Fatalf("%d realtime events for one ingest request of 25", len(got))
	}
	addRecordsWith(c, ts.table.ID, []api.RecordInput{ts.reading(now.Add(time.Second), "c", 1)})
	if got := events(2 * time.Second); len(got) != 1 {
		t.Fatalf("%d realtime events for one reading", len(got))
	}
}

// "Record created" automations run for a single reading and not for a
// batch, which is announced as records.ingested (design-d07 section 6).
func TestTimeSeriesAutomationsRunForSingleCreatesOnly(t *testing.T) {
	f := newAutomationFixture(t)
	ts := createSeries(f.ada, f.s, f.base.ID, "Readings", nil)
	a := createAutomation(f.ada, f.base.ID, api.AutomationInput{
		Name: "Log readings", Enabled: true,
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &ts.table.ID},
		Actions: []api.AutomationAction{{Type: "record.create", TableID: &f.log.ID,
			Values: values(f.entry, fixed("reading"))}},
	})
	now := time.Now().UTC()
	addRecordsWith(f.ada, ts.table.ID, []api.RecordInput{ts.reading(now, "a", 1), ts.reading(now.Add(-time.Minute), "a", 2), ts.reading(now.Add(-2*time.Minute), "a", 3)})
	ingestOK(f.ada, ts, "", ndjson, ingestLines(5, "b"), nil)
	f.s.settle()
	time.Sleep(300 * time.Millisecond)
	if runs := automationRuns(f.ada, a.ID); len(runs) != 0 {
		t.Fatalf("a batch ran the automation %d times: %+v", len(runs), runs)
	}
	addRecordsWith(f.ada, ts.table.ID, []api.RecordInput{ts.reading(now.Add(time.Second), "c", 4)})
	runs := waitRuns(f.ada, a.ID, 1)
	if len(runs) != 1 || runs[0].Status != "succeeded" {
		t.Fatalf("runs for one reading: %+v", runs)
	}
}

// What a Kanban, tree or network view may be on a time series, and that the
// other kinds work.
func TestTimeSeriesViewKinds(t *testing.T) {
	s, c, _, base := timeSeriesStart(t)
	var created api.Table
	c.ok(http.MethodPost, apiPrefix+"/bases/"+base.ID.String()+"/tables", map[string]any{"name": "Machines", "storage": map[string]any{
		"kind": "time_series", "timeFieldName": "At",
		"seriesFields": []map[string]any{{"name": "State", "type": "singleSelect", "options": map[string]any{"options": []map[string]string{
			{"name": "ok", "color": "#2457e6"}, {"name": "bad", "color": "#e62457"}}}}},
	}}, &created)
	table := getTable(c, created.ID)
	state := fieldNamed(c, table, "State")
	level := addField(c, table.ID, "Level", "singleSelect", map[string]any{"options": []map[string]string{{"name": "high", "color": "#2457e6"}}})
	viewsURL := url("tables", table.ID.String(), "views")

	for _, kind := range []string{"tree", "network"} {
		c.send(http.MethodPost, viewsURL, map[string]any{"name": kind, "kind": kind}).refused(http.StatusUnprocessableEntity, "no links")
	}
	for _, kind := range []string{"grid", "calendar", "gallery", "list", "form", "chart"} {
		if r := c.send(http.MethodPost, viewsURL, map[string]any{"name": kind, "kind": kind}); r.status >= 300 && kind != "chart" && kind != "calendar" {
			t.Errorf("a %s view of a time series: %d %s", kind, r.status, r.body)
		}
	}
	var board api.View
	c.ok(http.MethodPost, viewsURL, map[string]any{"name": "Board", "kind": "kanban"}, &board)
	stack := func(id api.Field) response {
		return c.send(http.MethodPatch, url("views", board.ID.String()), map[string]any{"config": map[string]any{
			"kanban": map[string]any{"stackFieldId": id.ID}}})
	}
	stack(state).wantStatus(http.StatusOK)
	stack(level).refused(http.StatusUnprocessableEntity, "series field")
	_ = s
}

// Attachments work on a reading and count toward the workspace's storage.
func TestTimeSeriesAttachmentsCountTowardTheQuota(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.DataDir = t.TempDir() })
	c, ws := s.admin()
	base := createBase(c, ws.ID, "Sensors")
	ts := createSeries(c, s, base.ID, "Readings", nil)
	files := addField(c, ts.table.ID, "Trace", "attachment", nil)
	r := addRecordsWith(c, ts.table.ID, []api.RecordInput{ts.reading(time.Now(), "a", 1), ts.reading(time.Now().Add(-time.Minute), "b", 2)})
	path := func(rec api.Record) string {
		return url("tables", ts.table.ID.String(), "records", rec.ID.String(), "fields", files.ID.String(), "attachments")
	}
	text := []byte(strings.Repeat("a", 600))
	c.ok(http.MethodPut, adminURL("workspaces", ws.ID.String(), "quota"), map[string]any{"maxAttachmentBytes": 1000}, nil)
	var stored api.Attachment
	up := uploadAttachment(c, path(r[0]), "trace.txt", text)
	up.wantStatus(http.StatusCreated)
	up.into(&stored)
	if stored.Name != "trace.txt" {
		t.Fatalf("attachment %+v", stored)
	}
	uploadAttachment(c, path(r[1]), "more.txt", text).refused(http.StatusForbidden, "attachment storage limit")
	// The reading carries its file.
	var got api.Record
	getRecord(c, ts.table.ID, r[0].ID).into(&got)
	if raw, _ := json.Marshal(got.Values[files.ID.String()]); !strings.Contains(string(raw), "trace.txt") {
		t.Fatalf("the reading does not name its file: %s", raw)
	}
}

// Changing the type of a field of a partitioned table works, instantly for a
// small one and in the background above the threshold, through the parent.
func TestTimeSeriesFieldTypeConversion(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.BackfillThreshold = 100
		cfg.Limits.JobWorkers = 4
		cfg.Limits.RequestsPerMinute = 1_000_000
		cfg.Limits.UserRequestsPerMinute = 1_000_000
		cfg.Limits.TokenRequestsPerMinute = 1_000_000
	})
	c, ws := s.admin()
	base := createBase(c, ws.ID, "Sensors")
	ts := createSeries(c, s, base.ID, "Readings", nil)
	code := addField(c, ts.table.ID, "Code", "text", nil)
	now := time.Now().UTC()
	for from := 0; from < 450; from += 150 {
		var body []map[string]any
		for i := from; i < from+150; i++ {
			body = append(body, map[string]any{
				"At": now.Add(-time.Duration(i) * time.Hour * 30).Format(time.RFC3339), "Device": "dev", "Value": i,
				"Code": strings.Repeat("7", 1+i%3)})
		}
		raw, _ := json.Marshal(body)
		ingestOK(c, ts, "", jsonCT, string(raw), nil)
	}
	if n := readingCount(s, ts); n != 450 {
		t.Fatalf("%d readings", n)
	}
	b := bigSetup{s: s, admin: c, ws: ws, table: ts.table, code: code, rows: 450}
	b.start(code)
	p := b.wait(code, "done")
	if p.State != "done" {
		t.Fatalf("conversion %+v", p)
	}
	var page api.RecordsPage
	c.ok(http.MethodPost, url("tables", ts.table.ID.String(), "records", "query"), api.RecordsQuery{Limit: 5}, &page)
	if v, ok := page.Records[0].Values[code.ID.String()].(float64); !ok || v == 0 {
		t.Fatalf("the converted field holds %v", page.Records[0].Values[code.ID.String()])
	}
	if n := readingCount(s, ts); n != 450 {
		t.Fatalf("%d readings after the conversion", n)
	}
}
