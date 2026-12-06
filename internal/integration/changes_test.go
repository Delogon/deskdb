package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Change sets, dry run and undo (M6-A02), driven through HTTP.

// changeFixture is a workspace with a base, a table of tasks with a priority
// and a link to people, and an owner.
type changeFixture struct {
	s      *server
	ada    *client
	ws     api.WorkspaceInfo
	base   api.Base
	table  api.Table
	name   api.Field
	prio   api.Field
	people api.Table
	owners api.Field
}

func newChangeFixture(t *testing.T) *changeFixture {
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.DataDir = t.TempDir()
		cfg.Outbound.AllowedNetworks = loopback
		cfg.Limits.RequestsPerMinute = 1_000_000
		cfg.Limits.UserRequestsPerMinute = 1_000_000
		cfg.Limits.TokenRequestsPerMinute = 1_000_000
	})
	ada, ws := s.admin()
	f := &changeFixture{s: s, ada: ada, ws: ws}
	f.base = createBase(ada, ws.ID, "Projects")
	f.table = createTable(ada, f.base.ID, "Tasks")
	f.people = createTable(ada, f.base.ID, "People")
	f.name = primary(ada, f.table)
	f.prio = addField(ada, f.table.ID, "Priority", "number", nil)
	f.owners = addField(ada, f.table.ID, "Owners", "link", linkBody(f.people.ID, "", ""))
	f.table = getTable(ada, f.table.ID)
	return f
}

func (f *changeFixture) recordsPath(suffix string) string {
	return url("tables", f.table.ID.String(), "records") + suffix
}

// changeOfResponse is the change a write answered with.
func changeOfResponse(t testing.TB, r response) uuid.UUID {
	t.Helper()
	id, err := uuid.Parse(r.header.Get("DeskDB-Change"))
	if err != nil {
		t.Fatalf("DeskDB-Change = %q (status %d): %s", r.header.Get("DeskDB-Change"), r.status, r.body)
	}
	return id
}

// create makes records named names and returns them with their change.
func (f *changeFixture) create(c *client, names ...string) ([]api.Record, uuid.UUID) {
	f.s.t.Helper()
	inputs := make([]api.RecordInput, len(names))
	for i, n := range names {
		inputs[i] = api.RecordInput{Values: map[string]any{f.name.ID.String(): n, f.prio.ID.String(): i + 1}}
	}
	r := c.send(http.MethodPost, f.recordsPath(""), api.RecordsCreate{Records: inputs})
	r.wantStatus(http.StatusCreated)
	var out []api.Record
	r.into(&out)
	return out, changeOfResponse(f.s.t, r)
}

// setPriority updates the priority of records and returns the change.
func (f *changeFixture) setPriority(c *client, value any, records ...api.Record) uuid.UUID {
	f.s.t.Helper()
	patches := make([]api.RecordPatch, len(records))
	for i, r := range records {
		patches[i] = api.RecordPatch{ID: r.ID, Values: map[string]any{f.prio.ID.String(): value}}
	}
	r := c.send(http.MethodPatch, f.recordsPath(""), api.RecordsUpdate{Records: patches})
	r.wantStatus(http.StatusOK)
	return changeOfResponse(f.s.t, r)
}

func (f *changeFixture) remove(c *client, records ...api.Record) uuid.UUID {
	f.s.t.Helper()
	ids := make([]uuid.UUID, len(records))
	for i, r := range records {
		ids[i] = r.ID
	}
	r := c.send(http.MethodPost, f.recordsPath("/delete"), map[string]any{"ids": ids})
	r.wantStatus(http.StatusOK)
	return changeOfResponse(f.s.t, r)
}

func readChange(c *client, id uuid.UUID) api.ChangeDetail {
	c.t.Helper()
	var d api.ChangeDetail
	c.ok(http.MethodGet, url("changes", id.String())+"?limit=200", nil, &d)
	return d
}

func undoPath(id uuid.UUID) string { return url("changes", id.String(), "undo") }

// undoOK undoes a change and returns the result.
func undoOK(c *client, id uuid.UUID, partial bool) api.UndoResult {
	c.t.Helper()
	var out api.UndoResult
	c.ok(http.MethodPost, undoPath(id), api.UndoRequest{Partial: partial}, &out)
	return out
}

// names lists the primary values of the records of the table, sorted.
func (f *changeFixture) live() map[string]api.Record {
	f.s.t.Helper()
	out := map[string]api.Record{}
	for _, r := range query(f.ada, f.table.ID, api.RecordsQuery{Limit: 500}).Records {
		out[r.Values[f.name.ID.String()].(string)] = r
	}
	return out
}

func (f *changeFixture) prioOf(name string) any {
	f.s.t.Helper()
	r, ok := f.live()[name]
	if !ok {
		f.s.t.Fatalf("there is no record %q", name)
	}
	return r.Values[f.prio.ID.String()]
}

func TestEveryWriteIsAChangeWithAHeader(t *testing.T) {
	f := newChangeFixture(t)
	records, created := f.create(f.ada, "A", "B", "C")
	updated := f.setPriority(f.ada, 9, records[0], records[1])
	deleted := f.remove(f.ada, records[2])
	ids := map[uuid.UUID]bool{created: true, updated: true, deleted: true}
	if len(ids) != 3 {
		t.Fatalf("changes %v %v %v are not three different ids", created, updated, deleted)
	}

	d := readChange(f.ada, created)
	if d.Change.Kind != "create" || d.Change.RecordCount != 3 || len(d.Diffs) != 3 || d.Change.Source != "web" {
		t.Fatalf("create change = %+v with %d diffs", d.Change, len(d.Diffs))
	}
	if d.Change.Actor == nil || d.Change.Actor.ID != f.ada.session().User.ID || d.Change.TokenID != nil {
		t.Fatalf("create change actor = %+v token %v", d.Change.Actor, d.Change.TokenID)
	}
	if d.Change.TableID != f.table.ID || d.Change.TableName != "Tasks" || d.Change.BaseID != f.base.ID {
		t.Fatalf("create change names %+v", d.Change)
	}
	if !d.Change.CanUndo {
		t.Fatalf("the author cannot undo: %q", d.Change.WhyNot)
	}
	if d := readChange(f.ada, updated); d.Change.Kind != "update" || d.Change.RecordCount != 2 {
		t.Fatalf("update change = %+v", d.Change)
	}
	if d := readChange(f.ada, deleted); d.Change.Kind != "delete" || d.Change.RecordCount != 1 {
		t.Fatalf("delete change = %+v", d.Change)
	}

	// The record's history names the change and its size.
	entries := recordHistory(f.ada, f.table.ID, records[0].ID)
	if len(entries) != 2 || entries[0].ChangeID == nil || *entries[0].ChangeID != updated || entries[0].ChangeRecords != 2 ||
		entries[1].ChangeID == nil || *entries[1].ChangeID != created || entries[1].ChangeRecords != 3 {
		t.Fatalf("history = %+v", entries)
	}

	// The list is newest first and "mine" is the caller's.
	var page api.ChangePage
	f.ada.ok(http.MethodGet, url("bases", f.base.ID.String(), "changes"), nil, &page)
	if len(page.Changes) != 3 || page.Changes[0].ID != deleted || page.Changes[2].ID != created {
		t.Fatalf("changes = %+v", page.Changes)
	}
	var mine api.ChangePage
	f.ada.ok(http.MethodGet, url("bases", f.base.ID.String(), "changes")+"?mine=true&limit=2", nil, &mine)
	if len(mine.Changes) != 2 || mine.NextCursor == "" {
		t.Fatalf("mine = %+v", mine)
	}
	var next api.ChangePage
	f.ada.ok(http.MethodGet, url("bases", f.base.ID.String(), "changes")+"?limit=2&cursor="+mine.NextCursor, nil, &next)
	if len(next.Changes) != 1 || next.Changes[0].ID != created {
		t.Fatalf("next page = %+v", next)
	}

	// The diffs are paged.
	var first api.ChangeDetail
	f.ada.ok(http.MethodGet, url("changes", created.String())+"?limit=2", nil, &first)
	if len(first.Diffs) != 2 || first.NextCursor == "" {
		t.Fatalf("first page of diffs = %+v", first)
	}
	var second api.ChangeDetail
	f.ada.ok(http.MethodGet, url("changes", created.String())+"?limit=2&cursor="+first.NextCursor, nil, &second)
	if len(second.Diffs) != 1 || second.NextCursor != "" {
		t.Fatalf("second page of diffs = %+v", second)
	}
	diff := first.Diffs[0]
	if diff.Action != "create" || diff.Label != "A" || diff.TableName != "Tasks" {
		t.Fatalf("diff = %+v", diff)
	}

	// A stranger finds nothing.
	stranger := f.s.stranger("stranger@example.org", "Stranger")
	stranger.send(http.MethodGet, url("changes", created.String()), nil).wantStatus(http.StatusNotFound)
	stranger.send(http.MethodGet, url("bases", f.base.ID.String(), "changes"), nil).wantStatus(http.StatusNotFound)
}

func TestHistoryRowsCarryTheTokenAndMCPIsASource(t *testing.T) {
	f := newChangeFixture(t)
	token := createToken(f.ada, "Agent", accessWrite, f.ws.ID)
	agent := f.s.withToken(token.Secret)
	records, id := f.create(agent, "Tokened")
	d := readChange(f.ada, id)
	if d.Change.TokenID == nil || d.Change.Source != "api" || d.Change.Actor == nil {
		t.Fatalf("change made with a token = %+v", d.Change)
	}
	var rowToken uuid.UUID
	if err := f.s.pool.QueryRow(context.Background(), `SELECT token_id FROM deskdb.record_history WHERE record_id = $1`, records[0].ID).Scan(&rowToken); err != nil {
		t.Fatal(err)
	}
	if rowToken != *d.Change.TokenID {
		t.Fatalf("history token %s, change token %s", rowToken, *d.Change.TokenID)
	}
	// The history check allows source mcp.
	if _, err := f.s.owner().Exec(context.Background(), `UPDATE deskdb.record_history SET source = 'mcp' WHERE record_id = $1`, records[0].ID); err != nil {
		t.Fatalf("source mcp is refused: %v", err)
	}
	entries := recordHistory(f.ada, f.table.ID, records[0].ID)
	if len(entries) != 1 || entries[0].Source != "mcp" {
		t.Fatalf("history = %+v", entries)
	}
}

// traces counts what a write leaves behind in the database, outside the
// tables of the records themselves.
func (f *changeFixture) traces() map[string]int {
	f.s.t.Helper()
	queries := map[string]string{
		"history":           `SELECT count(*) FROM deskdb.record_history`,
		"changes":           `SELECT count(*) FROM deskdb.changes`,
		"audit":             `SELECT count(*) FROM deskdb.audit_events`,
		"notifications":     `SELECT count(*) FROM deskdb.notifications`,
		"trash":             `SELECT count(*) FROM deskdb.trash`,
		"automation runs":   `SELECT count(*) FROM deskdb.automation_runs`,
		"automation jobs":   `SELECT count(*) FROM deskdb.jobs WHERE kind LIKE 'automations.%'`,
		"webhook events":    `SELECT count(*) FROM deskdb.webhook_events`,
		"webhook delivery":  `SELECT count(*) FROM deskdb.webhook_deliveries`,
		"records of tasks":  `SELECT count(*) FROM ` + f.s.qualified(f.table.ID),
		"records of people": `SELECT count(*) FROM ` + f.s.qualified(f.people.ID),
		"links":             `SELECT count(*) FROM deskdb.links`,
	}
	out := map[string]int{}
	for k, q := range queries {
		out[k] = f.s.count(q)
	}
	return out
}

func (s *server) qualified(tableID uuid.UUID) string {
	schema, table := s.physical(tableID)
	return `"` + schema + `"."` + table + `"`
}

// outboxQuiet waits until the relay has delivered everything in the outbox.
func (s *server) outboxQuiet() {
	s.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for s.count(`SELECT count(*) FROM deskdb.outbox`) > 0 {
		if time.Now().After(deadline) {
			s.t.Fatal("the outbox does not empty")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func sameTraces(t *testing.T, what string, before, after map[string]int) {
	t.Helper()
	for k, v := range before {
		if after[k] != v {
			t.Errorf("%s changed %s from %d to %d", what, k, v, after[k])
		}
	}
}

// TestDryRunLeavesNoTrace is the guarantee of the dry run: the same checks as
// the real request, an answer with the count and the diffs, and nothing
// written, nothing queued, nothing announced.
func TestDryRunLeavesNoTrace(t *testing.T) {
	f := newChangeFixture(t)
	rc := newReceiver(t)
	createWebhook(f.ada, f.base.ID, api.WebhookCreate{
		Name: "All", URL: rc.srv.URL, Events: []string{"record.created", "record.updated", "record.deleted"},
	})
	greet := createAutomation(f.ada, f.base.ID, api.AutomationInput{
		Name: "Greet", Enabled: true,
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &f.table.ID},
		Actions: []api.AutomationAction{{Type: "record.create", TableID: &f.people.ID, Values: values(
			primary(f.ada, f.people), ref("trigger.record.values."+f.name.ID.String()))}},
	})
	existing, _ := f.create(f.ada, "One", "Two", "Three")
	waitRuns(f.ada, greet.ID, 3)
	f.s.settle()
	f.s.outboxQuiet()
	time.Sleep(300 * time.Millisecond)
	delivered := len(rc.all())
	before := f.traces()

	// Create.
	var created api.DryRunResult
	inputs := []api.RecordInput{
		{Values: map[string]any{f.name.ID.String(): "Four", f.prio.ID.String(): 4}},
		{Values: map[string]any{f.name.ID.String(): "Five"}},
	}
	r := f.ada.send(http.MethodPost, f.recordsPath("?dryRun=true"), api.RecordsCreate{Records: inputs})
	r.wantStatus(http.StatusOK)
	r.into(&created)
	if r.header.Get("DeskDB-Change") != "" {
		t.Fatalf("a dry run names a change: %q", r.header.Get("DeskDB-Change"))
	}
	if created.WouldChange != 2 || len(created.Sample) != 2 || len(created.Problems) != 0 {
		t.Fatalf("dry run create = %+v", created)
	}
	if d := created.Sample[0]; d.Action != "create" || d.Label != "Four" || d.TableName != "Tasks" || len(d.Changes) != 2 {
		t.Fatalf("dry run create diff = %+v", d)
	}

	// Update, with a record that does not exist.
	var updated api.DryRunResult
	ghost := uuid.New()
	patches := []api.RecordPatch{
		{ID: existing[0].ID, Values: map[string]any{f.prio.ID.String(): 70}},
		{ID: existing[1].ID, Values: map[string]any{f.prio.ID.String(): 80}},
		{ID: ghost, Values: map[string]any{f.prio.ID.String(): 90}},
	}
	f.ada.ok(http.MethodPatch, f.recordsPath("?dryRun=true"), api.RecordsUpdate{Records: patches}, &updated)
	if updated.WouldChange != 2 || len(updated.Sample) != 2 || len(updated.Problems) != 1 || !contains(updated.Problems[0], ghost.String()) {
		t.Fatalf("dry run update = %+v", updated)
	}
	if d := updated.Sample[0]; d.Action != "update" || d.Label != "One" || len(d.Changes) != 1 ||
		d.Changes[0].FieldName != "Priority" || rawValue(d.Changes[0].New) != "70" || rawValue(d.Changes[0].Old) != "1" {
		t.Fatalf("dry run update diff = %+v", d)
	}

	// Delete.
	var deleted api.DryRunResult
	f.ada.ok(http.MethodPost, f.recordsPath("/delete?dryRun=true"), map[string]any{"ids": []uuid.UUID{existing[2].ID}}, &deleted)
	if deleted.WouldChange != 1 || len(deleted.Sample) != 1 || deleted.Sample[0].Action != "delete" || deleted.Sample[0].Label != "Three" {
		t.Fatalf("dry run delete = %+v", deleted)
	}

	f.s.settle()
	f.s.outboxQuiet()
	time.Sleep(300 * time.Millisecond)
	sameTraces(t, "dry runs", before, f.traces())
	if got := len(rc.all()); got != delivered {
		t.Fatalf("a webhook was called by a dry run: %d calls, had %d", got, delivered)
	}
	if got := f.live(); len(got) != 3 || f.prioOf("One") != float64(1) {
		t.Fatalf("records after dry runs = %v", got)
	}

	// The same requests for real change what the dry run said.
	_, createChange := f.create(f.ada, "Four", "Five")
	if d := readChange(f.ada, createChange); d.Change.RecordCount != created.WouldChange {
		t.Fatalf("the create changed %d records, the dry run said %d", d.Change.RecordCount, created.WouldChange)
	}
	r = f.ada.send(http.MethodPatch, f.recordsPath(""), api.RecordsUpdate{Records: patches[:2]})
	r.wantStatus(http.StatusOK)
	d := readChange(f.ada, changeOfResponse(t, r))
	if d.Change.RecordCount != updated.WouldChange || len(d.Diffs) != len(updated.Sample) {
		t.Fatalf("the update changed %d records with %d diffs, the dry run said %d and %d", d.Change.RecordCount, len(d.Diffs), updated.WouldChange, len(updated.Sample))
	}
	for i := range d.Diffs {
		if d.Diffs[i].RecordID != updated.Sample[i].RecordID || rawValue(d.Diffs[i].Changes[0].New) != rawValue(updated.Sample[i].Changes[0].New) {
			t.Fatalf("diff %d: real %+v, dry run %+v", i, d.Diffs[i], updated.Sample[i])
		}
	}
	r = f.ada.send(http.MethodPost, f.recordsPath("/delete"), map[string]any{"ids": []uuid.UUID{existing[2].ID}})
	r.wantStatus(http.StatusOK)
	if d := readChange(f.ada, changeOfResponse(t, r)); d.Change.RecordCount != deleted.WouldChange {
		t.Fatalf("the delete changed %d records, the dry run said %d", d.Change.RecordCount, deleted.WouldChange)
	}
	// What the dry runs would have set off, the real writes did: the guarantee
	// above is not an automation or a webhook that never fires.
	waitRuns(f.ada, greet.ID, 5)
	deadline := time.Now().Add(10 * time.Second)
	for len(rc.all()) <= delivered && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if len(rc.all()) <= delivered {
		t.Fatal("the real writes called no webhook")
	}
}

// TestDryRunChecksLikeTheRealRequest: the permission, validation and field
// rules of the real request apply, and a dry run caps its sample.
func TestDryRunChecksLikeTheRealRequest(t *testing.T) {
	f := newChangeFixture(t)
	viewer := f.s.member(f.ws.ID, "viewer@example.org", "Viewer", authz.RoleViewer)
	body := api.RecordsCreate{Records: []api.RecordInput{{Values: map[string]any{f.name.ID.String(): "Nope"}}}}
	viewer.send(http.MethodPost, f.recordsPath("?dryRun=true"), body).wantStatus(http.StatusForbidden)
	viewer.send(http.MethodPost, f.recordsPath("/delete?dryRun=true"), map[string]any{"ids": []uuid.UUID{uuid.New()}}).wantStatus(http.StatusForbidden)

	// A value the real request refuses is refused by the dry run.
	bad := api.RecordsCreate{Records: []api.RecordInput{{Values: map[string]any{f.prio.ID.String(): "not a number"}}}}
	f.ada.send(http.MethodPost, f.recordsPath("?dryRun=true"), bad).wantStatus(http.StatusUnprocessableEntity)
	f.ada.send(http.MethodPost, f.recordsPath(""), bad).wantStatus(http.StatusUnprocessableEntity)

	// 30 records: the answer counts them all and shows 20.
	names := make([]string, 30)
	inputs := make([]api.RecordInput, 30)
	for i := range names {
		inputs[i] = api.RecordInput{Values: map[string]any{f.name.ID.String(): "R" + string(rune('A'+i%26)) + string(rune('a'+i/26))}}
	}
	var out api.DryRunResult
	f.ada.ok(http.MethodPost, f.recordsPath("?dryRun=true"), api.RecordsCreate{Records: inputs}, &out)
	if out.WouldChange != 30 || len(out.Sample) != 20 {
		t.Fatalf("dry run of 30 = %d would change, %d samples", out.WouldChange, len(out.Sample))
	}
}

// refusedUndo undoes a change and returns the answer, which must be a 409 with
// the conflicts in it.
func conflictsOf(t *testing.T, r response) []api.UndoConflict {
	t.Helper()
	r.wantStatus(http.StatusConflict)
	var p struct {
		Conflicts []api.UndoConflict `json:"conflicts"`
	}
	r.into(&p)
	return p.Conflicts
}

func TestUndoRoundTrips(t *testing.T) {
	f := newChangeFixture(t)

	// Undo of a create moves the records to the trash; undoing the undo
	// brings them back.
	records, created := f.create(f.ada, "A", "B")
	res := undoOK(f.ada, created, false)
	if res.Undone != 2 || res.State != "done" || len(res.Conflicts) != 0 || res.ChangeID == nil {
		t.Fatalf("undo of a create = %+v", res)
	}
	if got := f.live(); len(got) != 0 {
		t.Fatalf("records after undoing the create: %v", got)
	}
	if n := f.s.count(`SELECT count(*) FROM deskdb.trash WHERE kind = 'record' AND parent_id = $1`, f.table.ID); n != 2 {
		t.Fatalf("%d records in the trash, want 2", n)
	}
	undo := readChange(f.ada, *res.ChangeID)
	if undo.Change.Kind != "undo" || undo.Change.UndoOf == nil || *undo.Change.UndoOf != created || undo.Change.RecordCount != 2 {
		t.Fatalf("the undo = %+v", undo.Change)
	}
	if orig := readChange(f.ada, created); orig.Change.UndoneBy == nil || *orig.Change.UndoneBy != *res.ChangeID || orig.Change.CanUndo {
		t.Fatalf("the original after the undo = %+v", orig.Change)
	}
	// It cannot be undone twice.
	f.ada.send(http.MethodPost, undoPath(created), api.UndoRequest{}).refused(http.StatusConflict, "already undone")
	// Undo of the undo redoes the create.
	redo := undoOK(f.ada, *res.ChangeID, false)
	if redo.Undone != 2 {
		t.Fatalf("redo = %+v", redo)
	}
	if got := f.live(); len(got) != 2 || f.prioOf("B") != float64(2) {
		t.Fatalf("records after the redo: %v", got)
	}
	if f.live()["A"].ID != records[0].ID {
		t.Fatal("the redone record has another id")
	}
	// ... and the create can be undone again.
	if orig := readChange(f.ada, created); !orig.Change.CanUndo || orig.Change.UndoneBy != nil {
		t.Fatalf("the original after the redo = %+v", orig.Change)
	}
	undoOK(f.ada, created, false)
	if got := f.live(); len(got) != 0 {
		t.Fatalf("records after undoing the create again: %v", got)
	}
}

func TestUndoUpdateWritesBackOnlyWhatTheChangeTouched(t *testing.T) {
	f := newChangeFixture(t)
	records, _ := f.create(f.ada, "A", "B")
	change := f.setPriority(f.ada, 50, records...)
	// A field the change did not touch is changed later: no conflict.
	f.ada.ok(http.MethodPatch, f.recordsPath(""), api.RecordsUpdate{Records: []api.RecordPatch{
		{ID: records[0].ID, Values: map[string]any{f.name.ID.String(): "A renamed"}},
	}}, nil)
	res := undoOK(f.ada, change, false)
	if res.Undone != 2 || len(res.Conflicts) != 0 {
		t.Fatalf("undo = %+v", res)
	}
	got := f.live()
	if got["A renamed"].Values[f.prio.ID.String()] != float64(1) || f.prioOf("B") != float64(2) {
		t.Fatalf("records after the undo: %+v", got)
	}
}

func TestUndoOfADeleteRestoresRecordsAndTheirLinks(t *testing.T) {
	f := newChangeFixture(t)
	peopleName := primary(f.ada, f.people)
	grace := addRecords(f.ada, f.people, "Grace")[0]
	_ = peopleName
	tasks := addRecordsWith(f.ada, f.table.ID, []api.RecordInput{
		{Values: map[string]any{f.name.ID.String(): "Review", f.prio.ID.String(): 3, f.owners.ID.String(): []string{grace.ID.String()}}},
		{Values: map[string]any{f.name.ID.String(): "Ship", f.prio.ID.String(): 4}},
	})

	// Deleting a task brings it back with its values and its links.
	del := f.remove(f.ada, tasks[0])
	if got := f.live(); len(got) != 1 {
		t.Fatalf("records after the delete: %v", got)
	}
	res := undoOK(f.ada, del, false)
	if res.Undone != 1 {
		t.Fatalf("undo of the delete = %+v", res)
	}
	back := f.live()["Review"]
	if back.ID != tasks[0].ID || back.Values[f.prio.ID.String()] != float64(3) {
		t.Fatalf("restored record = %+v", back)
	}
	if links, _ := back.Values[f.owners.ID.String()].([]any); len(links) != 1 || links[0] != grace.ID.String() {
		t.Fatalf("restored links = %v", back.Values[f.owners.ID.String()])
	}
	if n := f.s.count(`SELECT count(*) FROM deskdb.trash WHERE kind = 'record' AND parent_id = $1`, f.table.ID); n != 0 {
		t.Fatalf("%d records stay in the trash", n)
	}

	// Deleting the person clears the link of the task; undoing the delete
	// puts both back.
	delPerson := deleteChange(f, f.people.ID, grace.ID)
	if links, _ := f.live()["Review"].Values[f.owners.ID.String()].([]any); len(links) != 0 {
		t.Fatalf("the link survives the delete: %v", links)
	}
	d := readChange(f.ada, delPerson)
	if d.Change.RecordCount != 2 {
		t.Fatalf("the delete changed %d records (the person and the task that lost a link), want 2", d.Change.RecordCount)
	}
	res = undoOK(f.ada, delPerson, false)
	if res.Undone != 2 {
		t.Fatalf("undo of the person's delete = %+v", res)
	}
	if links, _ := f.live()["Review"].Values[f.owners.ID.String()].([]any); len(links) != 1 || links[0] != grace.ID.String() {
		t.Fatalf("the link did not come back: %v", f.live()["Review"].Values[f.owners.ID.String()])
	}
}

func deleteChange(f *changeFixture, tableID, id uuid.UUID) uuid.UUID {
	f.s.t.Helper()
	r := f.ada.send(http.MethodPost, url("tables", tableID.String(), "records", "delete"), map[string]any{"ids": []uuid.UUID{id}})
	r.wantStatus(http.StatusOK)
	return changeOfResponse(f.s.t, r)
}

func TestUndoOfLinkChanges(t *testing.T) {
	f := newChangeFixture(t)
	grace := addRecords(f.ada, f.people, "Grace")[0]
	linus := addRecords(f.ada, f.people, "Linus")[0]
	task := addRecordsWith(f.ada, f.table.ID, []api.RecordInput{{Values: map[string]any{
		f.name.ID.String(): "Review", f.owners.ID.String(): []string{grace.ID.String()}}}})[0]
	r := f.ada.send(http.MethodPatch, f.recordsPath(""), api.RecordsUpdate{Records: []api.RecordPatch{
		{ID: task.ID, Values: map[string]any{f.owners.ID.String(): []string{grace.ID.String(), linus.ID.String()}}}}})
	r.wantStatus(http.StatusOK)
	link := changeOfResponse(t, r)
	undoOK(f.ada, link, false)
	if links, _ := f.live()["Review"].Values[f.owners.ID.String()].([]any); len(links) != 1 || links[0] != grace.ID.String() {
		t.Fatalf("links after the undo: %v", f.live()["Review"].Values[f.owners.ID.String()])
	}
	r = f.ada.send(http.MethodPatch, f.recordsPath(""), api.RecordsUpdate{Records: []api.RecordPatch{
		{ID: task.ID, Values: map[string]any{f.owners.ID.String(): []string{}}}}})
	r.wantStatus(http.StatusOK)
	unlink := changeOfResponse(t, r)
	undoOK(f.ada, unlink, false)
	if links, _ := f.live()["Review"].Values[f.owners.ID.String()].([]any); len(links) != 1 || links[0] != grace.ID.String() {
		t.Fatalf("links after undoing the unlink: %v", links)
	}
}

func TestUndoConflictsAndPartial(t *testing.T) {
	f := newChangeFixture(t)
	records, _ := f.create(f.ada, "A", "B", "C")
	change := f.setPriority(f.ada, 50, records...)
	// Someone else changes A's priority afterwards.
	editor := f.s.member(f.ws.ID, "editor@example.org", "Edith", authz.RoleEditor)
	f.setPriority(editor, 77, records[0])

	conflicts := conflictsOf(t, f.ada.send(http.MethodPost, undoPath(change), api.UndoRequest{}))
	if len(conflicts) != 1 || conflicts[0].RecordID != records[0].ID || conflicts[0].Label != "A" || conflicts[0].FieldName != "Priority" {
		t.Fatalf("conflicts = %+v", conflicts)
	}
	// Nothing was undone.
	if f.prioOf("B") != float64(50) || f.prioOf("C") != float64(50) || f.prioOf("A") != float64(77) {
		t.Fatalf("records after a refused undo: %v", f.live())
	}
	if readChange(f.ada, change).Change.UndoneBy != nil {
		t.Fatal("a refused undo marks the change as undone")
	}

	// With partial the rest is undone and the conflict comes back.
	res := undoOK(f.ada, change, true)
	if res.Undone != 2 || len(res.Conflicts) != 1 || res.Conflicts[0].RecordID != records[0].ID {
		t.Fatalf("partial undo = %+v", res)
	}
	if f.prioOf("B") != float64(2) || f.prioOf("C") != float64(3) || f.prioOf("A") != float64(77) {
		t.Fatalf("records after the partial undo: %v", f.live())
	}

	// A created record that was changed since is a conflict as well; a
	// deleted one that was purged from the trash too.
	more, createChange := f.create(f.ada, "D", "E")
	f.setPriority(f.ada, 5, more[0])
	if c := conflictsOf(t, f.ada.send(http.MethodPost, undoPath(createChange), api.UndoRequest{})); len(c) != 1 || c[0].RecordID != more[0].ID {
		t.Fatalf("conflicts of the create = %+v", c)
	}
	del := f.remove(f.ada, more[1])
	item := trashItem(f.ada, f.ws.ID, "record", more[1].ID)
	purge(f.ada, item).wantStatus(http.StatusNoContent)
	f.ada.send(http.MethodPost, undoPath(del), api.UndoRequest{}).refused(http.StatusConflict, "purged from the trash")
	// A trash entry that is gone while the history is not is a conflict.
	pair, _ := f.create(f.ada, "F", "G")
	del2 := f.remove(f.ada, pair...)
	if _, err := f.s.pool.Exec(context.Background(), `DELETE FROM deskdb.trash WHERE object_id = $1`, pair[0].ID); err != nil {
		t.Fatal(err)
	}
	if c := conflictsOf(t, f.ada.send(http.MethodPost, undoPath(del2), api.UndoRequest{})); len(c) != 1 || c[0].RecordID != pair[0].ID || c[0].Label != "F" {
		t.Fatalf("conflicts of a delete whose trash entry is gone = %+v", c)
	}
	// A purge takes the history of its record, so what is left is told.
	purge(f.ada, trashItem(f.ada, f.ws.ID, "record", pair[1].ID)).wantStatus(http.StatusNoContent)
	f.ada.send(http.MethodPost, undoPath(del2), api.UndoRequest{}).refused(http.StatusConflict, "partial")
	if res := undoOK(f.ada, del2, true); res.Undone != 0 || res.ChangeID != nil {
		t.Fatalf("partial undo of a delete with nothing left = %+v", res)
	}
	// With the history gone too, the answer says why.
	if _, err := f.s.owner().Exec(context.Background(), `DELETE FROM deskdb.record_history WHERE change_id = $1`, change); err != nil {
		t.Fatal(err)
	}
	d := readChange(f.ada, change)
	if d.Change.CanUndo || d.Change.WhyNot == "" {
		t.Fatalf("a change without history can be undone: %+v", d.Change)
	}
}

func TestUndoCannotUndoWhatTheHistoryLost(t *testing.T) {
	f := newChangeFixture(t)
	_, created := f.create(f.ada, "A")
	if _, err := f.s.owner().Exec(context.Background(), `DELETE FROM deskdb.record_history WHERE change_id = $1`, created); err != nil {
		t.Fatal(err)
	}
	f.ada.send(http.MethodPost, undoPath(created), api.UndoRequest{}).refused(http.StatusConflict, "history of this change is")
}

func TestWhoMayUndo(t *testing.T) {
	f := newChangeFixture(t)
	bob := f.s.member(f.ws.ID, "bob@example.org", "Bob", authz.RoleEditor)
	cy := f.s.member(f.ws.ID, "cy@example.org", "Cy", authz.RoleEditor)
	viewer := f.s.member(f.ws.ID, "viewer@example.org", "Vera", authz.RoleViewer)
	admin := f.s.member(f.ws.ID, "adam@example.org", "Adam", authz.RoleAdmin)

	_, bobs := f.create(bob, "Bob 1")
	// A person undoes their own changes, not another's.
	cy.send(http.MethodPost, undoPath(bobs), api.UndoRequest{}).refused(http.StatusForbidden, "your own")
	viewer.send(http.MethodPost, undoPath(bobs), api.UndoRequest{}).refused(http.StatusForbidden, "role")
	if d := readChange(cy, bobs); d.Change.CanUndo || d.Change.WhyNot == "" {
		t.Fatalf("Cy sees the change as undoable: %+v", d.Change)
	}
	if d := readChange(viewer, bobs); d.Change.CanUndo {
		t.Fatalf("the viewer sees the change as undoable: %+v", d.Change)
	}
	if d := readChange(bob, bobs); !d.Change.CanUndo {
		t.Fatalf("Bob cannot undo his own change: %+v", d.Change)
	}
	undoOK(bob, bobs, false)

	// An admin undoes any change, and an owner too.
	_, cys := f.create(cy, "Cy 1")
	undoOK(admin, cys, false)
	_, bobs2 := f.create(bob, "Bob 2")
	undoOK(f.ada, bobs2, false)

	// A token undoes only the changes made with it, not those of its owner
	// and not those of another token; its owner's session cannot undo the
	// token's.
	tokenA := f.s.withToken(createToken(bob, "A", accessWrite, f.ws.ID).Secret)
	tokenB := f.s.withToken(createToken(bob, "B", accessWrite, f.ws.ID).Secret)
	_, byA := f.create(tokenA, "Token A 1")
	_, byBob := f.create(bob, "Bob 3")
	tokenB.send(http.MethodPost, undoPath(byA), api.UndoRequest{}).refused(http.StatusForbidden, "only the changes made with it")
	tokenA.send(http.MethodPost, undoPath(byBob), api.UndoRequest{}).refused(http.StatusForbidden, "only the changes made with it")
	bob.send(http.MethodPost, undoPath(byA), api.UndoRequest{}).refused(http.StatusForbidden, "your own")
	// An owner's token is held to the same rule, though its owner may undo anything.
	ownersToken := f.s.withToken(createToken(f.ada, "Owner's", accessWrite, f.ws.ID).Secret)
	ownersToken.send(http.MethodPost, undoPath(byA), api.UndoRequest{}).refused(http.StatusForbidden, "only the changes made with it")
	if d := readChange(tokenA, byA); !d.Change.CanUndo {
		t.Fatalf("a token cannot undo its own change: %+v", d.Change)
	}
	undoOK(tokenA, byA, false)
	// The list of "mine" is the token's.
	var mine api.ChangePage
	tokenA.ok(http.MethodGet, url("bases", f.base.ID.String(), "changes")+"?mine=true", nil, &mine)
	if len(mine.Changes) != 2 {
		t.Fatalf("the token's own changes = %+v", mine.Changes)
	}

	// A token that only reads cannot undo anything.
	readToken := f.s.withToken(createToken(bob, "Read", accessRead, f.ws.ID).Secret)
	readToken.send(http.MethodPost, undoPath(byBob), api.UndoRequest{}).wantStatus(http.StatusForbidden)
	readToken.ok(http.MethodGet, url("changes", byBob.String()), nil, nil)
}

func TestUndoOfWhatAnAutomationWroteIsForAdmins(t *testing.T) {
	f := newChangeFixture(t)
	peopleName := primary(f.ada, f.people)
	createAutomation(f.ada, f.base.ID, api.AutomationInput{
		Name: "Greet", Enabled: true,
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &f.table.ID},
		Actions: []api.AutomationAction{{Type: "record.create", TableID: &f.people.ID, Values: values(
			peopleName, ref("trigger.record.values."+f.name.ID.String()))}},
	})
	editor := f.s.member(f.ws.ID, "editor@example.org", "Edith", authz.RoleEditor)
	f.create(editor, "Welcome")
	deadline := time.Now().Add(10 * time.Second)
	var automated api.Change
	for time.Now().Before(deadline) && automated.ID == uuid.Nil {
		var page api.ChangePage
		f.ada.ok(http.MethodGet, url("bases", f.base.ID.String(), "changes"), nil, &page)
		for _, c := range page.Changes {
			if c.Source == "automation" {
				automated = c
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if automated.ID == uuid.Nil {
		t.Fatal("the automation's write is no change")
	}
	if automated.Actor == nil && automated.TableID != f.people.ID {
		t.Fatalf("automation change = %+v", automated)
	}
	editor.send(http.MethodPost, undoPath(automated.ID), api.UndoRequest{}).wantStatus(http.StatusForbidden)
	res := undoOK(f.ada, automated.ID, false)
	if res.Undone != 1 {
		t.Fatalf("undo of the automation's write = %+v", res)
	}
}

func TestUndoRespectsFieldRules(t *testing.T) {
	f := newChangeFixture(t)
	eve := f.s.member(f.ws.ID, "eve@example.org", "Eve", authz.RoleEditor)
	records, _ := f.create(eve, "A", "B")
	change := f.setPriority(eve, 9, records...)
	rules := func(access string) {
		f.ada.ok(http.MethodPut, url("tables", f.table.ID.String(), "permissions"), api.TableAccessRequest{
			Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"},
			Fields: []api.FieldAccessRule{{FieldID: f.prio.ID, Access: api.RoleFieldAccess{Editor: access, Commenter: access, Viewer: access}}},
		}, nil)
	}

	rules("read_only")
	c := conflictsOf(t, eve.send(http.MethodPost, undoPath(change), api.UndoRequest{}))
	if len(c) != 2 || c[0].FieldName != "Priority" {
		t.Fatalf("conflicts with a read-only field = %+v", c)
	}
	if f.prioOf("A") != float64(9) {
		t.Fatal("the undo wrote a read-only field")
	}
	rules("hide")
	c = conflictsOf(t, eve.send(http.MethodPost, undoPath(change), api.UndoRequest{}))
	if len(c) != 2 {
		t.Fatalf("conflicts with a hidden field = %+v", c)
	}
	// The change view does not show the hidden values to Eve.
	d := readChange(eve, change)
	for _, diff := range d.Diffs {
		if len(diff.Changes) != 0 {
			t.Fatalf("a hidden field is in the diff: %+v", diff)
		}
	}
	// Partial writes nothing either.
	if res := undoOK(eve, change, true); res.Undone != 0 || len(res.Conflicts) != 2 || res.ChangeID != nil {
		t.Fatalf("partial undo with hidden fields = %+v", res)
	}
	// Whoever may write the field undoes it.
	rules("edit")
	if res := undoOK(eve, change, false); res.Undone != 2 {
		t.Fatalf("undo = %+v", res)
	}
	if f.prioOf("A") != float64(1) {
		t.Fatalf("records = %v", f.live())
	}
}

// A conflict names only fields the requester may see (AS2).
func TestUndoConflictNeverNamesAHiddenField(t *testing.T) {
	f := newChangeFixture(t)
	eve := f.s.member(f.ws.ID, "eve@example.org", "Eve", authz.RoleEditor)
	records, created := f.create(eve, "A")
	f.setPriority(f.ada, 7, records...)
	f.ada.ok(http.MethodPut, url("tables", f.table.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"},
		Fields: []api.FieldAccessRule{{FieldID: f.prio.ID, Access: api.RoleFieldAccess{Editor: "hide", Commenter: "hide", Viewer: "hide"}}},
	}, nil)
	c := conflictsOf(t, eve.send(http.MethodPost, undoPath(created), api.UndoRequest{}))
	if p := undoOK(eve, created, true).Conflicts; len(c) != 1 || len(p) != 1 || c[0].FieldName != "a field you may not see" || p[0].FieldName != c[0].FieldName {
		t.Fatalf("conflicts = %+v, partial = %+v", c, p)
	}
}

// The role matrix for the endpoints of change sets (M6-A02).
func init() {
	// newChange makes a change as the first owner and returns its id.
	newChange := func(f *roleFixture, c *client) uuid.UUID {
		r := c.send(http.MethodPost, url("tables", f.table.ID.String(), "records"),
			api.RecordsCreate{Records: []api.RecordInput{{Values: map[string]any{f.main.ID.String(): f.name("Change")}}}})
		if r.status != http.StatusCreated {
			r = f.ada.send(http.MethodPost, url("tables", f.table.ID.String(), "records"),
				api.RecordsCreate{Records: []api.RecordInput{{Values: map[string]any{f.main.ID.String(): f.name("Change")}}}})
		}
		r.wantStatus(http.StatusCreated)
		return changeOfResponse(f.s.t, r)
	}
	// newUpdate changes the fixture's record as c, or as the first owner
	// when c may not, and returns the change's id.
	newUpdate := func(f *roleFixture, c *client) uuid.UUID {
		body := api.RecordsUpdate{Records: []api.RecordPatch{{ID: f.record.ID, Values: map[string]any{f.main.ID.String(): f.name("Update")}}}}
		path := url("tables", f.table.ID.String(), "records")
		r := c.send(http.MethodPatch, path, body)
		if r.status != http.StatusOK {
			r = f.ada.send(http.MethodPatch, path, body)
		}
		r.wantStatus(http.StatusOK)
		return changeOfResponse(f.s.t, r)
	}
	roleCases = append(roleCases,
		roleCase{"listChanges", authz.ActionRead, send(http.MethodGet,
			func(f *roleFixture) string { return url("bases", f.base.ID.String(), "changes") }, nil)},
		roleCase{"getChange", authz.ActionRead, func(f *roleFixture, c *client) response {
			return c.send(http.MethodGet, url("changes", newChange(f, f.ada).String()), nil)
		}},
		// A member who may write undoes a change of their own; the others are
		// refused for their role whoever made it.
		// The change is an update: undoing a create deletes, which a token
		// needs its own capability for.
		roleCase{"undoChange", authz.ActionRecordWrite, func(f *roleFixture, c *client) response {
			return c.send(http.MethodPost, undoPath(newUpdate(f, c)), api.UndoRequest{})
		}},
	)
}

// TestDryRunIsRoleChecked: the dry run of a write is refused to those who may
// not make the write, with the same answer as the write.
func TestDryRunIsRoleChecked(t *testing.T) {
	f := newRoleFixture(t)
	for _, role := range authz.Roles {
		c := f.members[role]
		path := url("tables", f.table.ID.String(), "records")
		cases := map[string]struct {
			method, path string
			body         any
			action       authz.Action
		}{
			"create": {http.MethodPost, path, api.RecordsCreate{Records: []api.RecordInput{{Values: map[string]any{f.main.ID.String(): "x"}}}}, authz.ActionRecordWrite},
			"update": {http.MethodPatch, path, api.RecordsUpdate{Records: []api.RecordPatch{{ID: f.record.ID, Values: map[string]any{f.main.ID.String(): "y"}}}}, authz.ActionRecordWrite},
			"delete": {http.MethodPost, path + "/delete", map[string]any{"ids": []uuid.UUID{f.record.ID}}, authz.ActionRecordDelete},
		}
		for what, tc := range cases {
			r := c.send(tc.method, tc.path+"?dryRun=true", tc.body)
			if authz.Can(role, tc.action) {
				if r.status != http.StatusOK {
					t.Errorf("a dry run of a %s as %s: status %d: %s", what, role, r.status, r.body)
				}
			} else if r.status != http.StatusForbidden {
				t.Errorf("a dry run of a %s as %s: status %d, want 403: %s", what, role, r.status, r.body)
			}
		}
	}
	// Nothing of it happened.
	if got := f.s.count(`SELECT count(*) FROM deskdb.record_history WHERE table_id = $1 AND action = 'delete'`, f.table.ID); got != 0 {
		t.Fatalf("%d deletes in the history", got)
	}
}

// safetyRows are the safety snapshots of a base, newest first.
type safetyRow struct {
	ID        uuid.UUID
	State     string
	ReadPoint *time.Time
	CreatedAt time.Time
}

func (f *changeFixture) safetySnapshots() []safetyRow {
	f.s.t.Helper()
	rows, err := f.s.owner().Query(context.Background(), `
		SELECT id, state, read_point_at, created_at FROM deskdb.base_snapshots
		WHERE base_id = $1 AND kind = 'safety' ORDER BY created_at DESC, id DESC`, f.base.ID)
	if err != nil {
		f.s.t.Fatal(err)
	}
	defer rows.Close()
	var out []safetyRow
	for rows.Next() {
		var r safetyRow
		if err := rows.Scan(&r.ID, &r.State, &r.ReadPoint, &r.CreatedAt); err != nil {
			f.s.t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// settled waits until no safety snapshot of the base is pending.
func (f *changeFixture) settled() {
	f.s.t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		pending := false
		for _, r := range f.safetySnapshots() {
			pending = pending || r.State == "pending"
		}
		if !pending {
			return
		}
		if time.Now().After(deadline) {
			f.s.t.Fatal("a safety snapshot is still pending")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestSafetySnapshotBeforeATokensWrites(t *testing.T) {
	f := newChangeFixture(t)
	token := f.s.withToken(createToken(f.ada, "Agent", accessWrite, f.ws.ID).Secret)

	// A session's write and a dry run take none.
	f.create(f.ada, "By a person")
	r := token.send(http.MethodPost, f.recordsPath("?dryRun=true"), api.RecordsCreate{Records: []api.RecordInput{{Values: map[string]any{f.name.ID.String(): "Dry"}}}})
	r.wantStatus(http.StatusOK)
	if got := f.safetySnapshots(); len(got) != 0 {
		t.Fatalf("snapshots before a token's write: %+v", got)
	}

	// The token's first write takes one, whose read point precedes the change.
	_, first := f.create(token, "Agent 1")
	rows := f.safetySnapshots()
	if len(rows) != 1 || rows[0].ReadPoint == nil {
		t.Fatalf("safety snapshots after the first write: %+v", rows)
	}
	var createdAt time.Time
	if err := f.s.owner().QueryRow(context.Background(), `SELECT created_at FROM deskdb.changes WHERE id = $1`, first).Scan(&createdAt); err != nil {
		t.Fatal(err)
	}
	if !rows[0].ReadPoint.Before(createdAt) {
		t.Fatalf("the read point %v is not before the change %v", rows[0].ReadPoint, createdAt)
	}
	f.settled()
	if got := f.safetySnapshots(); len(got) != 1 || got[0].State != "ready" {
		t.Fatalf("the safety snapshot did not finish: %+v", got)
	}
	var list []snapshotKind
	f.ada.ok(http.MethodGet, url("bases", f.base.ID.String(), "snapshots"), nil, &list)
	found := false
	for _, s := range list {
		found = found || s.Kind == "safety"
	}
	if !found {
		t.Fatalf("the safety snapshot is not listed: %+v", list)
	}

	// Not again within 24 hours.
	f.create(token, "Agent 2")
	if got := f.safetySnapshots(); len(got) != 1 {
		t.Fatalf("a second snapshot: %+v", got)
	}
}

type snapshotKind struct {
	Kind string `json:"kind"`
}

func TestSafetySnapshotBeforeALargeChange(t *testing.T) {
	if testing.Short() {
		t.Skip("creates over a thousand records")
	}
	f := newChangeFixture(t)
	var all []api.Record
	for i := 0; i < 3; i++ {
		names := make([]string, 400)
		for j := range names {
			names[j] = "r"
		}
		recs, _ := f.create(f.ada, names...)
		all = append(all, recs...)
	}
	token := f.s.withToken(createToken(f.ada, "Agent", accessWrite, f.ws.ID).Secret)
	f.create(token, "first")
	f.settled()
	if got := f.safetySnapshots(); len(got) != 1 {
		t.Fatalf("after the first write: %+v", got)
	}
	// A small write within the day takes none; a large one within a minute of
	// the snapshot neither.
	f.remove(token, all[:1100]...)
	if got := f.safetySnapshots(); len(got) != 1 {
		t.Fatalf("a large change within a minute of a snapshot: %+v", got)
	}
	// Older than a minute, a change above 1,000 records takes its own.
	if _, err := f.s.owner().Exec(context.Background(), `
		UPDATE deskdb.base_snapshots SET read_point_at = read_point_at - interval '5 minutes', created_at = created_at - interval '5 minutes'
		WHERE base_id = $1 AND kind = 'safety'`, f.base.ID); err != nil {
		t.Fatal(err)
	}
	f.remove(token, all[1100:]...)
	if got := f.safetySnapshots(); len(got) != 1 {
		t.Fatalf("a small change took a snapshot: %+v", got)
	}
	big := make([]api.Record, 0, 1200)
	for i := 0; i < 3; i++ {
		names := make([]string, 400)
		for j := range names {
			names[j] = "b"
		}
		recs, _ := f.create(f.ada, names...)
		big = append(big, recs...)
	}
	f.remove(token, big[:1100]...)
	f.settled()
	if got := f.safetySnapshots(); len(got) != 2 {
		t.Fatalf("a large change took no snapshot: %+v", got)
	}
	// And not again within the minute.
	f.remove(token, big[1100:]...)
	if got := f.safetySnapshots(); len(got) != 2 {
		t.Fatalf("a repeat within a minute: %+v", got)
	}
}

func TestSafetySnapshotsAreKeptThree(t *testing.T) {
	f := newChangeFixture(t)
	token := f.s.withToken(createToken(f.ada, "Agent", accessWrite, f.ws.ID).Secret)
	for i := 0; i < 5; i++ {
		f.create(token, "x")
		f.settled()
		if _, err := f.s.owner().Exec(context.Background(), `
			UPDATE deskdb.base_snapshots SET read_point_at = read_point_at - interval '2 days', created_at = created_at - interval '2 days'
			WHERE base_id = $1 AND kind = 'safety'`, f.base.ID); err != nil {
			t.Fatal(err)
		}
	}
	f.create(token, "last")
	f.settled()
	deadline := time.Now().Add(20 * time.Second)
	for len(f.safetySnapshots()) > 3 && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if got := f.safetySnapshots(); len(got) != 3 {
		t.Fatalf("kept %d safety snapshots, want 3", len(got))
	}
}

func TestSafetySnapshotRefusedWhenItCannotBeTaken(t *testing.T) {
	f := newChangeFixture(t)
	// The workspace has no room for a snapshot.
	if _, err := f.s.owner().Exec(context.Background(), `
		INSERT INTO deskdb.workspace_quotas (workspace_id, max_attachment_bytes) VALUES ($1, 0)
		ON CONFLICT (workspace_id) DO UPDATE SET max_attachment_bytes = 0`, f.ws.ID); err != nil {
		t.Fatal(err)
	}
	token := f.s.withToken(createToken(f.ada, "Agent", accessWrite, f.ws.ID).Secret)

	// Over REST the write goes on, with a warning.
	r := token.send(http.MethodPost, f.recordsPath(""), api.RecordsCreate{Records: []api.RecordInput{{Values: map[string]any{f.name.ID.String(): "Through REST"}}}})
	r.wantStatus(http.StatusCreated)
	if w := r.header.Get("DeskDB-Warning"); w == "" {
		t.Fatalf("no warning header; headers %v", r.header)
	}
	if got := f.safetySnapshots(); len(got) != 0 {
		t.Fatalf("a snapshot was taken: %+v", got)
	}

	// Through MCP nothing is written.
	created := createToken(f.ada, "MCP agent", accessWrite, f.ws.ID)
	actor := f.s.actorOf(adminEmail)
	actor.SessionID = uuid.Nil
	actor.TokenID = created.Token.ID
	ctx := auth.WithChannel(context.Background(), auth.ChannelMCP)
	_, err := f.s.app.Records.Create(ctx, actor, f.table.ID, []api.RecordInput{{Values: map[string]any{f.name.ID.String(): "Through MCP"}}})
	var conflict *kernel.ConflictError
	if !errors.As(err, &conflict) || !strings.Contains(conflict.Reason, "safety snapshot") {
		t.Fatalf("the write through MCP: %v", err)
	}
	for _, rec := range f.live() {
		if v, _ := rec.Values[f.name.ID.String()].(string); v == "Through MCP" {
			t.Fatal("the refused write was made")
		}
	}
}

func TestLargeImportIsOneChangeAndItsUndoIsAJob(t *testing.T) {
	if testing.Short() {
		t.Skip("imports 50,000 rows")
	}
	f := newChangeFixture(t)
	var sb strings.Builder
	sb.WriteString("Name\tPriority\n")
	for i := 0; i < 50000; i++ {
		fmt.Fprintf(&sb, "row %d\t%d\n", i, i)
	}
	plan, _ := json.Marshal(api.ImportPlan{Mode: "append", HasHeader: true, Columns: []api.ImportColumnMap{
		{Index: 0, Action: "map", FieldID: &f.name.ID},
		{Index: 1, Action: "map", FieldID: &f.prio.ID},
	}})
	res := sendMultipart(f.ada, url("tables", f.table.ID.String(), "import"), map[string]string{"text": sb.String(), "plan": string(plan)}, "", "", nil)
	res.wantStatus(http.StatusOK)
	var imp api.ImportResult
	res.into(&imp)
	if !imp.Applied || imp.Created != 50000 || imp.ChangeID == nil {
		t.Fatalf("import: %+v", imp)
	}
	d := readChange(f.ada, *imp.ChangeID)
	if d.Change.RecordCount != 50000 {
		t.Fatalf("the change covers %d records", d.Change.RecordCount)
	}

	r := f.ada.send(http.MethodPost, undoPath(*imp.ChangeID), api.UndoRequest{})
	r.wantStatus(http.StatusAccepted)
	var out api.UndoResult
	r.into(&out)
	if out.State != "running" {
		t.Fatalf("undo: %+v", out)
	}
	if out.ChangeID == nil {
		t.Fatalf("the undo has no change: %+v", out)
	}
	deadline := time.Now().Add(5 * time.Minute)
	for {
		if d = readChange(f.ada, *out.ChangeID); d.Change.State == "done" || d.Change.State == "failed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the undo is still %s", d.Change.State)
		}
		time.Sleep(500 * time.Millisecond)
	}
	var left int
	if err := f.s.owner().QueryRow(context.Background(), `SELECT count(*) FROM `+f.s.qualified(f.table.ID)+``).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Fatalf("%d records are left after the undo (state %s, %+v)", left, d.Change.State, d.Change)
	}
}

func TestChangeSummariesFollowTheHistoryRetention(t *testing.T) {
	f := newChangeFixture(t)
	_, old := f.create(f.ada, "Old")
	_, recent := f.create(f.ada, "Recent")
	owner := f.s.owner()
	ensureHistoryBack(t, f.s, 401) // M7-D03: the history is partitioned by month
	if _, err := owner.Exec(context.Background(), `UPDATE deskdb.record_history SET created_at = now() - interval '400 days' WHERE change_id = $1`, old); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.Exec(context.Background(), `UPDATE deskdb.changes SET created_at = now() - interval '400 days' WHERE id = $1`, old); err != nil {
		t.Fatal(err)
	}
	if _, err := history.Prune(context.Background(), f.s.pool, 365*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	f.ada.send(http.MethodGet, url("changes", old.String()), nil).wantStatus(http.StatusNotFound)
	readChange(f.ada, recent)
}

// importAs imports rows of names into the fixture's table with c.
func (f *changeFixture) importAs(c *client, mode string, createColumn bool, rows int) response {
	var sb strings.Builder
	sb.WriteString("Name\tExtra\n")
	for i := 0; i < rows; i++ {
		fmt.Fprintf(&sb, "row %d\tx\n", i)
	}
	cols := []api.ImportColumnMap{{Index: 0, Action: "map", FieldID: &f.name.ID}, {Index: 1, Action: "skip"}}
	if createColumn {
		cols[1] = api.ImportColumnMap{Index: 1, Action: "create", FieldName: "Extra", FieldType: "text"}
	}
	plan, _ := json.Marshal(api.ImportPlan{Mode: mode, HasHeader: true, Columns: cols})
	return sendMultipart(c, url("tables", f.table.ID.String(), "import"), map[string]string{"text": sb.String(), "plan": string(plan)}, "", "", nil)
}

func TestImportNeedsTheCapabilitiesOfWhatItDoes(t *testing.T) {
	f := newChangeFixture(t)
	f.create(f.ada, "Kept")
	grant := func(caps ...string) *client {
		return f.s.withToken(createGrantToken(f.ada, strings.Join(caps, "+"), api.TokenGrant{WorkspaceID: f.ws.ID, Capabilities: caps}).Secret)
	}
	records, schema := grant("read", "records"), grant("read", "schema")

	// Replacing deletes the table's records: records alone is not enough.
	f.importAs(records, "replace", false, 1).wantStatus(http.StatusForbidden)
	// A column to create needs schema, and writing the rows still needs records.
	f.importAs(schema, "append", true, 2).wantStatus(http.StatusForbidden)
	f.importAs(schema, "replace", true, 2).wantStatus(http.StatusForbidden)
	if _, ok := f.live()["Kept"]; !ok || len(f.live()) != 1 {
		t.Fatalf("a refused import changed the table: %d records", len(f.live()))
	}
	f.importAs(records, "append", false, 1).wantStatus(http.StatusOK)
	f.importAs(grant("read", "records", "delete"), "replace", false, 1).wantStatus(http.StatusOK)
}

func TestLargeUndoJobRunsForTheToken(t *testing.T) {
	if testing.Short() {
		t.Skip("imports 5,100 rows")
	}
	f := newChangeFixture(t)
	token := f.s.withToken(createGrantToken(f.ada, "Agent", api.TokenGrant{WorkspaceID: f.ws.ID, Capabilities: []string{"read", "records"}}).Secret)
	res := f.importAs(token, "append", false, 5100)
	res.wantStatus(http.StatusOK)
	var imp api.ImportResult
	res.into(&imp)
	if imp.ChangeID == nil || imp.Created != 5100 {
		t.Fatalf("import: %+v", imp)
	}
	// The job runs with the token's grant as it is now: the token undoes
	// its own create although it may not delete otherwise.
	r := token.send(http.MethodPost, undoPath(*imp.ChangeID), api.UndoRequest{})
	r.wantStatus(http.StatusAccepted)
	var out api.UndoResult
	r.into(&out)
	if out.ChangeID == nil {
		t.Fatalf("undo: %+v", out)
	}
	deadline := time.Now().Add(2 * time.Minute)
	var d api.ChangeDetail
	for {
		if d = readChange(f.ada, *out.ChangeID); d.Change.State == "done" || d.Change.State == "failed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the undo is still %s", d.Change.State)
		}
		time.Sleep(300 * time.Millisecond)
	}
	if d.Change.State != "done" {
		t.Fatalf("the undo job: %+v", d.Change)
	}
	var left int
	if err := f.s.owner().QueryRow(context.Background(), `SELECT count(*) FROM `+f.s.qualified(f.table.ID)).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Fatalf("%d records are left after the undo", left)
	}
}

// A crash can end the undo job without the change leaving "running". The
// sweep fails such a change and leaves one whose job still lives.
func TestSweepEndsAnUndoWhoseJobIsGone(t *testing.T) {
	f := newChangeFixture(t)
	_, created := f.create(f.ada, "A", "B")
	own := f.s.owner()
	ctx := context.Background()
	start := func() uuid.UUID {
		id := uuid.New()
		_, err := own.Exec(ctx, `
			INSERT INTO deskdb.changes (id, workspace_id, base_id, table_id, actor_id, source, kind, record_count, undo_of, state, created_at)
			SELECT $1, workspace_id, base_id, table_id, actor_id, source, 'undo', 0, id, 'running', now() - interval '1 hour'
			FROM deskdb.changes WHERE id = $2`, id, created)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	stuck := start()
	if d := readChange(f.ada, stuck); d.Change.State != "running" {
		t.Fatalf("the stuck undo starts as %s", d.Change.State)
	}
	if n, err := f.s.app.Records.SweepUndos(ctx); err != nil || n != 1 {
		t.Fatalf("sweep ended %d undos: %v", n, err)
	}
	d := readChange(f.ada, stuck)
	if d.Change.State != "failed" || d.Change.Error == "" {
		t.Fatalf("the stuck undo: %+v", d.Change)
	}

	// An undo whose job is queued is left alone.
	_, created = f.create(f.ada, "C")
	alive := start()
	if _, err := own.Exec(ctx, `UPDATE deskdb.changes SET undo_of = $2 WHERE id = $1`, alive, created); err != nil {
		t.Fatal(err)
	}
	if _, err := own.Exec(ctx, `INSERT INTO deskdb.jobs (kind, payload, max_attempts, state) VALUES ('records.undo', jsonb_build_object('undoId', $1::text), 3, 'queued')`, alive.String()); err != nil {
		t.Fatal(err)
	}
	if n, err := f.s.app.Records.SweepUndos(ctx); err != nil || n != 0 {
		t.Fatalf("sweep ended %d undos with a live job: %v", n, err)
	}
}

// A dump of the base that is still being written covers a later large change:
// there is never a second safety dump of one base at once (OP3).
func TestNoSecondSafetyDumpWhileOneIsRunning(t *testing.T) {
	f := newChangeFixture(t)
	token := f.s.withToken(createToken(f.ada, "Agent", accessWrite, f.ws.ID).Secret)
	f.create(token, "first")
	f.settled()
	if _, err := f.s.owner().Exec(context.Background(), `
		UPDATE deskdb.base_snapshots SET state = 'pending', read_point_at = now() - interval '5 minutes', created_at = now() - interval '5 minutes'
		WHERE base_id = $1 AND kind = 'safety'`, f.base.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.s.app.Snapshots.Safeguard(context.Background(), f.base.ID, 5000); err != nil {
		t.Fatal(err)
	}
	if got := f.safetySnapshots(); len(got) != 1 {
		t.Fatalf("a second safety snapshot while one is being written: %+v", got)
	}
}
