package integration

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
)

// M7-D11: the tree and network view kinds (internal/views/tree.go,
// network.go). The pictures read through the traversal API and the records
// API, so what they may show is tested in traverse_test.go; this file holds
// what the view kinds add: their settings, hidden fields in them, and the
// read-only share link.

func (g *graph) newView(c *client, table api.Table, kind, name string, config map[string]any) response {
	g.s.t.Helper()
	var view api.View
	c.ok(http.MethodPost, url("tables", table.ID.String(), "views"), map[string]any{"name": name, "kind": kind}, &view)
	return c.send(http.MethodPatch, url("views", view.ID.String()), map[string]any{"config": config})
}

func TestTreeAndNetworkViewSettingsAreChecked(t *testing.T) {
	g := newGraph(t)
	hierarchy := map[string]any{"tree": map[string]any{"hierarchyFieldId": g.parent.ID.String()}}
	g.newView(g.ada, g.depts, "tree", "Org chart", hierarchy).wantStatus(http.StatusOK)

	// A link field that is no hierarchy, a field of another kind and a
	// network setting on a tree are refused.
	plain := addField(g.ada, g.depts.ID, "Related", "link", linkBody(g.depts.ID, "", ""))
	g.newView(g.ada, g.depts, "tree", "Plain", map[string]any{"tree": map[string]any{"hierarchyFieldId": plain.ID.String()}}).
		refused(http.StatusUnprocessableEntity, "hierarchy")
	g.newView(g.ada, g.depts, "tree", "Name", map[string]any{"tree": map[string]any{"hierarchyFieldId": g.deptName.ID.String()}}).
		refused(http.StatusUnprocessableEntity, "hierarchy")
	g.newView(g.ada, g.depts, "tree", "Wrong", map[string]any{"network": map[string]any{"depth": 2}}).
		refused(http.StatusUnprocessableEntity, "network view")

	// A network view reaches 1 to 3 links, from at most 20 records.
	start := []string{g.p["Ann"].ID.String()}
	g.newView(g.ada, g.people, "network", "Circle", map[string]any{"network": map[string]any{
		"startRecordIds": start, "depth": 3, "linkFieldIds": []string{g.knows.ID.String()},
	}}).wantStatus(http.StatusOK)
	g.newView(g.ada, g.people, "network", "Far", map[string]any{"network": map[string]any{"startRecordIds": start, "depth": 4}}).
		refused(http.StatusUnprocessableEntity, "1 to 3")
	many := make([]string, 21)
	for i := range many {
		many[i] = uuid.NewString()
	}
	g.newView(g.ada, g.people, "network", "Everyone", map[string]any{"network": map[string]any{"startRecordIds": many}}).
		refused(http.StatusUnprocessableEntity, "at most 20")
	g.newView(g.ada, g.people, "network", "Colours", map[string]any{"network": map[string]any{"colorFieldId": g.personName.ID.String()}}).
		refused(http.StatusUnprocessableEntity, "single select")
}

func TestATreeViewDoesNotNameAHiddenHierarchyField(t *testing.T) {
	g := newGraph(t)
	viewer := g.s.member(g.ws.ID, "viewer@example.org", "Viewer", authz.RoleViewer)
	g.newView(g.ada, g.depts, "tree", "Org chart", map[string]any{"tree": map[string]any{"hierarchyFieldId": g.parent.ID.String()}}).
		wantStatus(http.StatusOK)
	hide := api.RoleFieldAccess{Editor: "edit", Commenter: "edit", Viewer: "hide"}
	g.ada.ok(http.MethodPut, url("tables", g.depts.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"},
		Fields: []api.FieldAccessRule{{FieldID: g.parent.ID, Access: hide}},
	}, nil)
	body := string(viewer.send(http.MethodGet, url("tables", g.depts.ID.String(), "views"), nil).body)
	if strings.Contains(body, g.parent.ID.String()) || strings.Contains(body, "hierarchyFieldId") {
		t.Errorf("the view of a viewer names the hidden hierarchy field: %s", body)
	}
	if owner := string(g.ada.send(http.MethodGet, url("tables", g.depts.ID.String(), "views"), nil).body); !strings.Contains(owner, g.parent.ID.String()) {
		t.Errorf("the owner lost the tree setting: %s", owner)
	}
}

// A shared tree or network view is the read-only list of the view's records,
// like every other kind: the pictures need the app. The view's own filter,
// including the graph operators with their caps, still decides which records
// the link shows, and a hidden field is neither shown nor needed.
func TestSharedTreeViewShowsTheFilteredRecordsOnly(t *testing.T) {
	g := newGraph(t)
	var view api.View
	g.ada.ok(http.MethodPost, url("tables", g.depts.ID.String(), "views"), map[string]any{"name": "Below Sales", "kind": "tree"}, &view)
	g.ada.ok(http.MethodPatch, url("views", view.ID.String()), map[string]any{"config": map[string]any{
		"tree":   map[string]any{"hierarchyFieldId": g.parent.ID.String()},
		"filter": api.Filter{Operator: "descendant_of", FieldID: &g.parent.ID, Value: g.d["Sales"].ID.String()},
	}}, nil)
	var link struct {
		Path string `json:"path"`
	}
	g.ada.ok(http.MethodPost, url("views", view.ID.String(), "link"), map[string]any{}, &link)
	page := string(g.s.browser().send(http.MethodGet, link.Path, nil).body)
	for _, want := range []string{"EMEA", "APAC", "Berlin"} {
		if !strings.Contains(page, ">"+want+"<") {
			t.Errorf("the shared tree misses %s: %.400s", want, page)
		}
	}
	for _, not := range []string{"HQ", "Ops", "Sales"} {
		if strings.Contains(page, ">"+not+"<") {
			t.Errorf("the shared tree shows %s, which is not below Sales", not)
		}
	}

	// A filter that does not name a hierarchy field fails at the link and
	// shows nothing, the same as in the app.
	var network api.View
	g.ada.ok(http.MethodPost, url("tables", g.people.ID.String(), "views"), map[string]any{"name": "Near Ann", "kind": "network"}, &network)
	g.ada.ok(http.MethodPatch, url("views", network.ID.String()), map[string]any{"config": map[string]any{
		"network": map[string]any{"startRecordIds": []string{g.p["Ann"].ID.String()}, "depth": 1},
		"filter":  api.Filter{Operator: "within_links_of", FieldID: &g.knows.ID, Value: map[string]any{"record": g.p["Ann"].ID.String(), "depth": 1}},
	}}, nil)
	g.ada.ok(http.MethodPost, url("views", network.ID.String(), "link"), map[string]any{}, &link)
	page = string(g.s.browser().send(http.MethodGet, link.Path, nil).body)
	for _, want := range []string{"Bob", "Cy"} {
		if !strings.Contains(page, ">"+want+"<") {
			t.Errorf("the shared network misses %s: %.400s", want, page)
		}
	}
	for _, not := range []string{"Dee", "Eve", "Fay"} {
		if strings.Contains(page, ">"+not+"<") {
			t.Errorf("the shared network shows %s, who is more than one link from Ann", not)
		}
	}

	// A table hidden from viewers is not served through its link.
	g.ada.ok(http.MethodPut, url("tables", g.depts.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "hide"}, Fields: []api.FieldAccessRule{},
	}, nil)
	g.ada.ok(http.MethodPost, url("views", view.ID.String(), "link"), map[string]any{}, &link)
	g.s.browser().send(http.MethodGet, link.Path, nil).wantStatus(http.StatusNotFound)
}
