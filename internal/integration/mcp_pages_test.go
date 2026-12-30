package integration

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/pages"
)

// The page tools of the MCP endpoint (M8-P10), through HTTP.

type mcpPageFixture struct {
	*mcpSchemaFixture
	stage api.Field
	open  api.View
}

func newMCPPageFixture(t *testing.T) *mcpPageFixture {
	f := &mcpPageFixture{mcpSchemaFixture: newMCPSchemaFixture(t)}
	f.stage = addField(f.ada, f.deals.ID, "Stage", "singleSelect", map[string]any{
		"options": []map[string]string{{"name": "Open", "color": "#2457e6"}, {"name": "Won", "color": "#0a8a3a"}}})
	f.open = createView(f.ada, f.deals.ID, "Pipeline")
	return f
}

// salesPage is a document that names things by name.
func salesPage() map[string]any {
	return map[string]any{
		"variables": []any{map[string]any{"name": "status", "type": "select", "table": "Deals", "field": "Stage", "default": "Open"}},
		"blocks": []any{
			map[string]any{"id": "b1", "type": "heading", "x": 0, "y": 0, "w": 12, "h": 1, "props": map[string]any{"text": "Deals"}},
			map[string]any{"id": "b2", "type": "view", "x": 0, "y": 1, "w": 12, "h": 8, "props": map[string]any{
				"table": "deals", "view": "Pipeline",
				"filter": map[string]any{"operator": "and", "args": []any{
					map[string]any{"operator": "eq", "field": "Stage", "value": map[string]any{"var": "status"}},
					map[string]any{"operator": "neq", "field": "Stage", "value": "Won"},
				}}}},
			map[string]any{"id": "", "type": "button", "x": 0, "y": 9, "w": 3, "h": 1, "props": map[string]any{
				"label": "New deal", "table": "Deals", "action": map[string]any{"type": "create_record",
					"values": []any{map[string]any{"field": "Stage", "value": "Open"}}}}},
		},
	}
}

func (f *mcpPageFixture) stored() int {
	return f.s.count(`SELECT (SELECT count(*) FROM deskdb.pages) + (SELECT count(*) FROM deskdb.page_versions)`)
}

func toolProblems(answer map[string]any) (codes []string) {
	list, _ := answer["problems"].([]any)
	for _, p := range list {
		codes = append(codes, p.(map[string]any)["code"].(string))
	}
	slices.Sort(codes)
	return codes
}

func blockIn(answer map[string]any, id string) map[string]any {
	for _, b := range answer["document"].(map[string]any)["blocks"].([]any) {
		if block := b.(map[string]any); block["id"] == id {
			return block
		}
	}
	return nil
}

func TestMCPPageToolsFollowTheCapability(t *testing.T) {
	f := newMCPPageFixture(t)
	reading := []string{"deskdb_get_page", "deskdb_list_blocks"}
	writing := []string{"deskdb_create_page", "deskdb_delete_page", "deskdb_update_page"}
	page := createPage(f.ada, f.base.ID, "Work", heading("b1", 0, "One"))
	for name, c := range map[string]struct {
		m      mcpClient
		writes bool
	}{"read": {f.ro, false}, "records": {f.records, false}, "delete": {f.del, false}, "schema": {f.schema, true}, "one base": {f.scoped, true}} {
		seen := c.m.toolNames()
		for _, tool := range reading {
			if !slices.Contains(seen, tool) {
				t.Errorf("the %s token does not see %s", name, tool)
			}
		}
		for _, tool := range writing {
			if slices.Contains(seen, tool) != c.writes {
				t.Errorf("the %s token and %s: listed is %v", name, tool, !c.writes)
			}
			if _, msg := c.m.callRaw(tool, map[string]any{"base": "CRM", "page": "Work", "name": "X"}); !c.writes && !strings.Contains(msg, "may not change pages") && !strings.Contains(msg, "not valid") {
				t.Errorf("the %s token and %s: %q", name, tool, msg)
			}
		}
		if !c.writes {
			got := data(c.m.call("deskdb_get_page", map[string]any{"base": "CRM", "page": "work"}))
			if head := got["page"].(map[string]any); head["id"] != page.ID.String() || head["canEdit"] != false {
				t.Errorf("the %s token reads %v", name, head)
			}
			if len(data(c.m.call("deskdb_list_blocks", nil))["blocks"].([]any)) < 6 {
				t.Errorf("the %s token does not get the blocks", name)
			}
		}
		// A token for pages can take back what it did to them.
		if c.writes && !slices.Contains(seen, "deskdb_undo") {
			t.Errorf("the %s token does not see deskdb_undo", name)
		}
	}
}

func TestMCPPageFromNamesToUndo(t *testing.T) {
	f := newMCPPageFixture(t)
	args := func(dry bool) map[string]any {
		return map[string]any{"base": "CRM", "name": "Sales", "icon": "📈", "document": salesPage(), "dry_run": dry}
	}

	// The dry run shows the page with ids and saves nothing.
	dry := data(f.schema.call("deskdb_create_page", args(true)))
	props, _ := blockIn(dry, "b2")["props"].(map[string]any)
	if dry["dryRun"] != true || len(toolProblems(dry)) != 0 || dry["changeId"] != nil || props["tableId"] != f.deals.ID.String() ||
		props["table"] != "Deals" || props["viewId"] != f.open.ID.String() || props["view"] != "Pipeline" || f.stored() != 0 {
		t.Fatalf("dry run: %v; %d rows", dry, f.stored())
	}

	made := data(f.schema.call("deskdb_create_page", args(false)))
	id := uuid.MustParse(made["page"].(map[string]any)["id"].(string))
	page := getPage(f.ada, id)
	won := selectOptionID(t, f.stage, "Won")
	raw, _ := json.Marshal(page.Document)
	if page.Name != "Sales" || page.Icon != "📈" || len(page.Problems) != 0 || len(page.Document.Blocks) != 3 || page.Document.Blocks[2].ID != "b3" ||
		!strings.Contains(string(raw), won) || strings.Contains(string(raw), "Pipeline") {
		t.Fatalf("stored: %s, problems %+v", raw, page.Problems)
	}

	// What the tool shows can be written back, and that changes nothing.
	read := data(f.schema.call("deskdb_get_page", map[string]any{"page": id.String()}))
	same := data(f.schema.call("deskdb_update_page", map[string]any{"page": id.String(), "document": read["document"]}))
	if same["changeId"] != nil || same["page"].(map[string]any)["version"] != float64(1) {
		t.Fatalf("writing the same: %v", same)
	}

	// Operations: only the blocks they change come with props.
	change := func(dry bool) map[string]any {
		return data(f.schema.call("deskdb_update_page", map[string]any{"base": "CRM", "page": "Sales", "name": "Sales now", "dry_run": dry, "base_version": 1,
			"operations": []any{
				map[string]any{"op": "set", "blockId": "b1", "props": map[string]any{"text": "All deals"}},
				map[string]any{"op": "remove", "blockId": "b3"},
				map[string]any{"op": "add", "block": map[string]any{"id": "", "type": "links", "x": 0, "y": 9, "w": 4, "h": 1,
					"props": map[string]any{"items": []any{map[string]any{"table": "Companies"}}}}},
			}}))
	}
	if d := change(true); d["dryRun"] != true || getPage(f.ada, id).Version != 1 {
		t.Fatalf("dry run: %v", d)
	}
	next := change(false)
	if next["page"].(map[string]any)["version"] != float64(2) || next["page"].(map[string]any)["name"] != "Sales now" ||
		blockIn(next, "b1")["props"] == nil || blockIn(next, "b2")["propsOmitted"] != true || blockIn(next, "b2")["props"] != nil {
		t.Fatalf("after the operations: %v", next)
	}
	if now := getPage(f.ada, id); !strings.Contains(string(now.Document.Blocks[2].Props), f.companies.ID.String()) {
		t.Fatalf("the link: %s", now.Document.Blocks[2].Props)
	}
	if _, msg := f.schema.callRaw("deskdb_update_page", map[string]any{"page": id.String(), "name": "Old", "base_version": 1}); !strings.Contains(msg, "version 2") {
		t.Fatalf("an old version: %q", msg)
	}

	// Undo with the same token puts the version before back.
	f.schema.call("deskdb_undo", map[string]any{"change_id": next["changeId"]})
	if back := getPage(f.ada, id); back.Name != "Sales" || len(back.Document.Blocks) != 3 || string(toJSON(back.Document)) != string(raw) {
		t.Fatalf("after the undo: %+v", back)
	}
	gone := data(f.schema.call("deskdb_delete_page", map[string]any{"base": "CRM", "page": "Sales"}))
	f.ada.send(http.MethodGet, pagePath(id), nil).wantStatus(http.StatusNotFound)
	f.schema.call("deskdb_undo", map[string]any{"change_id": gone["changeId"]})
	if back := getPage(f.ada, id); back.Name != "Sales" {
		t.Fatalf("after the undo of the delete: %+v", back)
	}
	f.schema.call("deskdb_undo", map[string]any{"change_id": made["changeId"]})
	f.ada.send(http.MethodGet, pagePath(id), nil).wantStatus(http.StatusNotFound)
	if rows := f.schema.call("deskdb_get_page", map[string]any{"base": "CRM"}); len(rows["data"].([]any)) != 0 || rows["hint"] == "" {
		t.Fatalf("pages left: %v", rows)
	}
}

func TestMCPPageProblemsComeAllAtOnce(t *testing.T) {
	f := newMCPPageFixture(t)
	createView(f.ada, f.companies.ID, "Pipeline")
	block := func(y int, kind string, props map[string]any) map[string]any {
		return map[string]any{"id": "", "type": kind, "x": 0, "y": y, "w": 12, "h": 1, "props": props}
	}
	bad := map[string]any{"blocks": []any{
		block(0, "view", map[string]any{"table": "Dealz", "view": "Pipeline"}),
		block(0, "heading", map[string]any{"text": ""}), // overlaps, and has no text
		block(2, "links", map[string]any{"items": []any{map[string]any{"view": "Pipeline"}}}),
		block(3, "view", map[string]any{"table": "Deals", "view": "Pipeline", "filter": map[string]any{"operator": "eq", "field": "Stage", "value": "Lost"}}),
		block(4, "carousel", map[string]any{}),
	}}
	dry := data(f.schema.call("deskdb_create_page", map[string]any{"base": "CRM", "name": "Bad", "document": bad, "dry_run": true}))
	want := []string{pages.CodeName, pages.CodeName, pages.CodeFilter, pages.CodeInvalid, pages.CodeOverlap, pages.CodeUnknownBlock, pages.CodeUnknownTable}
	slices.Sort(want)
	if got := toolProblems(dry); !slices.Equal(got, want) {
		t.Errorf("problems %v, want %v: %v", got, want, dry["problems"])
	}
	_, msg := f.schema.callRaw("deskdb_create_page", map[string]any{"base": "CRM", "name": "Bad", "document": bad})
	for _, part := range []string{"Nothing was changed", `"Dealz"`, "overlaps", "carousel"} {
		if !strings.Contains(msg, part) {
			t.Errorf("%q is not in %s", part, msg)
		}
	}

	// A document over the limits is a problem like the others.
	var many, long []any
	for i := range 41 {
		many = append(many, block(i, "divider", map[string]any{}))
	}
	for i := range 8 {
		long = append(long, block(i, "text", map[string]any{"markdown": strings.Repeat("x", 9900)}))
	}
	for code, blocks := range map[string][]any{pages.CodeTooManyBlocks: many, pages.CodeTooLarge: long} {
		res := f.schema.call("deskdb_create_page", map[string]any{"base": "CRM", "name": "Big", "document": map[string]any{"blocks": blocks}, "dry_run": true})
		if got := toolProblems(data(res)); !slices.Equal(got, []string{code}) || len(data(res)["document"].(map[string]any)["blocks"].([]any)) != len(blocks) {
			t.Errorf("%s: %v", code, got)
		}
		if _, msg := f.schema.callRaw("deskdb_create_page", map[string]any{"base": "CRM", "name": "Big", "document": map[string]any{"blocks": blocks}}); !strings.Contains(msg, "Split it into two pages") {
			t.Errorf("%s: %q", code, msg)
		}
	}
	if f.stored() != 0 {
		t.Errorf("%d rows were written", f.stored())
	}

	// Operations: a step that cannot run, and a name nothing has.
	page := createPage(f.ada, f.base.ID, "Work", heading("b1", 0, "One"))
	steps := []any{map[string]any{"op": "remove", "blockId": "b7"},
		map[string]any{"op": "add", "block": block(1, "view", map[string]any{"table": "Deals", "view": "Nope"})}}
	dry = data(f.schema.call("deskdb_update_page", map[string]any{"page": page.ID.String(), "operations": steps, "dry_run": true}))
	if got := toolProblems(dry); !slices.Equal(got, []string{pages.CodeOperation, pages.CodeUnknownView}) {
		t.Errorf("problems of the operations: %v", dry["problems"])
	}
	if _, msg := f.schema.callRaw("deskdb_update_page", map[string]any{"page": page.ID.String(), "operations": steps}); !strings.Contains(msg, `"Nope"`) || getPage(f.ada, page.ID).Version != 1 {
		t.Errorf("refused operations: %q", msg)
	}
}

func TestMCPPageToolsStayInTheirBase(t *testing.T) {
	f := newMCPPageFixture(t)
	secret := createPage(f.ada, f.other.ID, "Hidden", heading("b1", 0, "Secret"))
	for tool, args := range map[string]map[string]any{
		"deskdb_get_page":    {"page": secret.ID.String()},
		"deskdb_update_page": {"page": secret.ID.String(), "name": "Mine"},
		"deskdb_delete_page": {"page": secret.ID.String()},
		"deskdb_create_page": {"base": "Archive", "name": "Mine"},
	} {
		if _, msg := f.scoped.callRaw(tool, args); msg == "" || strings.Contains(msg, "Hidden") {
			t.Errorf("%s in a base outside the token: %q", tool, msg)
		}
	}
	// A table of the other base is no name here, and its id is refused.
	for _, props := range []map[string]any{{"items": []any{map[string]any{"table": "Elsewhere"}}}, {"items": []any{map[string]any{"tableId": f.elsewhere.ID.String()}}}} {
		dry := data(f.schema.call("deskdb_create_page", map[string]any{"base": "CRM", "name": "X", "dry_run": true, "document": map[string]any{
			"blocks": []any{map[string]any{"id": "b1", "type": "links", "x": 0, "y": 0, "w": 3, "h": 1, "props": props}}}}))
		if got := toolProblems(dry); !slices.Equal(got, []string{pages.CodeUnknownTable}) {
			t.Errorf("a table of another base: %v", dry["problems"])
		}
	}

	// Who sees a page is not for agents.
	if _, msg := f.schema.callRaw("deskdb_update_page", map[string]any{"page": secret.ID.String(), "access": "draft"}); !strings.Contains(msg, "access") {
		t.Errorf("changing access: %q", msg)
	}

	// Two pages with one name need the id, and a page that no longer fits its base says so.
	first := createPage(f.ada, f.base.ID, "Twin", pageBlock("b1", "view", 0, map[string]any{"tableId": f.deals.ID, "viewId": f.open.ID}))
	createPage(f.ada, f.base.ID, "Twin")
	if _, msg := f.schema.callRaw("deskdb_get_page", map[string]any{"base": "CRM", "page": "Twin"}); !strings.Contains(msg, first.ID.String()) {
		t.Errorf("two pages with one name: %q", msg)
	}
	f.ada.send(http.MethodDelete, url("views", f.open.ID.String()), nil).wantStatus(http.StatusNoContent)
	if got := data(f.schema.call("deskdb_get_page", map[string]any{"page": first.ID.String()})); !slices.Contains(toolProblems(got), pages.CodeUnknownView) {
		t.Errorf("a page that drifted: %v", got)
	}
	if got := data(f.ro.call("deskdb_get_page", map[string]any{"page": first.ID.String()})); got["problems"] != nil {
		t.Errorf("a reader gets problems: %v", got)
	}
}

// A person who may not see a table or a field does not learn its name.
func TestMCPPageKeepsHiddenNames(t *testing.T) {
	f := newMCPPageFixture(t)
	page := createPage(f.ada, f.base.ID, "Work", pageBlock("b1", "view", 0, map[string]any{"tableId": f.deals.ID, "viewId": f.open.ID,
		"filter": api.Filter{Operator: "isNotEmpty", FieldID: &f.stage.ID}}))
	hide := func(table string, fields []api.FieldAccessRule) {
		f.ada.ok(http.MethodPut, url("tables", f.deals.ID.String(), "permissions"), api.TableAccessRequest{
			Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: table}, Fields: fields}, nil)
	}
	viewer := f.s.member(f.ws.ID, "vic@example.org", "Vic", authz.RoleViewer)
	m := mcpClient{t: t, s: f.s, token: createGrantToken(viewer, "vic", api.TokenGrant{WorkspaceID: f.ws.ID, Capabilities: []string{"read"}}).Secret}
	hide("edit", []api.FieldAccessRule{{FieldID: f.stage.ID, Access: api.RoleFieldAccess{Editor: "edit", Commenter: "edit", Viewer: "hide"}}})
	raw := string(toJSON(m.call("deskdb_get_page", map[string]any{"page": page.ID.String()})))
	if !strings.Contains(raw, `"Deals"`) || strings.Contains(raw, "Stage") || strings.Contains(raw, f.stage.ID.String()) {
		t.Errorf("with a hidden field: %s", raw)
	}
	hide("none", nil)
	raw = string(toJSON(m.call("deskdb_get_page", map[string]any{"page": page.ID.String()})))
	if strings.Contains(raw, "Deals") || strings.Contains(raw, "Pipeline") || strings.Contains(raw, f.deals.ID.String()) {
		t.Errorf("with a hidden table: %s", raw)
	}
}
