package integration

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/pages"
	"github.com/Delogon/deskdb/internal/pages/blocks"
)

// The button block (M8-P09): whether each viewer can press it, and what
// copies of a page do with the values it writes.

func button(id string, y int, p blocks.ButtonProps) pages.Block { return pageBlock(id, "button", y, p) }

func buttonState(t *testing.T, c *client, pageID uuid.UUID, id string) (blocks.ButtonData, string) {
	t.Helper()
	answer := pageData(c, pageID, nil)
	var out struct {
		OK   bool
		Code string
		blocks.ButtonData
	}
	raw := answer.Blocks[id]
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("block %s: %v: %s", id, err, answer.body)
	}
	if !out.OK {
		return out.ButtonData, out.Code
	}
	return out.ButtonData, out.Blocked
}

func TestAButtonSaysWhetherItCanBePressed(t *testing.T) {
	f := newAutomationFixture(t)
	editor := f.s.member(f.ws.ID, "eve@example.org", "Eve", authz.RoleEditor)
	viewer := f.s.member(f.ws.ID, "vic@example.org", "Vic", authz.RoleViewer)
	auto := createAutomation(f.ada, f.base.ID, api.AutomationInput{
		Name: "Finish", Enabled: true,
		Trigger: api.AutomationTrigger{Type: "button.pressed", TableID: &f.tasks.ID}, Actions: []api.AutomationAction{},
	})
	create := func(values ...blocks.ButtonValue) blocks.ButtonProps {
		return blocks.ButtonProps{Label: "New", TableID: &f.tasks.ID, Action: blocks.ButtonAction{Type: "create_record", Values: values}}
	}
	run := blocks.ButtonProps{Label: "Run", TableID: &f.tasks.ID, Record: "task",
		Action: blocks.ButtonAction{Type: "run_automation", AutomationID: &auto.ID}}
	var page pages.Page
	f.ada.ok(http.MethodPost, url("bases", f.base.ID.String(), "pages"), pages.CreateInput{Name: "Desk",
		Document: &pages.Document{Version: 1,
			Variables: []pages.Variable{{Name: "task", Type: "record", TableID: &f.tasks.ID}},
			Blocks: []pages.Block{
				button("b1", 0, create(blocks.ButtonValue{FieldID: f.title.ID, Value: "New"},
					blocks.ButtonValue{FieldID: f.status.ID, Value: "open"})),
				button("b2", 1, run),
				button("b3", 2, blocks.ButtonProps{Label: "All", Action: blocks.ButtonAction{Type: "set_variable", Variable: "task"}}),
			}}}, &page)

	want := func(who string, c *client, id, blocked string) blocks.ButtonData {
		t.Helper()
		data, got := buttonState(t, c, page.ID, id)
		if got != blocked {
			t.Errorf("%s %s: blocked %q, want %q", who, id, got, blocked)
		}
		return data
	}
	want("editor", editor, "b1", "")
	want("viewer", viewer, "b1", blocks.ButtonNoWrite)
	want("viewer", viewer, "b2", blocks.ButtonNoWrite)
	want("viewer", viewer, "b3", "")
	// The server refuses the writes, whatever the app shows.
	viewer.send(http.MethodPost, url("tables", f.tasks.ID.String(), "records"),
		map[string]any{"records": []any{map[string]any{"values": map[string]any{f.title.ID.String(): "x"}}}}).wantStatus(http.StatusForbidden)
	viewer.send(http.MethodPost, pressPath(page.ID, "b2"), api.ButtonPressInput{}).wantStatus(http.StatusForbidden)

	// Only who may edit the page learns what the button runs.
	if got := want("admin", f.ada, "b2", ""); got.Automation == nil || got.Automation.Name != "Finish" || got.Automation.Owner == "" {
		t.Errorf("the admin gets %+v", got.Automation)
	}
	if got := want("viewer", viewer, "b2", blocks.ButtonNoWrite); got.Automation != nil {
		t.Errorf("a viewer gets %+v", got.Automation)
	}

	rules := func(table string, fields ...api.FieldAccessRule) {
		f.ada.ok(http.MethodPut, url("tables", f.tasks.ID.String(), "permissions"), api.TableAccessRequest{
			Access: api.RoleTableAccess{Editor: table, Commenter: "edit", Viewer: "edit"}, Fields: fields,
		}, nil)
	}
	only := func(access string) api.FieldAccessRule {
		return api.FieldAccessRule{FieldID: f.status.ID, Access: api.RoleFieldAccess{Editor: access, Commenter: "edit", Viewer: "edit"}}
	}
	rules("edit", only("read_only"))
	want("editor", editor, "b1", blocks.ButtonReadOnly)
	// A hidden field leaves the document with one value fewer, and the server
	// says so: the app writes nothing.
	rules("edit", only("hide"))
	data := want("editor", editor, "b1", blocks.ButtonUnavailable)
	var narrowed blocks.ButtonProps
	if err := json.Unmarshal(getPage(editor, page.ID).Document.Blocks[0].Props, &narrowed); err != nil {
		t.Fatal(err)
	}
	if data.Values != 2 || len(narrowed.Action.Values) != 1 {
		t.Errorf("values %d, narrowed %+v", data.Values, narrowed.Action.Values)
	}
	rules("hide")
	want("editor", editor, "b1", pages.DataNotAvailable)
	rules("edit")

	auto.Enabled = false
	f.ada.ok(http.MethodPatch, url("automations", auto.ID.String()), map[string]any{"enabled": false}, nil)
	want("editor", editor, "b2", blocks.ButtonAutomationOff)
	f.ada.send(http.MethodDelete, url("automations", auto.ID.String()), nil).wantStatus(http.StatusNoContent)
	want("editor", editor, "b2", blocks.ButtonBadAutomation)
	f.ada.send(http.MethodDelete, url("fields", f.status.ID.String()), nil).wantStatus(http.StatusNoContent)
	want("admin", f.ada, "b1", blocks.ButtonUnavailable)
}

// A copy keeps option ids, gives records their new ids, and says what has to
// be chosen again. It never writes somebody or something else instead.
func TestCopiesOfFixedValues(t *testing.T) {
	f := newAutomationFixture(t)
	owner := addField(f.ada, f.tasks.ID, "Owner", "collaborator", nil)
	stage := addField(f.ada, f.tasks.ID, "State", "singleSelect", map[string]any{"options": []any{map[string]any{"name": "Done"}}})
	link := addField(f.ada, f.tasks.ID, "Entries", "link", linkBody(f.log.ID, "", ""))
	entry := addRecords(f.ada, f.log, "An entry")[0]
	me := f.ada.session().User.ID
	var options struct{ Options []struct{ ID string } }
	if err := json.Unmarshal([]byte(jsonOf(stage.Options)), &options); err != nil {
		t.Fatal(err)
	}
	done := options.Options[0].ID
	var page pages.Page
	f.ada.ok(http.MethodPost, url("bases", f.base.ID.String(), "pages"), pages.CreateInput{Name: "Desk",
		Document: &pages.Document{Version: 1,
			Variables: []pages.Variable{{Name: "who", Type: "person"}, {Name: "entry", Type: "record", TableID: &f.log.ID}},
			Blocks: []pages.Block{
				button("b1", 0, blocks.ButtonProps{Label: "Done", TableID: &f.tasks.ID, Action: blocks.ButtonAction{
					Type: "create_record", Values: []blocks.ButtonValue{{FieldID: stage.ID, Value: done}}}}),
				button("b2", 1, blocks.ButtonProps{Label: "Link", TableID: &f.tasks.ID, Action: blocks.ButtonAction{
					Type: "create_record", Values: []blocks.ButtonValue{{FieldID: link.ID, Value: []any{entry.ID.String()}}}}}),
				button("b3", 2, blocks.ButtonProps{Label: "Mine", TableID: &f.tasks.ID, Action: blocks.ButtonAction{
					Type: "create_record", Values: []blocks.ButtonValue{{FieldID: owner.ID, Value: me.String()}}}}),
				button("b4", 3, blocks.ButtonProps{Label: "Who", Action: blocks.ButtonAction{
					Type: "set_variable", Variable: "who", Value: me.String()}}),
				button("b5", 4, blocks.ButtonProps{Label: "Entry", Action: blocks.ButtonAction{
					Type: "set_variable", Variable: "entry", Value: entry.ID.String()}}),
				// A form's defaults are fixed values too.
				pageBlock("b6", "form", 5, blocks.FormProps{TableID: f.tasks.ID, Fields: []blocks.FormBlockField{
					{FieldID: stage.ID, Default: done}, {FieldID: owner.ID, Default: me.String()}}}),
				pageBlock("b7", "form", 6, blocks.FormProps{TableID: f.tasks.ID, Fields: []blocks.FormBlockField{
					{FieldID: stage.ID, Default: done}, {FieldID: owner.ID, Default: pageVar("me")}}}),
			}}}, &page)

	doc, raw, _ := exportTemplate(f.ada, f.base.ID, true)
	if strings.Contains(raw, me.String()) {
		t.Fatalf("the template names a member: %s", raw)
	}
	for _, records := range []bool{true, false} {
		base := importOK(f.ada, f.ws.ID, map[string]any{"template": doc, "includeRecords": records})
		got := getPage(f.ada, listPages(f.ada, base.ID)[0].ID)
		var bad []string
		for _, p := range got.Problems {
			if p.Code != pages.CodeBadValue {
				t.Fatalf("problem %+v", p)
			}
			bad = append(bad, p.BlockID)
		}
		want := "b3 b4 b6"
		if !records {
			want = "b2 b3 b4 b5 b6"
		}
		if strings.Join(bad, " ") != want {
			t.Errorf("with records %v: problems in %v, want %s", records, bad, want)
		}
		text := jsonOf(got.Document)
		if !strings.Contains(text, done) || strings.Contains(text, entry.ID.String()) {
			t.Errorf("with records %v: %s", records, text)
		}
		if _, blocked := buttonState(t, f.ada, got.ID, "b1"); blocked != "" {
			t.Errorf("the select button is blocked: %s", blocked)
		}
		if _, blocked := buttonState(t, f.ada, got.ID, "b3"); blocked != blocks.ButtonBadValue {
			t.Errorf("the person button: %q", blocked)
		}
	}
}
