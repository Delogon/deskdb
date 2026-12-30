package integration

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/pages"
	"github.com/Delogon/deskdb/internal/snapshots"
)

// The pages of a base (M8-P01).

// itemsProps is a block that names a thing of every kind, so that these tests
// do not wait for the blocks that will.
type itemsProps struct {
	Title        string      `json:"title,omitempty"`
	TableID      uuid.UUID   `json:"tableId" ref:"table"`
	FieldIDs     []uuid.UUID `json:"fieldIds,omitempty" ref:"field" of:"tableId"`
	ViewID       *uuid.UUID  `json:"viewId,omitempty" ref:"view"`
	AutomationID *uuid.UUID  `json:"automationId,omitempty" ref:"automation"`
	PageID       *uuid.UUID  `json:"pageId,omitempty" ref:"page"`
	Filter       *api.Filter `json:"filter,omitempty" of:"tableId"`
	Sort         []api.Sort  `json:"sort,omitempty" of:"tableId"`
}

func init() {
	pages.Define(pages.Def[itemsProps]{Name: "zz_items", Summary: "A block of the tests."})

	pagesPath := func(f *roleFixture) string { return url("bases", f.base.ID.String(), "pages") }
	// The matrix runs hundreds of times in one base, which has room for 200
	// pages, so the cases share one page, and one that goes to the trash.
	named := func(f *roleFixture, icon string) pages.Page {
		for _, p := range listPages(f.ada, f.base.ID) {
			if p.Icon == icon {
				return getPage(f.ada, p.ID)
			}
		}
		var p pages.Page
		f.ada.ok(http.MethodPost, pagesPath(f), pages.CreateInput{Name: f.name("Page"), Icon: icon}, &p)
		return p
	}
	shared := func(f *roleFixture) pages.Page { return named(f, "shared") }
	roleCases = append(roleCases,
		roleCase{"listPages", authz.ActionPageRead, send(http.MethodGet, pagesPath, nil)},
		roleCase{"createPage", authz.ActionPageWrite, send(http.MethodPost, pagesPath,
			func(f *roleFixture) any { return pages.CreateInput{Name: f.name("Page")} })},
		roleCase{"reorderPages", authz.ActionPageWrite, func(f *roleFixture, c *client) response {
			ids := []uuid.UUID{}
			for _, p := range listPages(f.ada, f.base.ID) {
				ids = append(ids, p.ID)
			}
			slices.Reverse(ids)
			return c.send(http.MethodPut, pagesPath(f)+"/order", map[string]any{"ids": ids})
		}},
		roleCase{"getPage", authz.ActionPageRead, func(f *roleFixture, c *client) response {
			return c.send(http.MethodGet, pagePath(shared(f).ID), nil)
		}},
		roleCase{"updatePage", authz.ActionPageWrite, func(f *roleFixture, c *client) response {
			return c.send(http.MethodPatch, pagePath(shared(f).ID), map[string]any{"name": f.name("Renamed")})
		}},
		roleCase{"trashPage", authz.ActionPageWrite, func(f *roleFixture, c *client) response {
			return c.send(http.MethodDelete, pagePath(named(f, "doomed").ID), nil)
		}},
		roleCase{"listPageVersions", authz.ActionPageWrite, func(f *roleFixture, c *client) response {
			return c.send(http.MethodGet, pagePath(shared(f).ID)+"/versions", nil)
		}},
		roleCase{"getPageVersion", authz.ActionPageWrite, func(f *roleFixture, c *client) response {
			return c.send(http.MethodGet, pagePath(shared(f).ID)+"/versions/1", nil)
		}},
		roleCase{"restorePageVersion", authz.ActionPageWrite, func(f *roleFixture, c *client) response {
			p := shared(f)
			patchPage(f.ada, p.ID, map[string]any{"name": f.name("Changed")})
			return c.send(http.MethodPost, pagePath(p.ID)+"/versions/1/restore", nil)
		}},
	)
	auditedBy["createPage"] = audit.PageCreate
	auditedBy["reorderPages"] = audit.PageUpdate
	auditedBy["updatePage"] = audit.PageUpdate
	auditedBy["trashPage"] = audit.PageDelete
	auditedBy["restorePageVersion"] = audit.PageRestore
	auditReadOnly = append(auditReadOnly, "listPages", "getPage", "listPageVersions", "getPageVersion")
	auditedElsewhere[audit.PageAccessUpdate] = "TestADraftIsItsCreatorsAlone"
	notInTheMatrix["listPageBlocks"] = "describes the software, no workspace; tested in TestPageBlocksDescribeThemselves"
}

func pagePath(id uuid.UUID) string { return url("pages", id.String()) }

func listPages(c *client, baseID uuid.UUID) []pages.Summary {
	c.t.Helper()
	var out struct{ Pages []pages.Summary }
	c.ok(http.MethodGet, url("bases", baseID.String(), "pages"), nil, &out)
	return out.Pages
}

func pageNames(c *client, baseID uuid.UUID) string {
	c.t.Helper()
	var out []string
	for _, p := range listPages(c, baseID) {
		out = append(out, p.Name)
	}
	return strings.Join(out, " ")
}

func createPage(c *client, baseID uuid.UUID, name string, blocks ...pages.Block) pages.Page {
	c.t.Helper()
	r := sendPage(c, baseID, name, blocks...)
	r.wantStatus(http.StatusCreated)
	var p pages.Page
	r.into(&p)
	return p
}

func sendPage(c *client, baseID uuid.UUID, name string, blocks ...pages.Block) response {
	c.t.Helper()
	return c.send(http.MethodPost, url("bases", baseID.String(), "pages"),
		pages.CreateInput{Name: name, Document: &pages.Document{Version: 1, Blocks: append([]pages.Block{}, blocks...)}})
}

func getPage(c *client, id uuid.UUID) pages.Page {
	c.t.Helper()
	var p pages.Page
	c.ok(http.MethodGet, pagePath(id), nil, &p)
	return p
}

// patchPage changes a page and returns it with its change set.
func patchPage(c *client, id uuid.UUID, body any) (pages.Page, uuid.UUID) {
	c.t.Helper()
	r := c.send(http.MethodPatch, pagePath(id), body)
	r.wantStatus(http.StatusOK)
	var p pages.Page
	r.into(&p)
	return p, changeOfResponse(c.t, r)
}

func pageBlock(id, kind string, y int, props any) pages.Block {
	return pages.Block{ID: id, Type: kind, Y: y, W: 12, H: 1, Props: toJSON(props)}
}

func heading(id string, y int, text string) pages.Block {
	return pageBlock(id, "heading", y, map[string]any{"text": text})
}

func problemCodes(list []pages.Problem) []string {
	out := []string{}
	for _, p := range list {
		out = append(out, p.Code)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// wantProblems checks a refused write.
func wantProblems(t *testing.T, r response, codes ...string) {
	t.Helper()
	r.wantStatus(http.StatusUnprocessableEntity)
	var body struct {
		Detail   string
		Problems []pages.Problem
	}
	r.into(&body)
	if got := problemCodes(body.Problems); !slices.Equal(got, codes) || body.Detail == "" {
		t.Fatalf("problems %v, want %v: %s", got, codes, r.body)
	}
}

type pageFixture struct {
	*automationFixture
	view api.View
	auto api.Automation
}

func newPageFixture(t *testing.T) *pageFixture {
	f := &pageFixture{automationFixture: newAutomationFixture(t)}
	f.view = createView(f.ada, f.tasks.ID, "Open")
	f.auto = createAutomation(f.ada, f.base.ID, api.AutomationInput{
		Name:    "Log",
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &f.log.ID},
		Actions: []api.AutomationAction{{Type: "record.create", TableID: &f.log.ID,
			Values: map[string]api.AutomationValue{f.note.ID.String(): fixed("x")}}},
	})
	return f
}

// items is a block that names the table, two fields, the view and the
// automation of the fixture.
func (f *pageFixture) items(id string, y int) pages.Block {
	return pageBlock(id, "zz_items", y, itemsProps{
		TableID: f.tasks.ID, FieldIDs: []uuid.UUID{f.title.ID, f.count.ID}, ViewID: &f.view.ID, AutomationID: &f.auto.ID,
		Filter: &api.Filter{Operator: "gt", FieldID: &f.count.ID, Value: 3},
		Sort:   []api.Sort{{FieldID: f.count.ID, Direction: api.Descending}},
	})
}

func TestPageBlocksDescribeThemselves(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	s.browser().send(http.MethodGet, apiPrefix+"/page-blocks", nil).wantStatus(http.StatusUnauthorized)
	var out struct{ Blocks []pages.BlockInfo }
	ada.ok(http.MethodGet, apiPrefix+"/page-blocks", nil, &out)
	names := []string{}
	for _, b := range out.Blocks {
		names = append(names, b.Name)
		if b.Summary == "" || b.Schema["type"] != "object" || b.Example == nil {
			t.Errorf("block %s is not described: %+v", b.Name, b)
		}
	}
	if !slices.IsSorted(names) || !slices.Contains(names, "heading") {
		t.Fatalf("blocks %v", names)
	}
}

func TestPagesAreCheckedBeforeTheyAreSaved(t *testing.T) {
	f := newPageFixture(t)
	path := url("bases", f.base.ID.String(), "pages")

	// All problems come at once, and nothing is saved.
	bad := []pages.Block{
		pageBlock("b1", "zz_items", 0, itemsProps{TableID: uuid.New()}),
		pageBlock("b2", "nope", 0, map[string]any{}),
		pageBlock("b3", "zz_items", 2, itemsProps{TableID: f.tasks.ID, FieldIDs: []uuid.UUID{f.entry.ID}, AutomationID: &f.tasks.ID}),
		pageBlock("b4", "zz_items", 3, itemsProps{TableID: f.tasks.ID, Filter: &api.Filter{Operator: "gt", FieldID: &f.count.ID, Value: "many"}}),
	}
	want := []string{pages.CodeFilter, pages.CodeOverlap, pages.CodeUnknownAuto, pages.CodeUnknownBlock, pages.CodeUnknownField, pages.CodeUnknownTable}
	slices.Sort(want)
	wantProblems(t, sendPage(f.ada, f.base.ID, "Bad", bad...), want...)

	// A dry run says the same with the document as it would be saved.
	r := f.ada.send(http.MethodPost, path+"?dryRun=true", pages.CreateInput{Name: "Bad", Document: &pages.Document{Version: 1, Blocks: bad}})
	r.wantStatus(http.StatusOK)
	var dry pages.Page
	r.into(&dry)
	if got := problemCodes(dry.Problems); !slices.Equal(got, want) || len(dry.Document.Blocks) != 4 || r.header.Get("DeskDB-Change") != "" {
		t.Fatalf("dry run: %v, change %q", got, r.header.Get("DeskDB-Change"))
	}
	if n := f.s.count(`SELECT (SELECT count(*) FROM deskdb.pages) + (SELECT count(*) FROM deskdb.page_versions)`); n != 0 {
		t.Fatalf("%d rows were written", n)
	}

	// 40 blocks and 64 KB are the limits.
	var many []pages.Block
	for i := range pages.MaxBlocks {
		many = append(many, pageBlock(fmt.Sprintf("b%d", i+1), "divider", i, map[string]any{}))
	}
	full := createPage(f.ada, f.base.ID, "Full", many...)
	wantProblems(t, f.ada.send(http.MethodPatch, pagePath(full.ID), pages.UpdateInput{Operations: []pages.Operation{
		{Op: pages.OpAdd, Block: &pages.Block{Type: "divider", Y: 100, W: 12, H: 1, Props: toJSON(map[string]any{})}}}}), pages.CodeTooManyBlocks)
	var long []pages.Block
	for i := range 7 {
		long = append(long, pageBlock(fmt.Sprintf("b%d", i+1), "text", i, map[string]any{"markdown": strings.Repeat("x", 9900)}))
	}
	wantProblems(t, sendPage(f.ada, f.base.ID, "Long", long...), pages.CodeTooLarge)

	// Roles go with the access roles, and an empty name is none.
	f.ada.send(http.MethodPost, path, pages.CreateInput{Name: "For some", Access: "roles"}).refused(http.StatusUnprocessableEntity, "at least one role")
	f.ada.send(http.MethodPatch, pagePath(full.ID), map[string]any{"roles": []string{"viewer"}}).refused(http.StatusUnprocessableEntity, "access roles only")
	f.ada.send(http.MethodPost, path, pages.CreateInput{Name: "  "}).wantStatus(http.StatusUnprocessableEntity)
}

func TestPagesChangeStepByStep(t *testing.T) {
	f := newPageFixture(t)
	p := createPage(f.ada, f.base.ID, "Work", heading("b1", 0, "One"), heading("b2", 1, "Two"), f.items("b3", 2))

	x, three, zero := 0, 3, 0
	next, _ := patchPage(f.ada, p.ID, pages.UpdateInput{Operations: []pages.Operation{
		{Op: pages.OpMove, BlockID: "b1", X: &x, Y: &three},
		{Op: pages.OpMove, BlockID: "b2", Y: &zero},
		{Op: pages.OpSet, BlockID: "b2", Props: toJSON(map[string]any{"level": 1})},
		{Op: pages.OpSet, BlockID: "b3", Props: toJSON(map[string]any{"title": "Items", "filter": nil})},
		{Op: pages.OpAdd, Block: &pages.Block{Type: "divider", Y: 1, W: 12, H: 1, Props: toJSON(map[string]any{})}},
		{Op: pages.OpSetVariables, Variables: []pages.Variable{{Name: "who", Type: pages.VarPerson}}},
	}})
	order := []string{}
	for _, b := range next.Document.Blocks {
		order = append(order, b.ID)
	}
	if !slices.Equal(order, []string{"b2", "b4", "b3", "b1"}) || next.Version != 2 || len(next.Document.Variables) != 1 || len(next.Problems) != 0 {
		t.Fatalf("after the operations: %v, version %d, %+v", order, next.Version, next)
	}
	if props := string(next.Document.Blocks[2].Props); !strings.Contains(props, `"title":"Items"`) || strings.Contains(props, "filter") {
		t.Fatalf("the properties of b3: %s", props)
	}
	if props := string(next.Document.Blocks[0].Props); !strings.Contains(props, `"text":"Two"`) || !strings.Contains(props, `"level":1`) {
		t.Fatalf("the properties of b2: %s", props)
	}

	// A step that cannot run is a problem like the others.
	wantProblems(t, f.ada.send(http.MethodPatch, pagePath(p.ID), pages.UpdateInput{Operations: []pages.Operation{
		{Op: pages.OpRemove, BlockID: "b9"}, {Op: pages.OpMove, BlockID: "b1", Y: &zero}}}), pages.CodeOperation, pages.CodeOverlap)

	// Somebody who read an older version is told, and nothing is a change.
	stale := 1
	f.ada.send(http.MethodPatch, pagePath(p.ID), pages.UpdateInput{BaseVersion: &stale, Operations: []pages.Operation{{Op: pages.OpRemove, BlockID: "b1"}}}).
		refused(http.StatusConflict, "version 2")
	r := f.ada.send(http.MethodPatch, pagePath(p.ID), pages.UpdateInput{Document: &next.Document, Name: &next.Name})
	r.wantStatus(http.StatusOK)
	if got := getPage(f.ada, p.ID); got.Version != 2 || r.header.Get("DeskDB-Change") != "" {
		t.Fatalf("writing the same made version %d and the change %q", got.Version, r.header.Get("DeskDB-Change"))
	}
	f.ada.send(http.MethodPatch, pagePath(p.ID), pages.UpdateInput{Document: &next.Document, Operations: []pages.Operation{{Op: pages.OpRemove, BlockID: "b1"}}}).
		wantStatus(http.StatusUnprocessableEntity)
}

func TestPageChangesAreUndone(t *testing.T) {
	f := newPageFixture(t)
	r := sendPage(f.ada, f.base.ID, "Work", heading("b1", 0, "One"))
	r.wantStatus(http.StatusCreated)
	var p pages.Page
	r.into(&p)
	created := changeOfResponse(t, r)
	text := func(s string) pages.UpdateInput {
		return pages.UpdateInput{Operations: []pages.Operation{{Op: pages.OpSet, BlockID: "b1", Props: toJSON(map[string]any{"text": s})}}}
	}
	has := func(what, name, heading string, version int) {
		t.Helper()
		got := getPage(f.ada, p.ID)
		if got.Name != name || !strings.Contains(string(got.Document.Blocks[0].Props), `"`+heading+`"`) || got.Version != version {
			t.Fatalf("%s: %q version %d: %s", what, got.Name, got.Version, got.Document.Blocks[0].Props)
		}
	}
	_, second := patchPage(f.ada, p.ID, text("Two"))
	_, renamed := patchPage(f.ada, p.ID, map[string]any{"name": "Renamed"})

	d := readChange(f.ada, second)
	if d.Change.PageID == nil || *d.Change.PageID != p.ID || d.Change.TableID != nil || d.Change.PageName != "Renamed" ||
		d.Change.Kind != "update" || d.Change.Source != "web" || !d.Change.CanUndo {
		t.Fatalf("the change is %+v", d.Change)
	}

	// The rename came later and stays; the undo is a change itself.
	undone := undoOK(f.ada, second, false)
	has("undo", "Renamed", "One", 4)
	f.ada.send(http.MethodPost, undoPath(second), api.UndoRequest{}).wantStatus(http.StatusConflict)
	undoOK(f.ada, *undone.ChangeID, false)
	has("undo of the undo", "Renamed", "Two", 5)
	undoOK(f.ada, renamed, false)
	has("undo of the name", "Work", "Two", 6)

	// What changed again since is not overwritten.
	_, third := patchPage(f.ada, p.ID, text("Three"))
	patchPage(f.ada, p.ID, text("Four"))
	f.ada.send(http.MethodPost, undoPath(third), api.UndoRequest{}).refused(http.StatusConflict, "changed again")
	f.ada.send(http.MethodPost, undoPath(created), api.UndoRequest{}).refused(http.StatusConflict, "changed again")
	has("refused undo", "Work", "Four", 8)

	// Deleting comes back, and creating goes away.
	del := f.ada.send(http.MethodDelete, pagePath(p.ID), nil)
	del.wantStatus(http.StatusNoContent)
	f.ada.send(http.MethodGet, pagePath(p.ID), nil).wantStatus(http.StatusNotFound)
	back := undoOK(f.ada, changeOfResponse(t, del), false)
	has("undo of the deletion", "Work", "Four", 8)
	undoOK(f.ada, *back.ChangeID, false)
	f.ada.send(http.MethodGet, pagePath(p.ID), nil).wantStatus(http.StatusNotFound)

	r = sendPage(f.ada, f.base.ID, "Brief")
	r.wantStatus(http.StatusCreated)
	undoOK(f.ada, changeOfResponse(t, r), false)
	if got := pageNames(f.ada, f.base.ID); got != "" {
		t.Fatalf("pages after the undo: %q", got)
	}

	// Who may not change pages may not undo that either, but sees that it was.
	viewer := f.s.member(f.ws.ID, "viewer@example.org", "Vic", authz.RoleViewer)
	page := createPage(f.ada, f.base.ID, "Shown")
	_, change := patchPage(f.ada, page.ID, map[string]any{"name": "Shown again"})
	if c := readChange(viewer, change).Change; c.CanUndo || c.WhyNot == "" {
		t.Fatalf("a viewer may undo: %+v", c)
	}
	viewer.send(http.MethodPost, undoPath(change), api.UndoRequest{}).wantStatus(http.StatusForbidden)
}

func TestPageVersionsAreKeptAndRestored(t *testing.T) {
	f := newPageFixture(t)
	p := createPage(f.ada, f.base.ID, "Work", heading("b1", 0, "One"), f.items("b2", 1))
	patchPage(f.ada, p.ID, pages.UpdateInput{Operations: []pages.Operation{{Op: pages.OpRemove, BlockID: "b1"}}})
	patchPage(f.ada, p.ID, map[string]any{"name": "Later", "icon": "📦"})

	var list pages.VersionList
	f.ada.ok(http.MethodGet, pagePath(p.ID)+"/versions?limit=2", nil, &list)
	if len(list.Versions) != 2 || list.Versions[0].Version != 3 || list.NextCursor == "" ||
		list.Versions[0].AuthorName != adminName || list.Versions[0].Source != "web" || list.Versions[0].ChangeID == nil {
		t.Fatalf("versions: %+v", list)
	}
	next := list.NextCursor
	list = pages.VersionList{}
	f.ada.ok(http.MethodGet, pagePath(p.ID)+"/versions?limit=2&cursor="+next, nil, &list)
	if len(list.Versions) != 1 || list.Versions[0].Version != 1 || list.NextCursor != "" {
		t.Fatalf("the rest of the versions: %+v", list)
	}
	var one pages.VersionDetail
	f.ada.ok(http.MethodGet, pagePath(p.ID)+"/versions/1", nil, &one)
	if len(one.Document.Blocks) != 2 || one.Name != "Work" {
		t.Fatalf("version 1: %+v", one)
	}
	f.ada.send(http.MethodGet, pagePath(p.ID)+"/versions/9", nil).wantStatus(http.StatusNotFound)
	f.ada.send(http.MethodPost, pagePath(p.ID)+"/versions/9/restore", nil).wantStatus(http.StatusNotFound)

	// Restoring makes a new version, that can be undone; a field that is gone
	// by now is a problem of the page and no obstacle.
	f.ada.send(http.MethodDelete, url("fields", f.count.ID.String()), nil).wantStatus(http.StatusNoContent)
	r := f.ada.send(http.MethodPost, pagePath(p.ID)+"/versions/1/restore", nil)
	r.wantStatus(http.StatusOK)
	var restored pages.Page
	r.into(&restored)
	if restored.Version != 4 || restored.Name != "Work" || restored.Icon != "" || len(restored.Document.Blocks) != 2 ||
		!slices.Contains(problemCodes(restored.Problems), pages.CodeUnknownField) {
		t.Fatalf("restored: %+v", restored)
	}
	undoOK(f.ada, changeOfResponse(t, r), false)
	if got := getPage(f.ada, p.ID); got.Name != "Later" || len(got.Document.Blocks) != 1 || got.Version != 5 {
		t.Fatalf("after the undo: %+v", got)
	}

	// The newest hundred stay, and all of the last thirty days.
	if _, err := f.s.pool.Exec(t.Context(), `
		INSERT INTO deskdb.page_versions (page_id, version, name, icon, document, source, created_at)
		SELECT $1, n, 'Old', '', '{"version":1,"blocks":[]}', 'web', now() - CASE WHEN n <= 20 THEN interval '40 days' ELSE interval '5 days' END
		FROM generate_series(6, 150) n`, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.pool.Exec(t.Context(), `UPDATE deskdb.pages SET version = 150 WHERE id = $1`, p.ID); err != nil {
		t.Fatal(err)
	}
	patchPage(f.ada, p.ID, map[string]any{"name": "Newest"})
	const kept = `SELECT count(*) FROM deskdb.page_versions WHERE page_id = $1 AND version BETWEEN $2 AND $3`
	if a, b, c := f.s.count(kept, p.ID, 1, 5), f.s.count(kept, p.ID, 6, 20), f.s.count(kept, p.ID, 21, 151); a != 5 || b != 0 || c != 131 {
		t.Fatalf("kept %d young, %d old and %d newest versions, want 5, 0 and 131", a, b, c)
	}
}

func TestADraftIsItsCreatorsAlone(t *testing.T) {
	f := newPageFixture(t)
	eve := f.s.member(f.ws.ID, "eve@example.org", "Eve", authz.RoleEditor)
	createPage(f.ada, f.base.ID, "First")
	r := eve.send(http.MethodPost, url("bases", f.base.ID.String(), "pages"), pages.CreateInput{Name: "Secret plan", Access: pages.AccessDraft})
	r.wantStatus(http.StatusCreated)
	var draft pages.Page
	r.into(&draft)
	createPage(f.ada, f.base.ID, "Third")
	change := changeOfResponse(t, r)

	if got := pageNames(f.ada, f.base.ID); got != "First Third" {
		t.Fatalf("an owner sees %q", got)
	}
	if got := pageNames(eve, f.base.ID); got != "First Secret plan Third" {
		t.Fatalf("its creator sees %q", got)
	}
	for _, r := range []response{
		f.ada.send(http.MethodGet, pagePath(draft.ID), nil),
		f.ada.send(http.MethodPatch, pagePath(draft.ID), map[string]any{"name": "x"}),
		f.ada.send(http.MethodDelete, pagePath(draft.ID), nil),
		f.ada.send(http.MethodGet, pagePath(draft.ID)+"/versions", nil),
		f.ada.send(http.MethodGet, pagePath(draft.ID)+"/versions/1", nil),
		f.ada.send(http.MethodPost, pagePath(draft.ID)+"/versions/1/restore", nil),
	} {
		r.wantStatus(http.StatusNotFound)
	}
	for _, path := range []string{url("changes", change.String()), url("bases", f.base.ID.String(), "changes")} {
		if r := f.ada.send(http.MethodGet, path, nil); strings.Contains(string(r.body), "Secret plan") {
			t.Fatalf("%s names the draft: %s", path, r.body)
		}
	}
	if doc, raw, _ := exportTemplate(f.ada, f.base.ID, false); len(doc.Pages) != 2 || strings.Contains(raw, "Secret plan") {
		t.Fatalf("the template has %d pages", len(doc.Pages))
	}

	// Others reorder what they see, and the draft keeps its place.
	list := listPages(f.ada, f.base.ID)
	order := func(ids ...uuid.UUID) response {
		return f.ada.send(http.MethodPut, url("bases", f.base.ID.String(), "pages", "order"), map[string]any{"ids": ids})
	}
	order(list[1].ID, list[0].ID).wantStatus(http.StatusNoContent)
	if got := pageNames(eve, f.base.ID); got != "Third Secret plan First" {
		t.Fatalf("after the reorder: %q", got)
	}
	order(list[1].ID).wantStatus(http.StatusUnprocessableEntity)
	order(list[1].ID, list[0].ID, draft.ID).wantStatus(http.StatusUnprocessableEntity)

	// In the trash it is its creator's too.
	eve.send(http.MethodDelete, pagePath(draft.ID), nil).wantStatus(http.StatusNoContent)
	for _, item := range listTrash(f.ada, f.ws.ID) {
		if item.ObjectID == draft.ID {
			t.Fatal("the trash shows a draft to somebody else")
		}
	}
	restore(eve, trashItem(eve, f.ws.ID, "page", draft.ID)).wantStatus(http.StatusOK)

	// Opened up, everybody sees it, and only Eve can take it back.
	patchAccess := func(c *client, access string) response {
		return c.send(http.MethodPatch, pagePath(draft.ID), map[string]any{"access": access})
	}
	patchAccess(eve, "base").wantStatus(http.StatusOK)
	if getPage(f.ada, draft.ID).Version != 1 {
		t.Fatal("a change of access made a version")
	}
	patchAccess(f.ada, "draft").refused(http.StatusForbidden, "creator")
	patchAccess(eve, "draft").wantStatus(http.StatusOK)
	f.ada.send(http.MethodGet, pagePath(draft.ID), nil).wantStatus(http.StatusNotFound)
	if n := f.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'page.access_update' AND object_id = $1`, draft.ID.String()); n != 2 {
		t.Fatalf("%d changes of access are in the audit log, want 2", n)
	}

	// A token without manage writes pages, but not who sees them.
	created := createGrantToken(eve, "bot", api.TokenGrant{WorkspaceID: f.ws.ID, Capabilities: []string{"read", "schema"}})
	token := &client{t: t, base: f.s.url, http: &http.Client{Transport: bearerTransport{created.Secret}}}
	patchAccess(token, "base").wantStatus(http.StatusForbidden)
	patchPage(token, draft.ID, map[string]any{"name": "By a token"})
	var versions pages.VersionList
	eve.ok(http.MethodGet, pagePath(draft.ID)+"/versions", nil, &versions)
	if versions.Versions[0].Source != "api" {
		t.Fatalf("the token's version is from %q", versions.Versions[0].Source)
	}
}

func TestPagesGoThroughTheTrash(t *testing.T) {
	f := newPageFixture(t)
	p := createPage(f.ada, f.base.ID, "Work", f.items("b1", 0))
	other := createPage(f.ada, f.base.ID, "Links", pageBlock("b1", "links", 0, map[string]any{"items": []any{map[string]any{"pageId": p.ID}}}))

	remove := func() {
		t.Helper()
		f.ada.send(http.MethodDelete, pagePath(p.ID), nil).wantStatus(http.StatusNoContent)
	}
	remove()
	if got := problemCodes(getPage(f.ada, other.ID).Problems); !slices.Equal(got, []string{pages.CodeUnknownPage}) {
		t.Fatalf("a link to a page in the trash has the problems %v", got)
	}
	restore(f.ada, trashItem(f.ada, f.ws.ID, "page", p.ID)).wantStatus(http.StatusOK)
	if got := pageNames(f.ada, f.base.ID); got != "Links Work" {
		t.Fatalf("after the restore: %q", got)
	}
	remove()
	purge(f.ada, trashItem(f.ada, f.ws.ID, "page", p.ID)).wantStatus(http.StatusNoContent)
	if n := f.s.count(`SELECT (SELECT count(*) FROM deskdb.pages WHERE id = $1) + (SELECT count(*) FROM deskdb.page_versions WHERE page_id = $1)`, p.ID); n != 0 {
		t.Fatalf("%d rows of a purged page are left", n)
	}

	// A base takes its pages with it, in the trash and out of the world.
	remove2 := createPage(f.ada, f.base.ID, "Trashed first")
	f.ada.send(http.MethodDelete, pagePath(remove2.ID), nil).wantStatus(http.StatusNoContent)
	f.ada.send(http.MethodDelete, url("bases", f.base.ID.String()), nil).wantStatus(http.StatusNoContent)
	f.ada.send(http.MethodGet, pagePath(other.ID), nil).wantStatus(http.StatusNotFound)
	purge(f.ada, trashItem(f.ada, f.ws.ID, "base", f.base.ID)).wantStatus(http.StatusNoContent)
	if n := f.s.count(`SELECT (SELECT count(*) FROM deskdb.pages) + (SELECT count(*) FROM deskdb.trash WHERE kind = 'page')`); n != 0 {
		t.Fatalf("%d pages or trash entries of a purged base are left", n)
	}
}

// What a page uses goes to the trash as if the page were not there, and comes
// back to it.
func TestAPageNeverHoldsUpItsBase(t *testing.T) {
	f := newPageFixture(t)
	p := createPage(f.ada, f.base.ID, "Work", f.items("b1", 0))
	viewer := f.s.member(f.ws.ID, "viewer@example.org", "Vic", authz.RoleViewer)
	for _, c := range []struct {
		kind, path string
		id         uuid.UUID
		want       string
	}{
		{"field", "fields", f.count.ID, pages.CodeUnknownField},
		{"view", "views", f.view.ID, pages.CodeUnknownView},
		{"table", "tables", f.tasks.ID, pages.CodeUnknownTable},
		{"", "automations", f.auto.ID, pages.CodeUnknownAuto},
	} {
		f.ada.send(http.MethodDelete, url(c.path, c.id.String()), nil).wantStatus(http.StatusNoContent)
		if got := problemCodes(getPage(f.ada, p.ID).Problems); !slices.Contains(got, c.want) {
			t.Errorf("without the %s: problems %v, want %s", c.path, got, c.want)
		}
		if got := getPage(viewer, p.ID); len(got.Problems) != 0 || got.CanEdit {
			t.Errorf("a viewer gets problems: %+v", got)
		}
		// The rest of the page can still be changed when the block goes, and
		// its name in any case.
		patchPage(f.ada, p.ID, map[string]any{"name": "Without " + c.path})
		if c.kind != "" {
			restore(f.ada, trashItem(f.ada, f.ws.ID, c.kind, c.id)).wantStatus(http.StatusOK)
			if got := getPage(f.ada, p.ID).Problems; len(got) != 0 {
				t.Errorf("with the %s back: %+v", c.kind, got)
			}
		}
	}
	patchPage(f.ada, p.ID, pages.UpdateInput{Operations: []pages.Operation{{Op: pages.OpRemove, BlockID: "b1"}}})
}

func TestAPageDoesNotNameWhatIsHidden(t *testing.T) {
	h := newHRBase(t)
	secretField := primary(h.ada, h.secret)
	p := createPage(h.ada, h.base.ID, "Staff",
		pageBlock("b1", "zz_items", 0, itemsProps{TableID: h.people.ID, FieldIDs: []uuid.UUID{h.name.ID, h.salary.ID, h.vaultCode.ID},
			Filter: &api.Filter{Operator: "and", Args: []api.Filter{
				{Operator: "eq", FieldID: &h.salary.ID, Value: 987654}, {Operator: "contains", FieldID: &h.name.ID, Value: "Gr"}}},
			Sort: []api.Sort{{FieldID: h.salary.ID, Direction: api.Ascending}}}),
		pageBlock("b2", "zz_items", 1, itemsProps{Title: "Salary codes", TableID: h.secret.ID, FieldIDs: []uuid.UUID{secretField.ID},
			Filter: &api.Filter{Operator: "eq", FieldID: &secretField.ID, Value: secretCode}}))
	for role, c := range h.restricted() {
		r := c.send(http.MethodGet, pagePath(p.ID), nil)
		r.wantStatus(http.StatusOK)
		h.noSecret(t, "the page for a "+string(role), r.body)
		var got pages.Page
		r.into(&got)
		if got.CanEdit || len(got.Problems) != 0 || len(got.Document.Blocks) != 2 || !strings.Contains(string(got.Document.Blocks[0].Props), h.name.ID.String()) {
			t.Errorf("%s gets %s", role, r.body)
		}
		// Whom a rule narrows cannot change a page, as with fields and tables.
		c.send(http.MethodPatch, pagePath(p.ID), map[string]any{"name": "x"}).wantStatus(http.StatusForbidden)
		c.send(http.MethodGet, pagePath(p.ID)+"/versions/1", nil).wantStatus(http.StatusForbidden)
	}
	if got := getPage(h.roles[authz.RoleAdmin], p.ID); !got.CanEdit || !strings.Contains(string(got.Document.Blocks[1].Props), secretCode) {
		t.Fatalf("an admin gets %+v", got)
	}
}

func TestPagesAreAnnounced(t *testing.T) {
	f := newPageFixture(t)
	feed := openLive(t, f.s, ticket(t, f.ada).Ticket)
	feed.expect(api.MsgReady)
	feed.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: api.ResourceBase, ID: f.base.ID.String()})
	feed.expect(api.MsgSubscribed)

	eve := f.s.member(f.ws.ID, "eve@example.org", "Eve", authz.RoleEditor)
	eve.send(http.MethodPost, url("bases", f.base.ID.String(), "pages"), pages.CreateInput{Name: "Secret", Access: pages.AccessDraft}).wantStatus(http.StatusCreated)
	p := createPage(eve, f.base.ID, "Work")
	// The first page event is about the page, not about the draft before it.
	for {
		m := feed.expect(api.MsgEvent)
		if m.Name == outbox.EventPageChanged {
			if !strings.Contains(jsonOf(m), p.ID.String()) {
				t.Fatalf("announced %s", jsonOf(m))
			}
			return
		}
	}
}

func TestPagesAreInSnapshotsAndForks(t *testing.T) {
	in := buildSnapInstance(t)
	admin := in.admin
	view := createView(admin, in.tasks.ID, "Board")
	first := createPage(admin, in.base.ID, "First")
	page := createPage(admin, in.base.ID, "Work",
		pageBlock("b1", "zz_items", 0, itemsProps{TableID: in.tasks.ID, FieldIDs: []uuid.UUID{in.points.ID}, ViewID: &view.ID, PageID: &first.ID}))
	patchPage(admin, page.ID, pages.UpdateInput{Operations: []pages.Operation{{Op: pages.OpSetVariables, Variables: []pages.Variable{
		{Name: "task", Type: pages.VarRecord, TableID: &in.tasks.ID, Default: toJSON(in.records[0].ID)}}}}})
	want := getPage(admin, page.ID)
	eve := in.s.member(in.ws.ID, "eve@example.org", "Eve", authz.RoleEditor)
	eve.send(http.MethodPost, url("bases", in.base.ID.String(), "pages"), pages.CreateInput{Name: "Eve's draft", Access: pages.AccessDraft}).wantStatus(http.StatusCreated)
	snap := in.take("With pages")

	// The page changes, one goes and one comes.
	patchPage(admin, page.ID, map[string]any{"name": "Changed"})
	admin.send(http.MethodDelete, pagePath(first.ID), nil).wantStatus(http.StatusNoContent)
	createPage(admin, in.base.ID, "Later")

	var run snapshots.SnapshotRun
	admin.ok(http.MethodPost, url("snapshots", snap.ID.String(), "fork"), map[string]any{"name": "The fork"}, &run)
	if run = waitSnapRun(t, admin, run.ID); run.State != "done" || run.ResultBaseID == nil {
		t.Fatalf("fork run = %+v", run)
	}
	fork := listPages(admin, *run.ResultBaseID)
	if len(fork) != 2 || fork[0].Name != "First" || fork[1].Name != "Work" || fork[1].ID == page.ID {
		t.Fatalf("the fork has the pages %+v", fork)
	}
	if n := in.s.count(`SELECT count(*) FROM deskdb.pages WHERE base_id = $1`, *run.ResultBaseID); n != 2 {
		t.Fatalf("the fork has %d pages, and with them a draft of somebody else", n)
	}
	got := getPage(admin, fork[1].ID)
	raw := jsonOf(got.Document)
	for what, id := range map[string]uuid.UUID{"table": in.tasks.ID, "field": in.points.ID, "view": view.ID, "page": first.ID, "record": in.records[0].ID} {
		if strings.Contains(raw, id.String()) {
			t.Errorf("the fork's page names the source's %s: %s", what, raw)
		}
	}
	if len(got.Problems) != 0 || !strings.Contains(raw, fork[0].ID.String()) || got.Version != 2 {
		t.Fatalf("the fork's page: version %d, problems %+v, %s", got.Version, got.Problems, raw)
	}
	var versions pages.VersionList
	admin.ok(http.MethodGet, pagePath(got.ID)+"/versions", nil, &versions)
	if len(versions.Versions) != 2 {
		t.Fatalf("the fork's page has %d versions, want 2", len(versions.Versions))
	}

	admin.ok(http.MethodPost, url("snapshots", snap.ID.String(), "restore"), nil, &run)
	if run = waitSnapRun(t, admin, run.ID); run.State != "done" {
		t.Fatalf("restore run = %+v", run)
	}
	if got := pageNames(admin, in.base.ID); got != "First Work" {
		t.Fatalf("after the restore: %q", got)
	}
	if got := pageNames(eve, in.base.ID); got != "First Work Eve's draft" {
		t.Fatalf("after the restore Eve sees %q", got)
	}
	if back := getPage(admin, page.ID); jsonOf(back.Document) != jsonOf(want.Document) || back.Name != "Work" || len(back.Problems) != 0 {
		t.Fatalf("the restored page: %s", jsonOf(back))
	}
	for _, item := range listTrash(admin, in.ws.ID) {
		if item.Kind == "page" {
			t.Fatalf("the trash still has %+v", item)
		}
	}
}

func TestTemplatesCarryPages(t *testing.T) {
	f := newPageFixture(t)
	owner := addField(f.ada, f.tasks.ID, "Owner", "collaborator", nil)
	link := addField(f.ada, f.tasks.ID, "Entries", "link", linkBody(f.log.ID, "", ""))
	entry := addRecords(f.ada, f.log, "An entry")[0]
	me := f.ada.session().User.ID
	first := createPage(f.ada, f.base.ID, "First")
	page := createPage(f.ada, f.base.ID, "Work",
		pageBlock("b1", "zz_items", 0, itemsProps{TableID: f.tasks.ID, FieldIDs: []uuid.UUID{f.count.ID}, ViewID: &f.view.ID, PageID: &first.ID,
			Filter: &api.Filter{Operator: "and", Args: []api.Filter{
				{Operator: "eq", FieldID: &owner.ID, Value: me.String()},
				{Operator: "eq", FieldID: &owner.ID, Value: map[string]any{"var": "me"}},
				{Operator: "eq", FieldID: &link.ID, Value: entry.ID.String()}}}}),
		pageBlock("b2", "zz_items", 1, itemsProps{TableID: f.tasks.ID, AutomationID: &f.auto.ID}))
	patchPage(f.ada, page.ID, pages.UpdateInput{Operations: []pages.Operation{{Op: pages.OpSetVariables, Variables: []pages.Variable{
		{Name: "who", Type: pages.VarPerson, Default: toJSON(me)},
		{Name: "entry", Type: pages.VarRecord, TableID: &f.log.ID, Default: toJSON(entry.ID)}}}}})

	doc, raw, _ := exportTemplate(f.ada, f.base.ID, true)
	if len(doc.Pages) != 2 || strings.Contains(raw, me.String()) {
		t.Fatalf("the template names a member or has %d pages: %s", len(doc.Pages), raw)
	}
	for _, records := range []bool{true, false} {
		body := map[string]any{"template": doc, "includeRecords": records}
		base := importOK(f.ada, f.ws.ID, body)
		list := listPages(f.ada, base.ID)
		if len(list) != 2 || list[1].Name != "Work" || list[1].Access != pages.AccessBase {
			t.Fatalf("imported pages: %+v", list)
		}
		got := getPage(f.ada, list[1].ID)
		text := jsonOf(got.Document)
		for what, id := range map[string]uuid.UUID{"table": f.tasks.ID, "field": f.count.ID, "view": f.view.ID, "page": first.ID, "automation": f.auto.ID, "link": link.ID} {
			if strings.Contains(text, id.String()) {
				t.Errorf("the imported page names the source's %s: %s", what, text)
			}
		}
		if records && (strings.Contains(text, entry.ID.String()) || !strings.Contains(text, `"default"`)) {
			t.Errorf("the imported page does not name the imported record: %s", text)
		}
		if !strings.Contains(text, list[0].ID.String()) || !strings.Contains(text, `"var":"me"`) {
			t.Errorf("the imported page lost something: %s", text)
		}
		// The automation is not in a template, so that alone is missing.
		if codes := problemCodes(got.Problems); !slices.Equal(codes, []string{pages.CodeUnknownAuto}) {
			t.Errorf("problems %+v", got.Problems)
		}
	}

	doc.Pages[0].Document = []byte(`{"version":1,"blocks":[{"id":"b1","type":"heading","x":0,"y":0,"w":99,"h":1,"props":{"text":"x"}}]}`)
	importTemplate(f.ada, f.ws.ID, map[string]any{"template": doc}).refused(http.StatusUnprocessableEntity, "First")
}
