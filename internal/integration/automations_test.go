package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
)

// automationFixture is a base with two tables: tasks, which automations
// watch, and a log they write to.
type automationFixture struct {
	s      *server
	ada    *client
	ws     api.WorkspaceInfo
	base   api.Base
	tasks  api.Table
	title  api.Field
	status api.Field
	count  api.Field
	log    api.Table
	entry  api.Field
	note   api.Field
}

func newAutomationFixture(t *testing.T) *automationFixture {
	s := start(t)
	ada, ws := s.admin()
	f := &automationFixture{s: s, ada: ada, ws: ws}
	f.base = createBase(ada, ws.ID, "Ops")
	f.tasks = createTable(ada, f.base.ID, "Tasks")
	f.title = primary(ada, f.tasks)
	f.status = addField(ada, f.tasks.ID, "Stage", "text", nil)
	f.count = addField(ada, f.tasks.ID, "Count", "number", nil)
	f.log = createTable(ada, f.base.ID, "Log")
	f.entry = primary(ada, f.log)
	f.note = addField(ada, f.log.ID, "Note", "longText", nil)
	return f
}

func createAutomation(c *client, baseID uuid.UUID, in api.AutomationInput) api.Automation {
	c.t.Helper()
	var a api.Automation
	r := c.send(http.MethodPost, url("bases", baseID.String(), "automations"), in)
	r.wantStatus(http.StatusCreated)
	r.into(&a)
	return a
}

func ref(path string) api.AutomationValue      { return api.AutomationValue{Ref: path} }
func fixed(v any) api.AutomationValue          { return api.AutomationValue{Value: v} }
func template(text string) api.AutomationValue { return api.AutomationValue{Template: text} }

func values(pairs ...any) map[string]api.AutomationValue {
	out := map[string]api.AutomationValue{}
	for i := 0; i < len(pairs); i += 2 {
		out[pairs[i].(api.Field).ID.String()] = pairs[i+1].(api.AutomationValue)
	}
	return out
}

func automationRuns(c *client, automationID uuid.UUID) []api.AutomationRun {
	c.t.Helper()
	var page api.AutomationRunsPage
	c.ok(http.MethodGet, url("automations", automationID.String(), "runs")+"?limit=100", nil, &page)
	return page.Runs
}

// waitRuns waits until the automation has want finished runs and returns
// them, newest first. It fails if more runs appear.
func waitRuns(c *client, automationID uuid.UUID, want int) []api.AutomationRun {
	c.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		runs := automationRuns(c, automationID)
		finished := 0
		for _, r := range runs {
			if r.Status != "queued" && r.Status != "running" {
				finished++
			}
		}
		if finished == len(runs) && finished >= want {
			if finished > want {
				c.t.Fatalf("the automation has %d runs, want %d: %+v", finished, want, runs)
			}
			return runs
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("timed out waiting for %d runs; have %+v", want, runs)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// settle waits for the job queue to have nothing left to do, so a test can
// assert that something did not happen.
func (s *server) settle() {
	s.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		var busy int
		if err := s.pool.QueryRow(context.Background(), `
			SELECT count(*) FROM deskdb.jobs
			WHERE kind = 'automations.run' AND state IN ('queued', 'running', 'failed')`).Scan(&busy); err != nil {
			s.t.Fatal(err)
		}
		if busy == 0 {
			return
		}
		if time.Now().After(deadline) {
			s.t.Fatal("timed out waiting for the job queue")
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func logEntries(f *automationFixture) []api.Record {
	f.s.t.Helper()
	return query(f.ada, f.log.ID, api.RecordsQuery{}).Records
}

func TestRecordCreatedRunsActionsWithReferences(t *testing.T) {
	f := newAutomationFixture(t)
	a := createAutomation(f.ada, f.base.ID, api.AutomationInput{
		Name: "Log new tasks", Enabled: true,
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &f.tasks.ID},
		Actions: []api.AutomationAction{
			{Type: "record.create", TableID: &f.log.ID, Values: values(
				f.entry, ref("trigger.record.values."+f.title.ID.String()),
				f.note, template("New task {{trigger.record.values."+f.title.ID.String()+"}} ({{ trigger.record.id }})"),
			)},
			{Type: "record.update", TableID: &f.tasks.ID, RecordID: ptr(ref("trigger.record.id")), Values: values(
				f.status, template("logged as {{steps.0.record.id}}"),
			)},
		},
	})
	if a.OwnerID == nil || !a.Enabled || len(a.Actions) != 2 {
		t.Fatalf("created automation %+v", a)
	}

	task := addRecords(f.ada, f.tasks, "Write docs")[0]
	runs := waitRuns(f.ada, a.ID, 1)
	run := runs[0]
	if run.Status != "succeeded" || len(run.Steps) != 2 || run.Error != "" || run.DurationMs == nil {
		t.Fatalf("run %+v", run)
	}
	if run.Trigger["type"] != "record.created" {
		t.Fatalf("trigger data %+v", run.Trigger)
	}
	if rec, _ := run.Trigger["record"].(map[string]any); rec["id"] != task.ID.String() {
		t.Fatalf("trigger record %+v", run.Trigger["record"])
	}
	for _, step := range run.Steps {
		if step.Status != "succeeded" || step.Input == nil || step.Output == nil {
			t.Fatalf("step %+v", step)
		}
	}

	entries := logEntries(f)
	if len(entries) != 1 {
		t.Fatalf("log has %d entries, want 1", len(entries))
	}
	entry := entries[0]
	if entry.Values[f.entry.ID.String()] != "Write docs" ||
		entry.Values[f.note.ID.String()] != "New task Write docs ("+task.ID.String()+")" {
		t.Fatalf("log entry %+v", entry.Values)
	}
	var updated api.Record
	getRecord(f.ada, f.tasks.ID, task.ID).into(&updated)
	if updated.Values[f.status.ID.String()] != "logged as "+entry.ID.String() {
		t.Fatalf("task status %v", updated.Values[f.status.ID.String()])
	}

	// The record history names the automation as the source, and the owner
	// as the one who wrote.
	history := recordHistory(f.ada, f.log.ID, entry.ID)
	if len(history) != 1 || history[0].Source != "automation" || history[0].Actor == nil {
		t.Fatalf("history of the log entry %+v", history)
	}

	// The automation's own update of the task did not fire it again: it
	// watches creates only, and its runs stay at one.
	f.s.settle()
	if got := len(automationRuns(f.ada, a.ID)); got != 1 {
		t.Fatalf("%d runs, want 1", got)
	}
}

func TestRecordUpdatedWatchesFieldsAndConditions(t *testing.T) {
	f := newAutomationFixture(t)
	task := addRecords(f.ada, f.tasks, "Ship")[0]
	a := createAutomation(f.ada, f.base.ID, api.AutomationInput{
		Name: "Done tasks", Enabled: true,
		Trigger: api.AutomationTrigger{Type: "record.updated", TableID: &f.tasks.ID, FieldIDs: []uuid.UUID{f.status.ID}},
		Conditions: &api.Filter{Operator: "and", Args: []api.Filter{
			{Operator: "eq", FieldID: &f.status.ID, Value: "done"},
		}},
		Actions: []api.AutomationAction{
			{Type: "record.create", TableID: &f.log.ID, Values: values(
				f.entry, template("{{trigger.record.values."+f.title.ID.String()+"}} was {{trigger.previous.values."+f.status.ID.String()+"}}"),
			)},
		},
	})
	update := func(field api.Field, value any) {
		t.Helper()
		f.ada.ok(http.MethodPatch, url("tables", f.tasks.ID.String(), "records"), api.RecordsUpdate{
			Records: []api.RecordPatch{{ID: task.ID, Values: map[string]any{field.ID.String(): value}}},
		}, nil)
	}

	update(f.count, 3) // not a watched field
	f.s.settle()
	if runs := automationRuns(f.ada, a.ID); len(runs) != 0 {
		t.Fatalf("a change of another field fired: %+v", runs)
	}
	update(f.status, "open") // watched, but the conditions do not hold
	runs := waitRuns(f.ada, a.ID, 1)
	if runs[0].Status != "skipped" || !strings.Contains(runs[0].Error, "conditions") {
		t.Fatalf("run %+v", runs[0])
	}
	update(f.status, "done")
	runs = waitRuns(f.ada, a.ID, 2)
	if runs[0].Status != "succeeded" {
		t.Fatalf("run %+v", runs[0])
	}
	if changed, _ := runs[0].Trigger["changedFieldIds"].([]any); len(changed) != 1 || changed[0] != f.status.ID.String() {
		t.Fatalf("changed fields %+v", runs[0].Trigger["changedFieldIds"])
	}
	entries := logEntries(f)
	if len(entries) != 1 || entries[0].Values[f.entry.ID.String()] != "Ship was open" {
		t.Fatalf("log %+v", entries)
	}
}

func TestAutomationsOwnWritesStopAtTheLoopLimit(t *testing.T) {
	f := newAutomationFixture(t)
	for _, limit := range []int{0, 2} {
		task := addRecords(f.ada, f.tasks, "Loop "+string(rune('A'+limit)))[0]
		// Every update of the task updates it again: without protection this
		// would never end.
		a := createAutomation(f.ada, f.base.ID, api.AutomationInput{
			Name: "Echo", Enabled: true, LoopLimit: limit,
			Trigger:    api.AutomationTrigger{Type: "record.updated", TableID: &f.tasks.ID},
			Conditions: &api.Filter{Operator: "eq", FieldID: &f.title.ID, Value: "Loop " + string(rune('A'+limit))},
			Actions: []api.AutomationAction{
				{Type: "record.update", TableID: &f.tasks.ID, RecordID: ptr(ref("trigger.record.id")), Values: values(
					f.status, template("{{trigger.record.values."+f.status.ID.String()+"}}x"),
				)},
			},
		})
		f.ada.ok(http.MethodPatch, url("tables", f.tasks.ID.String(), "records"), api.RecordsUpdate{
			Records: []api.RecordPatch{{ID: task.ID, Values: map[string]any{f.status.ID.String(): "go"}}},
		}, nil)
		f.s.settle()
		runs := waitRuns(f.ada, a.ID, limit+1)
		for _, r := range runs {
			if r.Status != "succeeded" {
				t.Fatalf("limit %d: run %+v", limit, r)
			}
		}
		if runs[0].Depth != limit {
			t.Fatalf("limit %d: the last run has depth %d", limit, runs[0].Depth)
		}
		var got api.Record
		getRecord(f.ada, f.tasks.ID, task.ID).into(&got)
		if want := "go" + strings.Repeat("x", limit+1); got.Values[f.status.ID.String()] != want {
			t.Fatalf("limit %d: status %v, want %s", limit, got.Values[f.status.ID.String()], want)
		}
		f.ada.ok(http.MethodPatch, url("automations", a.ID.String()), api.AutomationPatch{Enabled: ptr(false)}, nil)
	}
}

func TestRecordDeletedAndFormSubmittedTriggers(t *testing.T) {
	f := newAutomationFixture(t)
	deleted := createAutomation(f.ada, f.base.ID, api.AutomationInput{
		Name: "Remember deleted tasks", Enabled: true,
		Trigger: api.AutomationTrigger{Type: "record.deleted", TableID: &f.tasks.ID},
		Actions: []api.AutomationAction{
			{Type: "record.create", TableID: &f.log.ID, Values: values(
				f.entry, template("deleted {{trigger.record.values."+f.title.ID.String()+"}}"),
			)},
		},
	})
	task := addRecords(f.ada, f.tasks, "Obsolete")[0]
	deleteRecords(f.ada, f.tasks.ID, task.ID)
	if runs := waitRuns(f.ada, deleted.ID, 1); runs[0].Status != "succeeded" {
		t.Fatalf("run %+v", runs[0])
	}

	var form api.View
	f.ada.ok(http.MethodPost, url("tables", f.tasks.ID.String(), "views"), map[string]any{"name": "Requests", "kind": "form"}, &form)
	f.ada.ok(http.MethodPatch, url("views", form.ID.String()), map[string]any{"config": map[string]any{
		"form": map[string]any{"fields": []any{map[string]any{"fieldId": f.title.ID, "label": "Title"}}},
	}}, nil)
	submitted := createAutomation(f.ada, f.base.ID, api.AutomationInput{
		Name: "Requests", Enabled: true,
		Trigger: api.AutomationTrigger{Type: "form.submitted", ViewID: &form.ID},
		Actions: []api.AutomationAction{
			{Type: "record.create", TableID: &f.log.ID, Values: values(
				f.entry, template("request {{trigger.record.values."+f.title.ID.String()+"}} via {{trigger.viewId}}"),
			)},
		},
	})
	if submitted.Trigger.TableID == nil || *submitted.Trigger.TableID != f.tasks.ID {
		t.Fatalf("the form trigger watches %v", submitted.Trigger.TableID)
	}
	addRecords(f.ada, f.tasks, "Not through the form")
	f.ada.ok(http.MethodPost, url("tables", f.tasks.ID.String(), "records"), api.RecordsCreate{
		FormViewID: &form.ID, Records: []api.RecordInput{{Values: map[string]any{f.title.ID.String(): "Laptop"}}},
	}, nil)
	if runs := waitRuns(f.ada, submitted.ID, 1); runs[0].Status != "succeeded" {
		t.Fatalf("run %+v", runs[0])
	}
	got := map[string]bool{}
	for _, e := range logEntries(f) {
		got[e.Values[f.entry.ID.String()].(string)] = true
	}
	if !got["deleted Obsolete"] || !got["request Laptop via "+form.ID.String()] || len(got) != 2 {
		t.Fatalf("log %v", got)
	}
}

func TestScheduleTriggerRunsWhenDue(t *testing.T) {
	f := newAutomationFixture(t)
	doomed := addRecords(f.ada, f.tasks, "Temporary")[0]
	a := createAutomation(f.ada, f.base.ID, api.AutomationInput{
		Name: "Nightly", Enabled: true,
		Trigger: api.AutomationTrigger{Type: "schedule", Schedule: &api.AutomationSchedule{Cron: "0 3 * * *", TimeZone: "Europe/Berlin"}},
		Actions: []api.AutomationAction{
			{Type: "record.delete", TableID: &f.tasks.ID, RecordID: ptr(fixed(doomed.ID.String()))},
			{Type: "record.create", TableID: &f.log.ID, Values: values(
				f.entry, template("cleaned {{steps.0.recordId}} at {{trigger.scheduledAt}}"),
			)},
		},
	})
	if a.NextRunAt == nil || !a.NextRunAt.After(time.Now()) {
		t.Fatalf("next run %v", a.NextRunAt)
	}
	// Not due yet: nothing happens.
	if err := f.s.app.Automations.FireSchedules(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.s.settle()
	if runs := automationRuns(f.ada, a.ID); len(runs) != 0 {
		t.Fatalf("a schedule ran early: %+v", runs)
	}
	if _, err := f.s.pool.Exec(t.Context(),
		`UPDATE deskdb.automations SET next_run_at = now() - interval '1 minute' WHERE id = $1`, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.s.app.Automations.FireSchedules(t.Context()); err != nil {
		t.Fatal(err)
	}
	runs := waitRuns(f.ada, a.ID, 1)
	if runs[0].Status != "succeeded" || runs[0].Trigger["scheduledAt"] == nil {
		t.Fatalf("run %+v", runs[0])
	}
	getRecord(f.ada, f.tasks.ID, doomed.ID).wantStatus(http.StatusNotFound)
	var after api.Automation
	f.ada.ok(http.MethodGet, url("automations", a.ID.String()), nil, &after)
	if after.NextRunAt == nil || !after.NextRunAt.After(time.Now()) {
		t.Fatalf("the schedule did not move on: %v", after.NextRunAt)
	}

	// A second run finds the record gone and says so.
	if _, err := f.s.pool.Exec(t.Context(),
		`UPDATE deskdb.automations SET next_run_at = now() - interval '1 minute' WHERE id = $1`, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.s.app.Automations.FireSchedules(t.Context()); err != nil {
		t.Fatal(err)
	}
	runs = waitRuns(f.ada, a.ID, 2)
	if runs[0].Status != "failed" || len(runs[0].Steps) != 1 || runs[0].Steps[0].Status != "failed" ||
		!strings.Contains(runs[0].Error, "Step 1") {
		t.Fatalf("run %+v", runs[0])
	}
}

func TestAutomationsAreValidatedAgainstTheSchema(t *testing.T) {
	f := newAutomationFixture(t)
	path := url("bases", f.base.ID.String(), "automations")
	other := createTable(f.ada, createBase(f.ada, f.ws.ID, "Elsewhere").ID, "Outside")
	bad := []struct {
		about string
		in    api.AutomationInput
	}{
		{"no trigger", api.AutomationInput{Name: "x", Trigger: api.AutomationTrigger{Type: "record.created"}}},
		{"other base", api.AutomationInput{Name: "x", Trigger: api.AutomationTrigger{Type: "record.created", TableID: &other.ID}}},
		{"unknown field", api.AutomationInput{Name: "x",
			Trigger: api.AutomationTrigger{Type: "record.created", TableID: &f.tasks.ID},
			Actions: []api.AutomationAction{{Type: "record.create", TableID: &f.log.ID, Values: map[string]api.AutomationValue{uuid.NewString(): fixed("x")}}}}},
		{"bad value", api.AutomationInput{Name: "x",
			Trigger: api.AutomationTrigger{Type: "record.created", TableID: &f.tasks.ID},
			Actions: []api.AutomationAction{{Type: "record.create", TableID: &f.tasks.ID, Values: values(f.count, fixed("many"))}}}},
		{"later step", api.AutomationInput{Name: "x",
			Trigger: api.AutomationTrigger{Type: "record.created", TableID: &f.tasks.ID},
			Actions: []api.AutomationAction{{Type: "record.create", TableID: &f.log.ID, Values: values(f.entry, ref("steps.0.record.id"))}}}},
		{"unknown reference", api.AutomationInput{Name: "x",
			Trigger: api.AutomationTrigger{Type: "schedule", Schedule: &api.AutomationSchedule{IntervalMinutes: 60}},
			Actions: []api.AutomationAction{{Type: "record.create", TableID: &f.log.ID, Values: values(f.entry, ref("trigger.record.id"))}}}},
		{"conditions without a record", api.AutomationInput{Name: "x",
			Trigger:    api.AutomationTrigger{Type: "record.deleted", TableID: &f.tasks.ID},
			Conditions: &api.Filter{Operator: "isNotEmpty", FieldID: &f.title.ID}}},
		{"update without record", api.AutomationInput{Name: "x",
			Trigger: api.AutomationTrigger{Type: "record.created", TableID: &f.tasks.ID},
			Actions: []api.AutomationAction{{Type: "record.update", TableID: &f.tasks.ID, Values: values(f.status, fixed("x"))}}}},
	}
	for _, c := range bad {
		if r := f.ada.send(http.MethodPost, path, c.in); r.status != http.StatusUnprocessableEntity {
			t.Errorf("%s: status %d, want 422: %s", c.about, r.status, r.body)
		}
	}

	// Schema drift: a field the automation writes is removed after it was
	// saved. The run fails and says why; turning it on again is refused.
	a := createAutomation(f.ada, f.base.ID, api.AutomationInput{
		Name: "Notes", Enabled: true,
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &f.tasks.ID},
		Actions: []api.AutomationAction{{Type: "record.create", TableID: &f.log.ID, Values: values(f.note, fixed("hello"))}},
	})
	trashField(f.ada, f.note.ID).wantStatus(http.StatusNoContent)
	addRecords(f.ada, f.tasks, "After the change")
	runs := waitRuns(f.ada, a.ID, 1)
	if runs[0].Status != "failed" || !strings.Contains(runs[0].Error, "no longer fits") || len(runs[0].Steps) != 0 {
		t.Fatalf("run %+v", runs[0])
	}
	if got := logEntries(f); len(got) != 0 {
		t.Fatalf("a drifted automation wrote %+v", got)
	}
	// A rename still works; turning it off and on again is refused until
	// the actions are fixed.
	f.ada.ok(http.MethodPatch, url("automations", a.ID.String()), api.AutomationPatch{Name: ptr("Old notes"), Enabled: ptr(false)}, nil)
	f.ada.send(http.MethodPatch, url("automations", a.ID.String()), api.AutomationPatch{Enabled: ptr(true)}).
		wantStatus(http.StatusUnprocessableEntity)
}

func TestAutomationsRunWithTheOwnersCurrentRole(t *testing.T) {
	f := newAutomationFixture(t)
	eve := f.s.member(f.ws.ID, "eve@example.org", "Eve", authz.RoleEditor)
	a := createAutomation(eve, f.base.ID, api.AutomationInput{
		Name: "Eve's log", Enabled: true,
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &f.tasks.ID},
		Actions: []api.AutomationAction{{Type: "record.create", TableID: &f.log.ID, Values: values(f.entry, fixed("by Eve"))}},
	})
	eveID := userID(f.s, "eve@example.org")
	if a.OwnerID == nil || *a.OwnerID != eveID {
		t.Fatalf("owner %v, want Eve", a.OwnerID)
	}
	addRecords(f.ada, f.tasks, "One")
	if runs := waitRuns(f.ada, a.ID, 1); runs[0].Status != "succeeded" {
		t.Fatalf("run %+v", runs[0])
	}
	entries := logEntries(f)
	if len(entries) != 1 {
		t.Fatalf("log %+v", entries)
	}
	if h := recordHistory(f.ada, f.log.ID, entries[0].ID); h[0].Actor == nil || h[0].Actor.ID != eveID {
		t.Fatalf("the entry was written by %+v, want Eve", h[0].Actor)
	}

	// Eve becomes a viewer: her automation stops acting for her.
	if _, err := f.s.pool.Exec(t.Context(),
		`UPDATE deskdb.memberships SET role = 'viewer' WHERE user_id = $1 AND workspace_id = $2`, eveID, f.ws.ID); err != nil {
		t.Fatal(err)
	}
	addRecords(f.ada, f.tasks, "Two")
	runs := waitRuns(f.ada, a.ID, 2)
	if runs[0].Status != "failed" || !strings.Contains(runs[0].Error, "owner") {
		t.Fatalf("run %+v", runs[0])
	}
	if got := len(logEntries(f)); got != 1 {
		t.Fatalf("log has %d entries, want 1", got)
	}

	// Ada changes what it does and so becomes its owner; it runs again.
	f.ada.ok(http.MethodPatch, url("automations", a.ID.String()), api.AutomationPatch{
		Actions: &[]api.AutomationAction{{Type: "record.create", TableID: &f.log.ID, Values: values(f.entry, fixed("by Ada"))}},
	}, &a)
	if a.OwnerID == nil || *a.OwnerID == eveID {
		t.Fatalf("owner %v, want Ada", a.OwnerID)
	}
	addRecords(f.ada, f.tasks, "Three")
	if runs := waitRuns(f.ada, a.ID, 3); runs[0].Status != "succeeded" {
		t.Fatalf("run %+v", runs[0])
	}

	// A former member no longer sees the automation at all.
	if _, err := f.s.pool.Exec(t.Context(), `DELETE FROM deskdb.memberships WHERE user_id = $1`, eveID); err != nil {
		t.Fatal(err)
	}
	eve.send(http.MethodGet, url("automations", a.ID.String()), nil).wantStatus(http.StatusNotFound)
}

func TestAutomationChangesAreAudited(t *testing.T) {
	f := newAutomationFixture(t)
	a := createAutomation(f.ada, f.base.ID, api.AutomationInput{
		Name: "Audited", Enabled: true,
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &f.tasks.ID},
	})
	f.ada.ok(http.MethodPatch, url("automations", a.ID.String()), api.AutomationPatch{Enabled: ptr(false)}, nil)
	f.ada.ok(http.MethodPatch, url("automations", a.ID.String()), api.AutomationPatch{Name: ptr("Renamed")}, nil)
	f.ada.ok(http.MethodPatch, url("automations", a.ID.String()), api.AutomationPatch{Enabled: ptr(true)}, nil)

	var list []api.Automation
	f.ada.ok(http.MethodGet, url("bases", f.base.ID.String(), "automations"), nil, &list)
	if len(list) != 1 || list[0].Name != "Renamed" || !list[0].Enabled {
		t.Fatalf("list %+v", list)
	}
	f.ada.send(http.MethodDelete, url("automations", a.ID.String()), nil).wantStatus(http.StatusNoContent)
	f.ada.send(http.MethodGet, url("automations", a.ID.String()), nil).wantStatus(http.StatusNotFound)

	rows, err := f.s.pool.Query(t.Context(), `
		SELECT action FROM deskdb.audit_events WHERE object_type = 'automation' AND object_id = $1 ORDER BY id`, a.ID.String())
	if err != nil {
		t.Fatal(err)
	}
	var actions []string
	for rows.Next() {
		var action string
		if err := rows.Scan(&action); err != nil {
			t.Fatal(err)
		}
		actions = append(actions, action)
	}
	rows.Close()
	want := []string{"automation.create", "automation.enable", "automation.disable", "automation.update", "automation.enable", "automation.delete"}
	if strings.Join(actions, ",") != strings.Join(want, ",") {
		t.Fatalf("audit %v, want %v", actions, want)
	}
}

// One change may lead to a limited number of runs, whatever the automations
// fan out to. The runs over the budget are not started, and one failed run
// says so.
func TestAChainOfRunsHasABudget(t *testing.T) {
	const budget = 10
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.Automations.ChainBudget = budget })
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Ops")
	tasks := createTable(ada, base.ID, "Tasks")
	title := primary(ada, tasks)
	create := api.AutomationAction{Type: "record.create", TableID: &tasks.ID, Values: values(title, fixed("again"))}
	// Two records per run and four repeats: 31 runs without the budget.
	a := createAutomation(ada, base.ID, api.AutomationInput{
		Name: "Spawn", Enabled: true, LoopLimit: 3,
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &tasks.ID},
		Actions: []api.AutomationAction{create, create},
	})
	addRecords(ada, tasks, "first")
	s.settle()

	runs := automationRuns(ada, a.ID)
	var done, stopped int
	for _, r := range runs {
		switch {
		case r.Status == "succeeded":
			done++
		case r.Status == "failed" && strings.Contains(r.Error, "fan-out"):
			stopped++
		default:
			t.Fatalf("unexpected run %+v", r)
		}
	}
	if done != budget || stopped != 1 {
		t.Fatalf("%d runs succeeded and %d were stopped, want %d and 1", done, stopped, budget)
	}
	// The owner is told at once.
	items := inbox(ada, "").Items
	if len(items) != 1 || items[0].Kind != "automationFailed" || !strings.Contains(items[0].Excerpt, "fan-out") {
		t.Fatalf("inbox: %+v", items)
	}
}
