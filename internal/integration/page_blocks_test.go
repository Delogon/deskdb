package integration

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/pages"
	"github.com/Delogon/deskdb/internal/pages/blocks"
)

// The form and filter blocks (M8-P08). The controls live in the web app; the
// server checks what a page declares, resolves who "me" is, and refuses what
// the viewer may not write.

func TestFormAndFilterBlocksAreChecked(t *testing.T) {
	f := newPageFixture(t)
	other := addField(f.ada, f.log.ID, "Task", "link", linkBody(f.tasks.ID, "", ""))
	required := addField(f.ada, f.log.ID, "Kind", "text", nil)
	f.ada.ok(http.MethodPatch, url("fields", required.ID.String()), map[string]any{"required": true}, nil)

	variables := []pages.Variable{
		{Name: "task", Type: pages.VarRecord, TableID: &f.tasks.ID},
		{Name: "word", Type: pages.VarText},
		{Name: "least", Type: pages.VarNumber},
	}
	form := func(props blocks.FormProps) pages.Block { return pageBlock("b1", "form", 0, props) }
	filter := func(y int, name string) pages.Block {
		return pageBlock(fmt.Sprintf("f%d", y), "filter", y, blocks.FilterProps{Variable: name})
	}
	good := blocks.FormProps{TableID: f.log.ID, Fields: []blocks.FormBlockField{
		{FieldID: f.entry.ID, Default: map[string]any{"var": "word"}},
		{FieldID: other.ID, Default: map[string]any{"var": "task"}},
		{FieldID: required.ID, Default: "call"},
	}}
	send := func(blocks ...pages.Block) response {
		return f.ada.send(http.MethodPost, url("bases", f.base.ID.String(), "pages")+"?dryRun=true",
			pages.CreateInput{Name: "Form", Document: &pages.Document{Version: 1, Variables: variables, Blocks: blocks}})
	}
	problems := func(blocks ...pages.Block) []pages.Problem {
		t.Helper()
		r := send(blocks...)
		r.wantStatus(http.StatusOK)
		var out pages.Page
		r.into(&out)
		return out.Problems
	}
	if got := problems(form(good), filter(1, "task"), filter(2, "word"), filter(3, "word")); len(got) != 0 {
		t.Fatalf("a good page: %+v", got)
	}

	// A dry run names every variable that the page does not declare.
	undeclared := good
	undeclared.Fields = slices.Clone(good.Fields)
	undeclared.Fields[0].Default = map[string]any{"var": "nothing"}
	got := problems(form(undeclared), filter(1, "nobody"))
	messages := fmt.Sprint(got)
	if !slices.Equal(problemCodes(got), []string{pages.CodeVarUndefined}) ||
		!strings.Contains(messages, `"nothing"`) || !strings.Contains(messages, `"nobody"`) {
		t.Errorf("undeclared: %+v", got)
	}

	bad := blocks.FormProps{TableID: f.log.ID, After: "set_variable", Variable: "task", Fields: []blocks.FormBlockField{
		{FieldID: f.entry.ID, Default: map[string]any{"var": "least"}},
		{FieldID: other.ID, Default: uuid.NewString()},
	}}
	got = problems(form(bad), filter(1, "least"), filter(2, "me"))
	want := []string{pages.CodeBadValue, pages.CodeFieldRequired, pages.CodeInvalid, pages.CodeVarType}
	if !slices.Equal(problemCodes(got), want) {
		t.Errorf("problems %v, want %v: %+v", problemCodes(got), want, got)
	}
}

func TestAPersonVariableMeIsEachViewer(t *testing.T) {
	f := newPageFixture(t)
	owner := addField(f.ada, f.tasks.ID, "Owner", "collaborator", nil)
	bob := f.s.member(f.ws.ID, "bob@example.org", "Bob", authz.RoleViewer)
	addRecordsWith(f.ada, f.tasks.ID, []api.RecordInput{
		{Values: map[string]any{f.title.ID.String(): "bobs", owner.ID.String(): userID(f.s, "bob@example.org")}},
		{Values: map[string]any{f.title.ID.String(): "adas", owner.ID.String(): f.ada.session().User.ID}},
	})
	page := createPageWith(f.ada, f.base.ID,
		[]pages.Variable{{Name: "who", Type: pages.VarPerson, Default: toJSON("me")}},
		readBlock("b1", 0, readProps{TableID: f.tasks.ID, FieldIDs: []uuid.UUID{f.title.ID},
			Filter: fieldIs(owner, "eq", pageVar("who"))}),
	)
	for name, c := range map[string]*client{"bobs": bob, "adas": f.ada} {
		for _, values := range []map[string]any{nil, {"who": "me"}} {
			list := pageData(c, page.ID, values).good(t, "b1").Listed
			if len(list.Records) != 1 || list.Records[0].Values[f.title.ID.String()] != name {
				t.Errorf("me with %v: want %s, got %+v", values, name, list.Records)
			}
		}
	}
}

// A form writes through the records API, so a field that the viewer may not
// write is refused there, whatever a page offers.
func TestAFormCannotWriteWhatTheViewerMayNot(t *testing.T) {
	f := newPageFixture(t)
	link := addField(f.ada, f.log.ID, "Task", "link", linkBody(f.tasks.ID, "", ""))
	task := addRecords(f.ada, f.tasks, "one")[0]
	editor := f.s.member(f.ws.ID, "eve@example.org", "Eve", authz.RoleEditor)
	f.ada.ok(http.MethodPut, url("tables", f.log.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"},
		Fields: []api.FieldAccessRule{{FieldID: f.note.ID, Access: api.RoleFieldAccess{Editor: "read_only", Commenter: "edit", Viewer: "edit"}}},
	}, nil)
	createPage(f.ada, f.base.ID, "Log", pageBlock("b1", "form", 0, blocks.FormProps{TableID: f.log.ID,
		Fields: []blocks.FormBlockField{{FieldID: f.entry.ID}, {FieldID: f.note.ID}, {FieldID: link.ID}}}))
	post := func(values map[string]any) response {
		return editor.send(http.MethodPost, url("tables", f.log.ID.String(), "records"),
			map[string]any{"records": []api.RecordInput{{Values: values}}})
	}
	if r := post(map[string]any{f.note.ID.String(): "x"}); r.status < 400 {
		t.Fatalf("a read-only field was written: %d %s", r.status, r.body)
	}
	// A linked record, as a form with a record variable sends it.
	post(map[string]any{f.entry.ID.String(): "called", link.ID.String(): []uuid.UUID{task.ID}}).wantStatus(http.StatusCreated)
}
