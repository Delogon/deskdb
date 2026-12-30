package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/authz"
	detecthealth "github.com/Delogon/deskdb/internal/detect/health"
	"github.com/Delogon/deskdb/internal/tablehealth"
)

// Suggested automations (M8-P19, docs/AUTOMATIONS.md).

func suggestionPath(baseID, tableID uuid.UUID, key string) string {
	return url("bases", baseID.String(), "tables", tableID.String(), "automation-suggestions", key)
}

// storeSuggestion writes a suggestion as the daily job would: "give new
// records a default" for a checkbox of the fixture's table, which has none
// when it returns. One field serves every case: a base holds only so many
// tables.
func storeSuggestion(f *roleFixture, key string) (api.Table, api.Field) {
	owner := f.members[authz.RoleOwner]
	t := getTable(owner, f.table.ID)
	var field api.Field
	for _, x := range t.Fields {
		if x.Name == "Suggested" {
			field = x
		}
	}
	if field.ID == uuid.Nil {
		field = addField(owner, t.ID, "Suggested", "checkbox", nil)
	}
	// Written directly: a change through the API would be the audited action
	// of the cases themselves.
	setDefault(f, field.ID, nil)
	if _, err := f.s.pool.Exec(context.Background(), `INSERT INTO deskdb.automation_suggestions (table_id, key, pattern, data)
		VALUES ($1, $2, 'default', $3) ON CONFLICT DO NOTHING`, t.ID, key+field.ID.String()[24:],
		`{"pattern":"default","field":"`+field.ID.String()+`","set":"value","value":"true","cases":20,"total":20,"recent":0}`); err != nil {
		f.s.t.Fatal(err)
	}
	return t, field
}

func setDefault(f *roleFixture, fieldID uuid.UUID, value any) {
	if _, err := f.s.pool.Exec(context.Background(), `UPDATE deskdb.fields SET default_value = $2 WHERE id = $1`, fieldID, value); err != nil {
		f.s.t.Fatal(err)
	}
}

func storedKey(field api.Field, key string) string { return key + field.ID.String()[24:] }

func init() {
	roleCases = append(roleCases,
		roleCase{"previewAutomationSuggestion", authz.ActionAutomationManage, func(f *roleFixture, c *client) response {
			t, field := storeSuggestion(f, "k1")
			return c.send(http.MethodGet, suggestionPath(f.base.ID, t.ID, storedKey(field, "k1")), nil)
		}},
		roleCase{"acceptAutomationSuggestion", authz.ActionAutomationManage, func(f *roleFixture, c *client) response {
			t, field := storeSuggestion(f, "k2")
			return c.send(http.MethodPost, suggestionPath(f.base.ID, t.ID, storedKey(field, "k2"))+"/accept", detecthealth.AutomationAccept{Name: "x"})
		}},
		roleCase{"undoAutomationSuggestion", authz.ActionAutomationManage, func(f *roleFixture, c *client) response {
			t, field := storeSuggestion(f, "k3")
			setDefault(f, field.ID, "true")
			return c.send(http.MethodPost, suggestionPath(f.base.ID, t.ID, storedKey(field, "k3"))+"/undo", nil)
		}},
	)
	auditReadOnly = append(auditReadOnly, "previewAutomationSuggestion")
	auditedBy["acceptAutomationSuggestion"] = audit.FieldUpdate
	auditedBy["undoAutomationSuggestion"] = audit.FieldUpdate
	alsoNeeds["acceptAutomationSuggestion"] = []authz.Action{authz.ActionSchemaEdit}
	alsoNeeds["undoAutomationSuggestion"] = []authz.Action{authz.ActionSchemaEdit}
}

type suggestFixture struct {
	t                                       *testing.T
	s                                       *server
	ada                                     *client
	adaID                                   uuid.UUID
	ws                                      api.WorkspaceInfo
	base                                    api.Base
	tasks                                   api.Table
	title, status, completed, due, assignee api.Field
	priority                                api.Field
	todo, done, low                         string
}

func suggestOptionIDs(t *testing.T, f api.Field) []string {
	t.Helper()
	raw, err := json.Marshal(f.Options)
	if err != nil {
		t.Fatal(err)
	}
	var o struct{ Options []struct{ ID string } }
	if err := json.Unmarshal(raw, &o); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, x := range o.Options {
		out = append(out, x.ID)
	}
	return out
}

func newSuggestFixture(t *testing.T) *suggestFixture {
	t.Helper()
	s := start(t)
	ada, ws := s.admin()
	f := &suggestFixture{t: t, s: s, ada: ada, ws: ws, adaID: ada.session().User.ID}
	f.base = createBase(ada, ws.ID, "Work")
	f.tasks = createTable(ada, f.base.ID, "Tasks")
	f.title = primary(ada, f.tasks)
	sel := func(names ...string) map[string]any {
		var opts []any
		for _, n := range names {
			opts = append(opts, map[string]any{"name": n})
		}
		return map[string]any{"options": opts}
	}
	f.status = addField(ada, f.tasks.ID, "Stage", "singleSelect", sel("Todo", "Done"))
	f.priority = addField(ada, f.tasks.ID, "Priority", "singleSelect", sel("Low", "High"))
	f.completed = addField(ada, f.tasks.ID, "Completed on", "date", nil)
	f.due = addField(ada, f.tasks.ID, "Due date", "date", nil)
	f.assignee = addField(ada, f.tasks.ID, "Assignee", "collaborator", nil)
	f.todo, f.done = suggestOptionIDs(t, f.status)[0], suggestOptionIDs(t, f.status)[1]
	f.low = suggestOptionIDs(t, f.priority)[0]
	return f
}

// entry writes one history entry, as a person's write at that time.
func (f *suggestFixture) entry(record uuid.UUID, actor any, ago time.Duration, action, source string, changes map[*api.Field]any) {
	f.t.Helper()
	list := []map[string]any{}
	for field, v := range changes {
		list = append(list, map[string]any{"f": field.ID, "t": field.Type, "n": v})
	}
	raw, err := json.Marshal(list)
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.s.pool.Exec(context.Background(), `
		INSERT INTO deskdb.record_history (workspace_id, table_id, record_id, action, source, actor_id, changes, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, now() - $8 * interval '1 second')`,
		f.ws.ID, f.tasks.ID, record, action, source, actor, raw, ago.Seconds()); err != nil {
		f.t.Fatal(err)
	}
}

func (f *suggestFixture) clearHistory() {
	f.t.Helper()
	if _, err := f.s.pool.Exec(context.Background(), `DELETE FROM deskdb.record_history WHERE table_id = $1`, f.tasks.ID); err != nil {
		f.t.Fatal(err)
	}
}

func (f *suggestFixture) run() {
	f.t.Helper()
	if _, err := f.s.app.AutomationSuggestions.RunBase(context.Background(), f.base.ID); err != nil {
		f.t.Fatal(err)
	}
}

// suggested are the findings of suggested automations c sees, by pattern.
func (f *suggestFixture) suggested(c *client) map[string]tablehealth.FindingView {
	f.t.Helper()
	var h tablehealth.TableHealth
	c.ok(http.MethodGet, url("bases", f.base.ID.String(), "tables", f.tasks.ID.String(), "health"), nil, &h)
	out := map[string]tablehealth.FindingView{}
	for _, v := range h.Findings {
		if strings.HasPrefix(v.Kind, detecthealth.FindingAutomation) && !v.Dismissed {
			name := v.Evidence["pattern"].(string)
			if field, ok := v.Evidence["field"].(string); ok {
				name += " " + field
			}
			out[name] = v
		}
	}
	return out
}

func (f *suggestFixture) key(v tablehealth.FindingView) string {
	return strings.TrimPrefix(v.Kind, detecthealth.FindingAutomation)
}

func (f *suggestFixture) accept(c *client, v tablehealth.FindingView) detecthealth.AutomationAccepted {
	f.t.Helper()
	var out detecthealth.AutomationAccepted
	c.ok(http.MethodPost, suggestionPath(f.base.ID, f.tasks.ID, f.key(v))+"/accept",
		detecthealth.AutomationAccept{Name: "Suggested " + v.Evidence["pattern"].(string)}, &out)
	return out
}

func TestSuggestedAutomations(t *testing.T) {
	f := newSuggestFixture(t)
	today := time.Now().UTC().Format(time.DateOnly)
	yesterday := time.Now().UTC().AddDate(0, 0, -2).Format(time.DateOnly)
	var inputs []api.RecordInput
	for i := range 24 {
		values := map[string]any{f.title.ID.String(): "Task " + string(rune('A'+i)), f.status.ID.String(): f.todo}
		if i < 12 {
			values[f.due.ID.String()] = yesterday
			values[f.assignee.ID.String()] = f.adaID
		}
		inputs = append(inputs, api.RecordInput{Values: values})
	}
	records := addRecordsWith(f.ada, f.tasks.ID, inputs)
	f.clearHistory()

	// 24 new records, each given the priority "Low" by hand within a minute.
	for _, r := range records {
		f.entry(r.ID, f.adaID, 3*time.Hour, "create", "web", map[*api.Field]any{&f.status: f.todo})
		f.entry(r.ID, f.adaID, 3*time.Hour-time.Minute, "update", "web", map[*api.Field]any{&f.priority: f.low})
	}
	// Twelve times Done, then the completion date.
	for _, r := range records[12:] {
		f.entry(r.ID, f.adaID, time.Hour, "update", "web", map[*api.Field]any{&f.status: f.done})
		f.entry(r.ID, f.adaID, time.Hour-time.Minute, "update", "web", map[*api.Field]any{&f.completed: today})
		// What an automation or an import does is nobody's habit.
		f.entry(r.ID, f.adaID, time.Hour-time.Minute, "update", "automation", map[*api.Field]any{&f.due: today})
	}
	f.run()

	got := f.suggested(f.ada)
	follow, hasFollow := got["followup Completed on"]
	def, hasDefault := got["default Priority"]
	reminder, hasReminder := got["reminder"]
	if !hasFollow || !hasDefault || !hasReminder {
		t.Fatalf("suggestions: %+v", got)
	}
	if _, ok := got["followup Due date"]; ok {
		t.Errorf("an automation's write was taken for a habit: %+v", got)
	}
	if follow.Evidence["cases"] != float64(12) || follow.Evidence["total"] != float64(12) || follow.Evidence["set"] != "today" ||
		follow.Evidence["triggerValue"] != "Done" {
		t.Errorf("follow-up: %+v", follow.Evidence)
	}
	if def.Evidence["asDefault"] != true || def.Evidence["value"] != "Low" {
		t.Errorf("default: %+v", def.Evidence)
	}
	if reminder.Evidence["cases"] != float64(12) || reminder.Evidence["assigneeField"] != "Assignee" {
		t.Errorf("reminder: %+v", reminder.Evidence)
	}

	// The dry run: the count, and five records.
	var preview detecthealth.AutomationPreview
	f.ada.ok(http.MethodGet, suggestionPath(f.base.ID, f.tasks.ID, f.key(follow)), nil, &preview)
	if preview.Count != 12 || len(preview.Records) != 5 || !strings.HasPrefix(preview.Records[0].Label, "Task ") {
		t.Errorf("preview: %+v", preview)
	}

	// Only people who may manage automations get them.
	viewer := f.s.member(f.ws.ID, "viewer@example.org", "Vera", authz.RoleViewer)
	if seen := f.suggested(viewer); len(seen) != 0 {
		t.Errorf("a viewer got %+v", seen)
	}
	viewer.send(http.MethodGet, suggestionPath(f.base.ID, f.tasks.ID, f.key(follow)), nil).wantStatus(http.StatusForbidden)

	// A field hidden from a role leaves out what is about it.
	editor := f.s.member(f.ws.ID, "editor@example.org", "Ed", authz.RoleEditor)
	access := api.TableAccessRequest{Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"}}
	hidden := access
	hidden.Fields = []api.FieldAccessRule{{FieldID: f.completed.ID, Access: api.RoleFieldAccess{Editor: "hide", Commenter: "hide", Viewer: "hide"}}}
	f.ada.ok(http.MethodPut, url("tables", f.tasks.ID.String(), "permissions"), hidden, nil)
	seen := f.suggested(editor)
	if _, ok := seen["followup Completed on"]; ok || len(seen) == 0 {
		t.Errorf("an editor without the field got %+v", seen)
	}
	editor.send(http.MethodGet, suggestionPath(f.base.ID, f.tasks.ID, f.key(follow)), nil).wantStatus(http.StatusNotFound)
	editor.send(http.MethodPost, suggestionPath(f.base.ID, f.tasks.ID, f.key(follow))+"/accept",
		detecthealth.AutomationAccept{Name: "x"}).wantStatus(http.StatusNotFound)
	access.Fields = []api.FieldAccessRule{{FieldID: f.completed.ID, Access: api.RoleFieldAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"}}}
	f.ada.ok(http.MethodPut, url("tables", f.tasks.ID.String(), "permissions"), access, nil)

	// Accepting makes an automation that is off and the accepter's.
	accepted := f.accept(editor, follow)
	var a api.Automation
	editor.ok(http.MethodGet, url("automations", accepted.AutomationID.String()), nil, &a)
	if a.Enabled || *a.OwnerID != editor.session().User.ID || a.Trigger.Type != "record.updated" {
		t.Fatalf("accepted: %+v", a)
	}
	if _, ok := f.suggested(f.ada)["followup Completed on"]; ok {
		t.Error("an accepted suggestion is still suggested")
	}
	// Turned on, it does what was done by hand.
	f.ada.ok(http.MethodPatch, url("automations", a.ID.String()), api.AutomationPatch{Enabled: ptr(true)}, nil)
	updateRecords(f.ada, f.tasks.ID, api.RecordPatch{ID: records[0].ID, Values: map[string]any{f.status.ID.String(): f.done}})
	if runs := waitRuns(f.ada, a.ID, 1); runs[0].Status != "succeeded" {
		t.Fatalf("run: %+v", runs[0])
	}
	if got := f.record(records[0].ID).Values[f.completed.ID.String()]; got != today {
		t.Errorf("completed on: %v", got)
	}

	// The reminder runs once for each record that is due and not done.
	accepted = f.accept(f.ada, reminder)
	a = api.Automation{}
	f.ada.ok(http.MethodGet, url("automations", accepted.AutomationID.String()), nil, &a)
	if a.Enabled || a.Trigger.DueFieldID == nil {
		t.Fatalf("reminder: %+v", a)
	}
	f.ada.ok(http.MethodPatch, url("automations", a.ID.String()), api.AutomationPatch{Enabled: ptr(true)}, nil)
	if _, err := f.s.pool.Exec(context.Background(), `UPDATE deskdb.automations SET next_run_at = now() WHERE id = $1`, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.s.app.Automations.FireSchedules(context.Background()); err != nil {
		t.Fatal(err)
	}
	// records[0] is done now: eleven of the twelve due ones.
	for _, run := range waitRuns(f.ada, a.ID, 11) {
		if run.Status != "succeeded" {
			t.Fatalf("reminder run: %+v", run)
		}
	}

	// The default is a change of the field, which can be undone.
	accepted = f.accept(f.ada, def)
	if accepted.FieldID == nil || *accepted.FieldID != f.priority.ID {
		t.Fatalf("default: %+v", accepted)
	}
	if v := addRecords(f.ada, f.tasks, "With default")[0].Values[f.priority.ID.String()]; v != f.low {
		t.Errorf("default value: %v", v)
	}
	f.ada.send(http.MethodPost, suggestionPath(f.base.ID, f.tasks.ID, f.key(def))+"/undo", nil).wantStatus(http.StatusNoContent)
	if v, ok := addRecords(f.ada, f.tasks, "Without")[0].Values[f.priority.ID.String()]; ok && v != nil {
		t.Errorf("after undo: %v", v)
	}

	// Dismissing one pattern holds over the next run and leaves the others.
	f.ada.ok(http.MethodPost, url("bases", f.base.ID.String(), "tables", f.tasks.ID.String(), "health", "dismissals"),
		tablehealth.DismissRequest{Kind: def.Kind}, nil)
	f.run()
	if _, ok := f.suggested(f.ada)["default Priority"]; ok {
		t.Error("a dismissed suggestion came back")
	}
}

func (f *suggestFixture) record(id uuid.UUID) api.Record {
	f.t.Helper()
	var r api.Record
	f.ada.ok(http.MethodGet, url("tables", f.tasks.ID.String(), "records", id.String()), nil, &r)
	return r
}

func TestSuggestedFormNotification(t *testing.T) {
	f := newSuggestFixture(t)
	var form api.View
	f.ada.ok(http.MethodPost, url("tables", f.tasks.ID.String(), "views"), map[string]any{"name": "Requests", "kind": "form"}, &form)
	for range 12 {
		r := uuid.New()
		f.entry(r, nil, 5*time.Hour, "create", "form", map[*api.Field]any{&f.title: "x"})
		f.entry(r, f.adaID, 5*time.Hour-20*time.Minute, "update", "web", map[*api.Field]any{&f.status: f.todo})
	}
	f.run()
	v, ok := f.suggested(f.ada)["form"]
	if !ok || v.Evidence["cases"] != float64(12) || v.Evidence["people"] != float64(1) {
		t.Fatalf("form suggestion: %+v", f.suggested(f.ada))
	}
	var preview detecthealth.AutomationPreview
	f.ada.ok(http.MethodGet, suggestionPath(f.base.ID, f.tasks.ID, f.key(v)), nil, &preview)
	if len(preview.Recipients) != 1 || preview.Recipients[0].ID != f.adaID {
		t.Errorf("recipients: %+v", preview)
	}
	accepted := f.accept(f.ada, v)
	var a api.Automation
	f.ada.ok(http.MethodGet, url("automations", accepted.AutomationID.String()), nil, &a)
	if a.Enabled || a.Trigger.Type != "form.submitted" || *a.Trigger.ViewID != form.ID {
		t.Fatalf("automation: %+v", a)
	}
}

// A million entries: the job reads the newest 200,000 of the base and no more.
func TestSuggestedAutomationsStayWithinTheHistoryBound(t *testing.T) {
	f := newSuggestFixture(t)
	if _, err := f.s.pool.Exec(context.Background(), `
		INSERT INTO deskdb.record_history (workspace_id, table_id, record_id, action, source, actor_id, changes, created_at)
		SELECT $1, $2, md5((i % 1000)::text)::uuid, 'update', 'web', $3, '[]'::jsonb, now() - interval '1 hour' + i * interval '1 millisecond'
		FROM generate_series(1, 1000000) i`, f.ws.ID, f.tasks.ID, f.adaID); err != nil {
		t.Fatal(err)
	}
	n, err := f.s.app.AutomationSuggestions.RunBase(context.Background(), f.base.ID)
	if err != nil {
		t.Fatal(err)
	}
	if n != 200_000 {
		t.Fatalf("read %d entries, want 200000", n)
	}
}
