package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/pages"
	"github.com/Delogon/deskdb/internal/pages/blocks"
)

// The buttons of pages and their trigger (M8-P04).

func init() {
	// The cases share one button on a page of their own.
	button := func(f *roleFixture) pages.Page {
		for _, p := range listPages(f.ada, f.base.ID) {
			if p.Icon == "press" {
				return getPage(f.ada, p.ID)
			}
		}
		auto := createAutomation(f.ada, f.base.ID, api.AutomationInput{
			Name: f.name("Pressed"), Enabled: true,
			Trigger: api.AutomationTrigger{Type: "button.pressed"}, Actions: []api.AutomationAction{},
		})
		var p pages.Page
		f.ada.ok(http.MethodPost, url("bases", f.base.ID.String(), "pages"), pages.CreateInput{
			Name: f.name("Buttons"), Icon: "press",
			Document: &pages.Document{Version: 1, Blocks: []pages.Block{runButton("b1", auto.ID, nil, "")}},
		}, &p)
		return p
	}
	press := func(f *roleFixture, c *client) response {
		return c.send(http.MethodPost, pressPath(button(f).ID, "b1"), api.ButtonPressInput{})
	}
	roleCases = append(roleCases,
		roleCase{"pressButton", authz.ActionRecordWrite, press},
		roleCase{"getButtonPress", authz.ActionRecordWrite, func(f *roleFixture, c *client) response {
			// The state is its presser's alone, so c presses first. Who may
			// not press is refused before the run is looked for.
			run := uuid.New()
			if r := press(f, c); r.status == http.StatusAccepted {
				var out api.ButtonPress
				r.into(&out)
				run = out.RunID
			}
			return c.send(http.MethodGet, pressPath(button(f).ID, "b1")+"/"+run.String(), nil)
		}},
	)
	auditedBy["pressButton"] = audit.PageButtonPress
	auditReadOnly = append(auditReadOnly, "getButtonPress")
	// No token may press or ask after a press, whatever its capabilities.
	alsoNeeds["pressButton"] = []authz.Action{"a signed-in session"}
	alsoNeeds["getButtonPress"] = []authz.Action{"a signed-in session"}
}

func pressPath(pageID uuid.UUID, blockID string) string {
	return url("pages", pageID.String(), "blocks", blockID, "press")
}

// runButton is a button that runs an automation, on the records of a table
// when record names a variable.
func runButton(id string, automationID uuid.UUID, tableID *uuid.UUID, record string) pages.Block {
	y := int(id[1] - '0')
	return pageBlock(id, "button", y, blocks.ButtonProps{Label: "Go", TableID: tableID, Record: record,
		Action: blocks.ButtonAction{Type: "run_automation", AutomationID: &automationID}})
}

type pressFixture struct {
	*automationFixture
	editor, viewer *client
	record         api.Record
	auto           api.Automation
	page           pages.Page
}

// newPressFixture has a page whose button b1 runs an automation that marks
// the selected task and writes a log entry.
func newPressFixture(t *testing.T) *pressFixture {
	f := &pressFixture{automationFixture: newAutomationFixture(t)}
	f.editor = f.s.member(f.ws.ID, "eve@example.org", "Eve", authz.RoleEditor)
	f.viewer = f.s.member(f.ws.ID, "vic@example.org", "Vic", authz.RoleViewer)
	f.record = addRecords(f.ada, f.tasks, "Ship")[0]
	f.auto = createAutomation(f.ada, f.base.ID, api.AutomationInput{
		Name: "Finish", Enabled: true,
		Trigger: api.AutomationTrigger{Type: "button.pressed", TableID: &f.tasks.ID},
		Actions: []api.AutomationAction{
			{Type: "record.update", TableID: &f.tasks.ID, RecordID: ptr(ref("trigger.record.id")),
				Values: values(f.status, fixed("done"))},
			{Type: "record.create", TableID: &f.log.ID, Values: values(
				f.entry, template("{{trigger.record.values."+f.title.ID.String()+"}}"),
				f.note, template("by {{trigger.pressedBy}} on {{trigger.page}}"))},
		},
	})
	f.page = f.buttonPage("Desk", runButton("b1", f.auto.ID, &f.tasks.ID, "task"))
	return f
}

func (f *pressFixture) buttonPage(name string, list ...pages.Block) pages.Page {
	f.s.t.Helper()
	var p pages.Page
	f.ada.ok(http.MethodPost, url("bases", f.base.ID.String(), "pages"), pages.CreateInput{Name: name,
		Document: &pages.Document{Version: 1, Blocks: list,
			Variables: []pages.Variable{{Name: "task", Type: "record", TableID: &f.tasks.ID}}}}, &p)
	return p
}

func (f *pressFixture) press(c *client, blockID string) response {
	f.s.t.Helper()
	return c.send(http.MethodPost, pressPath(f.page.ID, blockID), api.ButtonPressInput{RecordID: &f.record.ID})
}

func pressed(r response) api.ButtonPress {
	r.wantStatus(http.StatusAccepted)
	var out api.ButtonPress
	r.into(&out)
	return out
}

func TestAButtonRunsItsAutomationAsItsOwner(t *testing.T) {
	f := newPressFixture(t)
	// The editor may not change the field the automation sets.
	f.ada.ok(http.MethodPut, url("tables", f.tasks.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"},
		Fields: []api.FieldAccessRule{{FieldID: f.status.ID, Access: api.RoleFieldAccess{Editor: "hide", Commenter: "edit", Viewer: "edit"}}},
	}, nil)
	// An automation on changes of the same table, which changes the record
	// again: the loop guard lets it run once for the press.
	again := createAutomation(f.ada, f.base.ID, api.AutomationInput{
		Name: "Count", Enabled: true,
		Trigger: api.AutomationTrigger{Type: "record.updated", TableID: &f.tasks.ID},
		Actions: []api.AutomationAction{{Type: "record.update", TableID: &f.tasks.ID,
			RecordID: ptr(ref("trigger.record.id")), Values: values(f.count, fixed(7))}},
	})

	out := pressed(f.press(f.editor, "b1"))
	if out.Status != "queued" || out.Message != "" {
		t.Fatalf("press answered %+v", out)
	}
	runs := waitRuns(f.ada, f.auto.ID, 1)
	f.s.settle()
	if len(waitRuns(f.ada, again.ID, 1)) != 1 {
		t.Fatal("the loop guard did not hold")
	}
	editorID := userID(f.s, "eve@example.org")
	trigger := runs[0].Trigger
	if runs[0].ID != out.RunID || runs[0].Status != "succeeded" || trigger["pressedBy"] != editorID.String() ||
		trigger["page"] != f.page.ID.String() || trigger["blockId"] != "b1" {
		t.Fatalf("run %+v", runs[0])
	}
	got := query(f.ada, f.tasks.ID, api.RecordsQuery{}).Records[0].Values
	if got[f.status.ID.String()] != "done" {
		t.Fatalf("record %v", got)
	}
	entries := logEntries(f.automationFixture)
	want := "by " + editorID.String() + " on " + f.page.ID.String()
	if len(entries) != 1 || entries[0].Values[f.entry.ID.String()] != "Ship" || entries[0].Values[f.note.ID.String()] != want {
		t.Fatalf("log %+v", entries)
	}

	// The presser gets the state and nothing else of the run.
	state := f.editor.send(http.MethodGet, pressPath(f.page.ID, "b1")+"/"+out.RunID.String(), nil)
	state.wantStatus(http.StatusOK)
	if body := string(state.body); !strings.Contains(body, `"succeeded"`) || strings.Contains(body, "Ship") || strings.Contains(body, "trigger") {
		t.Fatalf("state %s", body)
	}
	// It is theirs alone, and belongs to the button.
	f.ada.send(http.MethodGet, pressPath(f.page.ID, "b1")+"/"+out.RunID.String(), nil).wantStatus(http.StatusNotFound)
	f.viewer.send(http.MethodGet, pressPath(f.page.ID, "b1")+"/"+out.RunID.String(), nil).wantStatus(http.StatusForbidden)

	if n := f.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'page.button_press' AND actor_id = $1
		AND object_id = $2 AND details->>'blockId' = 'b1' AND details->>'action' = 'run_automation'
		AND details::text NOT LIKE '%Ship%'`, editorID, f.page.ID.String()); n != 1 {
		t.Fatalf("%d audit events", n)
	}

	// A test run of the automation takes a sample record.
	var test api.AutomationRun
	f.ada.ok(http.MethodPost, url("automations", f.auto.ID.String(), "test"), api.AutomationTestInput{}, &test)
	if test.Status != "succeeded" {
		t.Fatalf("test run %+v", test)
	}
}

func TestPressingAButtonIsRefused(t *testing.T) {
	f := newPressFixture(t)
	missingPage := f.editor.send(http.MethodPost, pressPath(uuid.New(), "b1"), api.ButtonPressInput{})
	missingPage.wantStatus(http.StatusNotFound)
	missingButton := f.press(f.editor, "b9")
	missingButton.wantStatus(http.StatusNotFound)
	same := func(got, want response) {
		t.Helper()
		if got.status != want.status || detailOf(got) != detailOf(want) {
			t.Errorf("answered %d %s, a missing one answers %d %s", got.status, got.body, want.status, want.body)
		}
	}

	f.press(f.viewer, "b1").wantStatus(http.StatusForbidden)
	stranger := f.s.stranger("sam@example.org", "Sam")
	same(f.press(stranger, "b1"), missingPage)

	// A draft of somebody else.
	f.ada.ok(http.MethodPatch, pagePath(f.page.ID), map[string]any{"access": "draft"}, nil)
	same(f.press(f.editor, "b1"), missingPage)
	f.ada.ok(http.MethodPatch, pagePath(f.page.ID), map[string]any{"access": "base"}, nil)

	// The request names nothing but the record.
	f.editor.send(http.MethodPost, pressPath(f.page.ID, "b1"), map[string]any{"automationId": f.auto.ID}).
		wantStatus(http.StatusUnprocessableEntity)
	f.editor.send(http.MethodPost, pressPath(f.page.ID, "b1"), map[string]any{"tableId": f.log.ID}).
		wantStatus(http.StatusUnprocessableEntity)
	// No record, a record of nowhere, and a record of another table.
	f.editor.send(http.MethodPost, pressPath(f.page.ID, "b1"), api.ButtonPressInput{}).wantStatus(http.StatusUnprocessableEntity)
	other := addRecords(f.ada, f.log, "Old")[0]
	for _, id := range []uuid.UUID{uuid.New(), other.ID} {
		f.editor.send(http.MethodPost, pressPath(f.page.ID, "b1"), api.ButtonPressInput{RecordID: &id}).
			wantStatus(http.StatusNotFound)
	}

	// Never with an API token.
	created := createGrantToken(f.ada, "bot", api.TokenGrant{WorkspaceID: f.ws.ID,
		Capabilities: []string{"read", "records", "schema", "delete", "manage"}})
	bot := &client{t: t, base: f.s.url, http: &http.Client{Transport: &recordingTransport{token: created.Secret}}}
	if r := f.press(bot, "b1"); r.status != http.StatusForbidden || !strings.Contains(string(r.body), "token") {
		t.Fatalf("a token pressed: %d %s", r.status, r.body)
	}

	// The automation: off, about another button, another table, another
	// trigger, or gone.
	patch := func(body map[string]any) {
		t.Helper()
		f.ada.ok(http.MethodPatch, url("automations", f.auto.ID.String()), body, nil)
	}
	patch(map[string]any{"enabled": false})
	f.press(f.editor, "b1").wantStatus(http.StatusConflict)
	patch(map[string]any{"enabled": true, "trigger": api.AutomationTrigger{
		Type: "button.pressed", TableID: &f.tasks.ID, PageID: &f.page.ID, BlockID: "b2"}})
	f.press(f.editor, "b1").wantStatus(http.StatusConflict)
	patch(map[string]any{"trigger": api.AutomationTrigger{
		Type: "button.pressed", TableID: &f.tasks.ID, PageID: &f.page.ID, BlockID: "b1"}})
	pressed(f.press(f.editor, "b1"))
	logger := createAutomation(f.ada, f.base.ID, api.AutomationInput{Name: "Other", Enabled: true,
		Trigger: api.AutomationTrigger{Type: "button.pressed", TableID: &f.log.ID}, Actions: []api.AutomationAction{}})
	written := createAutomation(f.ada, f.base.ID, api.AutomationInput{Name: "Written", Enabled: true,
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &f.log.ID}, Actions: []api.AutomationAction{}})
	for _, id := range []uuid.UUID{logger.ID, written.ID, uuid.New()} {
		p := getPage(f.ada, f.page.ID)
		block := runButton("b1", id, &f.tasks.ID, "task")
		p.Document.Blocks = []pages.Block{block}
		if _, err := f.s.pool.Exec(context.Background(), `UPDATE deskdb.pages SET document = $2 WHERE id = $1`,
			p.ID, toJSON(p.Document)); err != nil {
			t.Fatal(err)
		}
		f.press(f.editor, "b1").wantStatus(http.StatusConflict)
	}

	// A button on a table hidden from the person is like none at all.
	f.ada.ok(http.MethodPut, url("tables", f.tasks.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "hide", Commenter: "hide", Viewer: "hide"}, Fields: []api.FieldAccessRule{}}, nil)
	same(f.press(f.editor, "b1"), missingButton)
}

// detailOf is the sentence of a refusal, without what differs between requests.
func detailOf(r response) string {
	var body struct{ Title, Detail string }
	r.into(&body)
	return body.Title + ": " + body.Detail
}

func TestAPressSaysOnlyThatItFailedAndIsRateLimited(t *testing.T) {
	f := newPressFixture(t)
	broken := createAutomation(f.ada, f.base.ID, api.AutomationInput{Name: "Broken", Enabled: true,
		Trigger: api.AutomationTrigger{Type: "button.pressed"},
		Actions: []api.AutomationAction{{Type: "record.delete", TableID: &f.log.ID, RecordID: ptr(fixed(uuid.NewString()))}}})
	p := f.buttonPage("Broken", runButton("b1", broken.ID, nil, ""))
	out := pressed(f.editor.send(http.MethodPost, pressPath(p.ID, "b1"), api.ButtonPressInput{}))
	waitRuns(f.ada, broken.ID, 1)
	var state api.ButtonPress
	f.editor.ok(http.MethodGet, pressPath(p.ID, "b1")+"/"+out.RunID.String(), nil, &state)
	if state.Status != "failed" || state.Message != "The automation failed. Its owner can see why in its run history." {
		t.Fatalf("state %+v", state)
	}

	for range 9 {
		pressed(f.editor.send(http.MethodPost, pressPath(p.ID, "b1"), api.ButtonPressInput{}))
	}
	f.editor.send(http.MethodPost, pressPath(p.ID, "b1"), api.ButtonPressInput{}).wantStatus(http.StatusTooManyRequests)
	// Each person and each button has a count of its own.
	pressed(f.ada.send(http.MethodPost, pressPath(p.ID, "b1"), api.ButtonPressInput{}))
	pressed(f.press(f.editor, "b1"))
}
