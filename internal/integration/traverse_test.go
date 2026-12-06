package integration

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/traverse"
)

// M7-D05: hierarchies and graph queries over links (internal/traverse, the
// hierarchy option of a link field, the operators descendant_of, ancestor_of
// and within_links_of, and the MCP tool deskdb_traverse).

func init() {
	roleCases = append(roleCases,
		// A walk is a read. The case makes sure the table has a link field to
		// walk, as the first owner.
		roleCase{"traverseBase", authz.ActionRead, func(f *roleFixture, c *client) response {
			link := f.ensureSelfLink()
			return c.send(http.MethodPost, url("bases", f.base.ID.String(), "traverse"), traverse.Request{
				Mode: traverse.ModeNeighbours, TableID: f.table.ID, Start: []uuid.UUID{f.record.ID},
				LinkFieldIDs: []uuid.UUID{link.ID},
			})
		}},
	)
	auditReadOnly = append(auditReadOnly, "traverseBase")
}

// ensureSelfLink gives the fixture table a link to itself, once.
func (f *roleFixture) ensureSelfLink() api.Field {
	f.s.t.Helper()
	table := getTable(f.ada, f.table.ID)
	for _, field := range table.Fields {
		if field.Name == "Related" {
			return field
		}
	}
	return addField(f.ada, f.table.ID, "Related", "link", linkBody(f.table.ID, "", ""))
}

// graph is a base with a tree of departments (a hierarchy), people who know
// each other (a network with a loop) and projects with teams: three tables
// that are linked to each other.
type graph struct {
	s                         *server
	ada                       *client
	ws                        api.WorkspaceInfo
	base                      api.Base
	depts, people, projects   api.Table
	deptName, personName, prj api.Field
	parent                    api.Field // Departments: hierarchy
	dept                      api.Field // People: link to Departments
	knows                     api.Field // People: link to People
	team                      api.Field // Projects: link to People
	d, p, pr                  map[string]api.Record
}

func newGraph(t *testing.T) *graph {
	s := startConfigured(t, nil)
	ada, ws := s.admin()
	g := &graph{s: s, ada: ada, ws: ws, d: map[string]api.Record{}, p: map[string]api.Record{}, pr: map[string]api.Record{}}
	g.base = createBase(ada, ws.ID, "Org")
	g.depts = createTable(ada, g.base.ID, "Departments")
	g.people = createTable(ada, g.base.ID, "People")
	g.projects = createTable(ada, g.base.ID, "Projects")
	g.deptName, g.personName, g.prj = primary(ada, g.depts), primary(ada, g.people), primary(ada, g.projects)
	hierarchy := linkBody(g.depts.ID, "", "")
	hierarchy["hierarchy"] = true
	g.parent = addField(ada, g.depts.ID, "Parent", "link", hierarchy)
	g.dept = addField(ada, g.people.ID, "Dept", "link", linkBody(g.depts.ID, "", ""))
	g.knows = addField(ada, g.people.ID, "Knows", "link", linkBody(g.people.ID, "", ""))
	g.team = addField(ada, g.projects.ID, "Team", "link", linkBody(g.people.ID, "", ""))

	for _, r := range addRecords(ada, g.depts, "HQ", "Sales", "Ops", "EMEA", "APAC", "Berlin") {
		g.d[g.name(r, g.deptName)] = r
	}
	for _, r := range addRecords(ada, g.people, "Ann", "Bob", "Cy", "Dee", "Eve", "Fay") {
		g.p[g.name(r, g.personName)] = r
	}
	for _, r := range addRecords(ada, g.projects, "Apollo", "Gemini") {
		g.pr[g.name(r, g.prj)] = r
	}
	set := func(table api.Table, field api.Field, from api.Record, to ...api.Record) {
		ids := make([]string, len(to))
		for i, r := range to {
			ids[i] = r.ID.String()
		}
		updateRecords(ada, table.ID, api.RecordPatch{ID: from.ID, Values: map[string]any{field.ID.String(): ids}})
	}
	// HQ > Sales > EMEA > Berlin, Sales > APAC, HQ > Ops.
	d := g.d
	set(g.depts, g.parent, d["Sales"], d["HQ"])
	set(g.depts, g.parent, d["Ops"], d["HQ"])
	set(g.depts, g.parent, d["EMEA"], d["Sales"])
	set(g.depts, g.parent, d["APAC"], d["Sales"])
	set(g.depts, g.parent, d["Berlin"], d["EMEA"])
	p := g.p
	set(g.people, g.dept, p["Ann"], d["Sales"])
	set(g.people, g.dept, p["Bob"], d["EMEA"])
	set(g.people, g.dept, p["Cy"], d["Berlin"])
	set(g.people, g.dept, p["Dee"], d["Ops"])
	// Ann > Bob > Cy > Ann is a loop; Cy > Dee > Eve leads out of it. Fay is alone.
	set(g.people, g.knows, p["Ann"], p["Bob"])
	set(g.people, g.knows, p["Bob"], p["Cy"])
	set(g.people, g.knows, p["Cy"], p["Ann"], p["Dee"])
	set(g.people, g.knows, p["Dee"], p["Eve"])
	set(g.projects, g.team, g.pr["Apollo"], p["Ann"], p["Dee"])
	set(g.projects, g.team, g.pr["Gemini"], p["Eve"])
	return g
}

func (g *graph) name(r api.Record, field api.Field) string {
	return fmt.Sprint(r.Values[field.ID.String()])
}

func (g *graph) path() string { return url("bases", g.base.ID.String(), "traverse") }

// walk asks the REST endpoint and decodes the answer.
func (g *graph) walk(c *client, req traverse.Request) traverse.Result {
	g.s.t.Helper()
	var res traverse.Result
	r := c.send(http.MethodPost, g.path(), req)
	r.wantStatus(http.StatusOK)
	r.into(&res)
	return res
}

// labels are the labels of the nodes by depth: "Sales" at 0, "EMEA APAC" at 1.
func labelsByDepth(res traverse.Result) map[int][]string {
	out := map[int][]string{}
	for _, n := range res.Nodes {
		out[n.Depth] = append(out[n.Depth], n.Label)
	}
	for _, l := range out {
		slices.Sort(l)
	}
	return out
}

func labelsOf(res traverse.Result) []string {
	var out []string
	for _, n := range res.Nodes {
		out = append(out, n.Label)
	}
	slices.Sort(out)
	return out
}

func sameStrings(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	want = slices.Clone(want)
	slices.Sort(want)
	got = slices.Clone(got)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("%s: got %v, want %v", what, got, want)
	}
}

func TestTraverseSubtreeAndAncestorsFollowAHierarchy(t *testing.T) {
	g := newGraph(t)
	res := g.walk(g.ada, traverse.Request{Mode: traverse.ModeSubtree, TableID: g.depts.ID, Start: []uuid.UUID{g.d["Sales"].ID}})
	got := labelsByDepth(res)
	if !slices.Equal(got[0], []string{"Sales"}) || !slices.Equal(got[1], []string{"APAC", "EMEA"}) || !slices.Equal(got[2], []string{"Berlin"}) || len(res.Nodes) != 4 {
		t.Fatalf("the subtree of Sales by depth: %v", got)
	}
	if res.Truncated || len(res.Edges) != 3 {
		t.Fatalf("truncated %v, %d edges, want a whole answer with 3 edges", res.Truncated, len(res.Edges))
	}
	for _, e := range res.Edges {
		if e.FieldID != g.parent.ID {
			t.Errorf("an edge over %s, want the Parent field", e.FieldID)
		}
	}
	// An edge reads from the child that holds the link to its parent.
	for _, e := range res.Edges {
		if e.To == g.d["Berlin"].ID {
			t.Errorf("Berlin is a parent in %+v", e)
		}
	}
	for _, n := range res.Nodes {
		if n.TableID != g.depts.ID {
			t.Errorf("%s is in table %s", n.Label, n.TableID)
		}
	}

	res = g.walk(g.ada, traverse.Request{Mode: traverse.ModeAncestors, TableID: g.depts.ID, Start: []uuid.UUID{g.d["Berlin"].ID}})
	got = labelsByDepth(res)
	if !slices.Equal(got[0], []string{"Berlin"}) || !slices.Equal(got[1], []string{"EMEA"}) || !slices.Equal(got[2], []string{"Sales"}) || !slices.Equal(got[3], []string{"HQ"}) {
		t.Fatalf("the ancestors of Berlin by depth: %v", got)
	}

	// maxDepth narrows the walk.
	res = g.walk(g.ada, traverse.Request{Mode: traverse.ModeSubtree, TableID: g.depts.ID, Start: []uuid.UUID{g.d["HQ"].ID}, MaxDepth: 1})
	sameStrings(t, "HQ to depth 1", labelsOf(res), "HQ", "Sales", "Ops")

	// Both directions of a hierarchy field.
	res = g.walk(g.ada, traverse.Request{Mode: traverse.ModeNeighbours, TableID: g.depts.ID, Start: []uuid.UUID{g.d["EMEA"].ID},
		LinkFieldIDs: []uuid.UUID{g.parent.ID}, MaxDepth: 1})
	sameStrings(t, "EMEA, both ways", labelsOf(res), "EMEA", "Sales", "Berlin")
	res = g.walk(g.ada, traverse.Request{Mode: traverse.ModeNeighbours, TableID: g.depts.ID, Start: []uuid.UUID{g.d["EMEA"].ID},
		LinkFieldIDs: []uuid.UUID{g.parent.ID}, MaxDepth: 1, Direction: traverse.DirectionOut})
	sameStrings(t, "EMEA, out", labelsOf(res), "EMEA", "Sales")
	res = g.walk(g.ada, traverse.Request{Mode: traverse.ModeNeighbours, TableID: g.depts.ID, Start: []uuid.UUID{g.d["EMEA"].ID},
		LinkFieldIDs: []uuid.UUID{g.parent.ID}, MaxDepth: 1, Direction: traverse.DirectionIn})
	sameStrings(t, "EMEA, in", labelsOf(res), "EMEA", "Berlin")
}

func TestTraverseNeighboursOfANetworkWithALoop(t *testing.T) {
	g := newGraph(t)
	res := g.walk(g.ada, traverse.Request{Mode: traverse.ModeNeighbours, TableID: g.people.ID, Start: []uuid.UUID{g.p["Ann"].ID},
		LinkFieldIDs: []uuid.UUID{g.knows.ID}, MaxDepth: 6})
	got := labelsByDepth(res)
	if !slices.Equal(got[0], []string{"Ann"}) || !slices.Equal(got[1], []string{"Bob", "Cy"}) || !slices.Equal(got[2], []string{"Dee"}) || !slices.Equal(got[3], []string{"Eve"}) {
		t.Fatalf("the network around Ann by depth: %v", got)
	}
	// Every person once, every link once, the loop included.
	if len(res.Nodes) != 5 || len(res.Edges) != 5 || res.Truncated {
		t.Fatalf("%d nodes, %d edges, truncated %v", len(res.Nodes), len(res.Edges), res.Truncated)
	}
	// Following the links in the direction they point reaches Eve through the loop only.
	res = g.walk(g.ada, traverse.Request{Mode: traverse.ModeSubtree, TableID: g.people.ID, Start: []uuid.UUID{g.p["Ann"].ID},
		LinkFieldIDs: []uuid.UUID{g.knows.ID}})
	sameStrings(t, "what Ann leads to", labelsOf(res), "Ann", "Bob", "Cy", "Dee", "Eve")
	res = g.walk(g.ada, traverse.Request{Mode: traverse.ModeAncestors, TableID: g.people.ID, Start: []uuid.UUID{g.p["Eve"].ID},
		LinkFieldIDs: []uuid.UUID{g.knows.ID}})
	sameStrings(t, "what leads to Eve", labelsOf(res), "Eve", "Dee", "Cy", "Bob", "Ann")

	// A person with no links is a walk of one.
	res = g.walk(g.ada, traverse.Request{Mode: traverse.ModeNeighbours, TableID: g.people.ID, Start: []uuid.UUID{g.p["Fay"].ID}})
	if len(res.Nodes) != 1 || len(res.Edges) != 0 || res.Truncated || res.Nodes[0].Label != "Fay" {
		t.Fatalf("Fay alone: %+v", res)
	}
}

func TestTraverseAcrossThreeTables(t *testing.T) {
	g := newGraph(t)
	// Every link field of the base, by default.
	res := g.walk(g.ada, traverse.Request{Mode: traverse.ModeNeighbours, TableID: g.projects.ID, Start: []uuid.UUID{g.pr["Gemini"].ID}, MaxDepth: 2})
	sameStrings(t, "around Gemini", labelsOf(res), "Gemini", "Eve", "Dee")
	tableOf := map[string]uuid.UUID{}
	for _, n := range res.Nodes {
		tableOf[n.Label] = n.TableID
	}
	if tableOf["Gemini"] != g.projects.ID || tableOf["Eve"] != g.people.ID {
		t.Fatalf("tables of the nodes: %v", tableOf)
	}
	res = g.walk(g.ada, traverse.Request{Mode: traverse.ModeNeighbours, TableID: g.projects.ID, Start: []uuid.UUID{g.pr["Apollo"].ID}, MaxDepth: 3})
	for _, want := range []string{"Apollo", "Ann", "Dee", "Sales", "Ops", "Bob", "Cy", "Eve", "HQ", "EMEA", "APAC"} {
		if !slices.Contains(labelsOf(res), want) {
			t.Errorf("three links around Apollo miss %s: %v", want, labelsOf(res))
		}
	}
	fields := map[uuid.UUID]bool{}
	for _, e := range res.Edges {
		fields[e.FieldID] = true
	}
	if len(fields) != 4 {
		t.Errorf("edges over %d fields, want the four link fields", len(fields))
	}

	// The shortest connection of a project and a department, over all three tables.
	res = g.walk(g.ada, traverse.Request{Mode: traverse.ModePath, TableID: g.projects.ID, Start: []uuid.UUID{g.pr["Apollo"].ID}, To: &[]uuid.UUID{g.d["Berlin"].ID}[0]})
	if res.Found == nil || !*res.Found {
		t.Fatalf("no connection from Apollo to Berlin: %+v", res)
	}
	// Apollo > Ann, Ann < Cy (knows), Cy > Berlin (department).
	if len(res.Path) != 4 || res.Path[0] != g.pr["Apollo"].ID || res.Path[3] != g.d["Berlin"].ID || len(res.Nodes) != 4 || len(res.Edges) != 3 {
		t.Fatalf("path %v, %d nodes, %d edges", res.Path, len(res.Nodes), len(res.Edges))
	}
	for i, n := range res.Nodes {
		if n.ID != res.Path[i] || n.Depth != i {
			t.Errorf("node %d is %+v", i, n)
		}
	}
	if res.Nodes[0].TableID != g.projects.ID || res.Nodes[3].TableID != g.depts.ID || res.Nodes[0].Label != "Apollo" || res.Nodes[3].Label != "Berlin" {
		t.Errorf("the ends of the path: %+v and %+v", res.Nodes[0], res.Nodes[3])
	}
	// Every edge joins two neighbours of the path.
	for i, e := range res.Edges {
		a, b := res.Path[i], res.Path[i+1]
		if (e.From != a || e.To != b) && (e.From != b || e.To != a) {
			t.Errorf("edge %d %+v does not join %s and %s", i, e, a, b)
		}
	}
}

func TestTraversePath(t *testing.T) {
	g := newGraph(t)
	to := func(r api.Record) *uuid.UUID { return &r.ID }
	knows := []uuid.UUID{g.knows.ID}
	res := g.walk(g.ada, traverse.Request{Mode: traverse.ModePath, TableID: g.people.ID, Start: []uuid.UUID{g.p["Ann"].ID}, To: to(g.p["Eve"]), LinkFieldIDs: knows})
	// Ann > Bob > Cy > Dee > Eve, or the shorter way back round the loop: Ann <- Cy > Dee > Eve.
	if res.Found == nil || !*res.Found || len(res.Path) != 4 {
		t.Fatalf("path from Ann to Eve: %+v", res)
	}
	var names []string
	for _, n := range res.Nodes {
		names = append(names, n.Label)
	}
	if strings.Join(names, ">") != "Ann>Cy>Dee>Eve" {
		t.Fatalf("the shortest path is %v", names)
	}
	// With the direction "out" the loop is followed the long way.
	res = g.walk(g.ada, traverse.Request{Mode: traverse.ModePath, TableID: g.people.ID, Start: []uuid.UUID{g.p["Ann"].ID}, To: to(g.p["Eve"]),
		LinkFieldIDs: knows, Direction: traverse.DirectionOut})
	if len(res.Path) != 5 {
		t.Fatalf("path from Ann to Eve, out: %v", res.Path)
	}
	// Against the links there is none.
	res = g.walk(g.ada, traverse.Request{Mode: traverse.ModePath, TableID: g.people.ID, Start: []uuid.UUID{g.p["Eve"].ID}, To: to(g.p["Ann"]),
		LinkFieldIDs: knows, Direction: traverse.DirectionOut})
	if res.Found == nil || *res.Found || len(res.Path) != 0 || res.Truncated {
		t.Fatalf("a path against the links: %+v", res)
	}
	// A record nothing links to.
	res = g.walk(g.ada, traverse.Request{Mode: traverse.ModePath, TableID: g.people.ID, Start: []uuid.UUID{g.p["Ann"].ID}, To: to(g.p["Fay"])})
	if res.Found == nil || *res.Found || res.Truncated {
		t.Fatalf("a path to Fay: %+v", res)
	}
	// A path to itself is the record.
	res = g.walk(g.ada, traverse.Request{Mode: traverse.ModePath, TableID: g.people.ID, Start: []uuid.UUID{g.p["Ann"].ID}, To: to(g.p["Ann"])})
	if res.Found == nil || !*res.Found || len(res.Path) != 1 {
		t.Fatalf("a path to itself: %+v", res)
	}
	// Too far for the depth asked: not found, and the answer says it was cut.
	res = g.walk(g.ada, traverse.Request{Mode: traverse.ModePath, TableID: g.people.ID, Start: []uuid.UUID{g.p["Ann"].ID}, To: to(g.p["Eve"]),
		LinkFieldIDs: knows, MaxDepth: 2})
	if res.Found == nil || *res.Found || !res.Truncated || res.Hint == "" {
		t.Fatalf("a path cut by maxDepth: %+v", res)
	}
}

func TestTraverseCapsAndTruncation(t *testing.T) {
	g := newGraph(t)
	// The limit of records.
	res := g.walk(g.ada, traverse.Request{Mode: traverse.ModeSubtree, TableID: g.depts.ID, Start: []uuid.UUID{g.d["HQ"].ID}, Limit: 3})
	if len(res.Nodes) != 3 || !res.Truncated || res.Hint == "" {
		t.Fatalf("limit 3: %d nodes, truncated %v", len(res.Nodes), res.Truncated)
	}
	// Requests outside the caps are refused, with the number.
	over := func(req traverse.Request, about string) {
		t.Helper()
		g.ada.send(http.MethodPost, g.path(), req).refused(http.StatusUnprocessableEntity, about)
	}
	over(traverse.Request{Mode: traverse.ModeNeighbours, TableID: g.people.ID, Start: []uuid.UUID{g.p["Ann"].ID}, LinkFieldIDs: []uuid.UUID{g.knows.ID}, MaxDepth: 7}, "at most 6")
	over(traverse.Request{Mode: traverse.ModeNeighbours, TableID: g.people.ID, Start: []uuid.UUID{g.p["Ann"].ID}, Limit: 2001}, "between 1 and 2000")
	over(traverse.Request{Mode: "around", TableID: g.people.ID, Start: []uuid.UUID{g.p["Ann"].ID}}, "mode")
	over(traverse.Request{Mode: traverse.ModePath, TableID: g.people.ID, Start: []uuid.UUID{g.p["Ann"].ID}}, "to")
	over(traverse.Request{Mode: traverse.ModeNeighbours, TableID: g.people.ID, Start: []uuid.UUID{g.p["Ann"].ID}, LinkFieldIDs: []uuid.UUID{uuid.New()}}, "link field")
	over(traverse.Request{Mode: traverse.ModeNeighbours, TableID: g.people.ID, Start: []uuid.UUID{g.p["Ann"].ID}, Direction: "up"}, "direction")
	// A hierarchy goes twice as deep: 12 is allowed there and only there.
	g.walk(g.ada, traverse.Request{Mode: traverse.ModeSubtree, TableID: g.depts.ID, Start: []uuid.UUID{g.d["HQ"].ID}, LinkFieldIDs: []uuid.UUID{g.parent.ID}, MaxDepth: 12})
	over(traverse.Request{Mode: traverse.ModeSubtree, TableID: g.depts.ID, Start: []uuid.UUID{g.d["HQ"].ID}, LinkFieldIDs: []uuid.UUID{g.parent.ID}, MaxDepth: 13}, "at most 12")
	// A start record that is not in the table.
	g.ada.send(http.MethodPost, g.path(), traverse.Request{Mode: traverse.ModeNeighbours, TableID: g.people.ID, Start: []uuid.UUID{g.d["HQ"].ID}}).
		wantStatus(http.StatusNotFound)

	// The fan-out cap: a person who knows 150 people shows 100 of them.
	hub := addRecords(g.ada, g.people, "Hub")[0]
	var crowd []string
	for _, r := range addRecords(g.ada, g.people, func() []string {
		names := make([]string, 150)
		for i := range names {
			names[i] = fmt.Sprintf("Guest %03d", i)
		}
		return names
	}()...) {
		crowd = append(crowd, r.ID.String())
	}
	updateRecords(g.ada, g.people.ID, api.RecordPatch{ID: hub.ID, Values: map[string]any{g.knows.ID.String(): crowd}})
	res = g.walk(g.ada, traverse.Request{Mode: traverse.ModeNeighbours, TableID: g.people.ID, Start: []uuid.UUID{hub.ID},
		LinkFieldIDs: []uuid.UUID{g.knows.ID}, MaxDepth: 1})
	if len(res.Nodes) != 101 || !res.Truncated {
		t.Fatalf("the hub: %d nodes, truncated %v, want 101 and truncated", len(res.Nodes), res.Truncated)
	}
}

func TestTraverseSeesOnlyWhatTheCallerMay(t *testing.T) {
	g := newGraph(t)
	viewer := g.s.member(g.ws.ID, "viewer@example.org", "Viewer", authz.RoleViewer)
	editor := g.s.member(g.ws.ID, "editor@example.org", "Editor", authz.RoleEditor)
	around := traverse.Request{Mode: traverse.ModeNeighbours, TableID: g.projects.ID, Start: []uuid.UUID{g.pr["Apollo"].ID}, MaxDepth: 2}
	whole := g.walk(viewer, around)
	if !slices.Contains(labelsOf(whole), "Sales") || whole.Truncated {
		t.Fatalf("before any rule: %v truncated %v", labelsOf(whole), whole.Truncated)
	}

	// A link field hidden from viewers is not walked, and the walk says it was cut.
	viewers := func(access string) api.RoleFieldAccess {
		return api.RoleFieldAccess{Editor: "edit", Commenter: "edit", Viewer: access}
	}
	g.ada.ok(http.MethodPut, url("tables", g.people.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"},
		Fields: []api.FieldAccessRule{{FieldID: g.dept.ID, Access: viewers("hide")}},
	}, nil)
	cut := g.walk(viewer, around)
	if slices.Contains(labelsOf(cut), "Sales") || !slices.Contains(labelsOf(cut), "Ann") || !cut.Truncated {
		t.Fatalf("with Dept hidden: %v truncated %v", labelsOf(cut), cut.Truncated)
	}
	for _, e := range cut.Edges {
		if e.FieldID == g.dept.ID {
			t.Errorf("an edge over the hidden field: %+v", e)
		}
	}
	if body := g.ada.send(http.MethodPost, g.path(), around); !strings.Contains(string(body.body), "Sales") {
		t.Errorf("the owner does not get Sales either")
	}
	// Naming the hidden field is the same as naming one that does not exist.
	viewer.send(http.MethodPost, g.path(), traverse.Request{Mode: traverse.ModeNeighbours, TableID: g.people.ID,
		Start: []uuid.UUID{g.p["Ann"].ID}, LinkFieldIDs: []uuid.UUID{g.dept.ID}}).refused(http.StatusUnprocessableEntity, "link field")
	if got := g.walk(editor, around); !slices.Contains(labelsOf(got), "Sales") {
		t.Errorf("an editor lost Sales: %v", labelsOf(got))
	}
	// The hidden field's link does not even show as the reason a record is a neighbour.
	body := string(viewer.send(http.MethodPost, g.path(), around).body)
	if strings.Contains(body, g.dept.ID.String()) || strings.Contains(body, `"Dept"`) {
		t.Errorf("the walk names the hidden field: %s", body)
	}

	// A table hidden from viewers ends the walk. Departments is hidden, and
	// the link fields into it with it.
	g.ada.ok(http.MethodPut, url("tables", g.people.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"}, Fields: []api.FieldAccessRule{},
	}, nil)
	g.ada.ok(http.MethodPut, url("tables", g.depts.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "hide"}, Fields: []api.FieldAccessRule{},
	}, nil)
	cut = g.walk(viewer, around)
	for _, l := range labelsOf(cut) {
		if slices.Contains([]string{"Sales", "Ops", "EMEA", "HQ"}, l) {
			t.Errorf("a department is reached: %v", labelsOf(cut))
		}
	}
	if !cut.Truncated {
		t.Errorf("a walk ended by a hidden table says nothing")
	}
	viewer.send(http.MethodPost, g.path(), traverse.Request{Mode: traverse.ModeSubtree, TableID: g.depts.ID, Start: []uuid.UUID{g.d["HQ"].ID}}).
		wantStatus(http.StatusNotFound)
	// A path into the hidden table is not found, the same as no connection.
	res := g.walk(viewer, traverse.Request{Mode: traverse.ModePath, TableID: g.projects.ID, Start: []uuid.UUID{g.pr["Apollo"].ID}, To: &[]uuid.UUID{g.d["Berlin"].ID}[0]})
	if res.Found == nil || *res.Found {
		t.Errorf("a path into a hidden table: %+v", res)
	}
	if got := g.walk(editor, around); got.Truncated {
		t.Errorf("the hidden table cut the walk of an editor")
	}
}

func TestTraverseKeepsPersonalDataOut(t *testing.T) {
	g := newGraph(t)
	viewer := g.s.member(g.ws.ID, "viewer@example.org", "Viewer", authz.RoleViewer)
	// The names of the people are personal data, and so is the link that
	// shows them (Team shows People by their primary field, and so does Knows).
	g.ada.ok(http.MethodPatch, url("fields", g.personName.ID.String()), map[string]any{"personalData": true}, nil)

	around := traverse.Request{Mode: traverse.ModeNeighbours, TableID: g.depts.ID, Start: []uuid.UUID{g.d["Sales"].ID}, MaxDepth: 1}
	res := g.walk(viewer, around)
	// Dept shows departments, which are not personal, so Ann is reached; her
	// name is personal, so she is named by her id. The links that show people
	// by name (Knows, Team) are not walked, and the walk says it was cut.
	if slices.Contains(labelsOf(res), "Ann") || !slices.Contains(labelsOf(res), g.p["Ann"].ID.String()) || !res.Truncated {
		t.Fatalf("without the permission: %v truncated %v", labelsOf(res), res.Truncated)
	}
	if body := string(viewer.send(http.MethodPost, g.path(), around).body); strings.Contains(body, "Ann") || strings.Contains(body, g.knows.ID.String()) {
		t.Errorf("the walk shows personal data: %s", body)
	}
	viewer.send(http.MethodPost, g.path(), traverse.Request{Mode: traverse.ModeNeighbours, TableID: g.people.ID, Start: []uuid.UUID{g.p["Ann"].ID},
		LinkFieldIDs: []uuid.UUID{g.knows.ID}}).refused(http.StatusUnprocessableEntity, "link field")
	// The departments are still walked, and named.
	sub := g.walk(viewer, traverse.Request{Mode: traverse.ModeSubtree, TableID: g.depts.ID, Start: []uuid.UUID{g.d["Sales"].ID}})
	sameStrings(t, "departments", labelsOf(sub), "Sales", "EMEA", "APAC", "Berlin")

	// With the permission the link fields are walked and the names shown.
	id := userID(g.s, "viewer@example.org")
	g.ada.ok(http.MethodPut, url("workspaces", g.ws.ID.String(), "members", id.String(), "personal-data"), api.PersonalDataRequest{PersonalData: true}, nil)
	res = g.walk(viewer, around)
	if !slices.Contains(labelsOf(res), "Ann") {
		t.Fatalf("with the permission: %v", labelsOf(res))
	}

	// A table whose primary value is personal: its records are named by id,
	// and the link that shows them by name is not walked.
	g.ada.ok(http.MethodPut, url("workspaces", g.ws.ID.String(), "members", id.String(), "personal-data"), api.PersonalDataRequest{PersonalData: false}, nil)
	g.ada.ok(http.MethodPatch, url("fields", g.personName.ID.String()), map[string]any{"personalData": false}, nil)
	g.ada.ok(http.MethodPatch, url("fields", g.deptName.ID.String()), map[string]any{"personalData": true}, nil)
	res = g.walk(viewer, traverse.Request{Mode: traverse.ModeNeighbours, TableID: g.people.ID, Start: []uuid.UUID{g.p["Ann"].ID},
		LinkFieldIDs: []uuid.UUID{g.knows.ID}, MaxDepth: 1})
	sameStrings(t, "people", labelsOf(res), "Ann", "Bob", "Cy")
	res = g.walk(viewer, traverse.Request{Mode: traverse.ModeNeighbours, TableID: g.people.ID, Start: []uuid.UUID{g.p["Ann"].ID}, MaxDepth: 1})
	if slices.Contains(labelsOf(res), "Sales") || slices.Contains(labelsOf(res), g.d["Sales"].ID.String()) {
		t.Errorf("a department is reached through a personal link: %v", labelsOf(res))
	}
}

func TestTraverseWithATokenOfOneBase(t *testing.T) {
	g := newGraph(t)
	other := createBase(g.ada, g.ws.ID, "Elsewhere")
	token := createGrantToken(g.ada, "one base", api.TokenGrant{WorkspaceID: g.ws.ID, BaseIDs: []uuid.UUID{other.ID}, Capabilities: []string{"read"}})
	c := g.s.withToken(token.Secret)
	req := traverse.Request{Mode: traverse.ModeNeighbours, TableID: g.people.ID, Start: []uuid.UUID{g.p["Ann"].ID}}
	if r := c.send(http.MethodPost, g.path(), req); r.status != http.StatusNotFound && r.status != http.StatusForbidden {
		t.Fatalf("a token of another base walks this one: %d %s", r.status, r.body)
	}
	own := createGrantToken(g.ada, "this base", api.TokenGrant{WorkspaceID: g.ws.ID, BaseIDs: []uuid.UUID{g.base.ID}, Capabilities: []string{"read"}})
	g.walk(g.s.withToken(own.Secret), req)
}

func TestHierarchyRefusesALoopOnWrite(t *testing.T) {
	g := newGraph(t)
	d := g.d
	set := func(child, parent api.Record) response {
		return g.ada.send(http.MethodPatch, url("tables", g.depts.ID.String(), "records"), api.RecordsUpdate{Records: []api.RecordPatch{
			{ID: child.ID, Values: map[string]any{g.parent.ID.String(): []string{parent.ID.String()}}}}})
	}
	// HQ below Berlin would close HQ > Sales > EMEA > Berlin > HQ.
	r := set(d["HQ"], d["Berlin"])
	r.refused(http.StatusUnprocessableEntity, "loop")
	for _, name := range []string{"HQ", "Sales", "EMEA", "Berlin"} {
		if !strings.Contains(string(r.body), name) {
			t.Errorf("the refusal does not name %s: %s", name, r.body)
		}
	}
	// A record is not its own parent.
	set(d["Ops"], d["Ops"]).refused(http.StatusUnprocessableEntity, "loop")
	// Nothing changed.
	res := g.walk(g.ada, traverse.Request{Mode: traverse.ModeAncestors, TableID: g.depts.ID, Start: []uuid.UUID{d["Berlin"].ID}})
	if len(res.Nodes) != 4 {
		t.Fatalf("a refused write changed the tree: %v", labelsOf(res))
	}
	// Moving a branch is fine, and so is making a record a root.
	set(d["EMEA"], d["Ops"]).wantStatus(http.StatusOK)
	res = g.walk(g.ada, traverse.Request{Mode: traverse.ModeAncestors, TableID: g.depts.ID, Start: []uuid.UUID{d["Berlin"].ID}})
	sameStrings(t, "Berlin after the move", labelsOf(res), "Berlin", "EMEA", "Ops", "HQ")
	g.ada.send(http.MethodPatch, url("tables", g.depts.ID.String(), "records"), api.RecordsUpdate{Records: []api.RecordPatch{
		{ID: d["HQ"].ID, Values: map[string]any{g.parent.ID.String(): []string{}}}}}).wantStatus(http.StatusOK)
	// Two parents are refused.
	g.ada.send(http.MethodPatch, url("tables", g.depts.ID.String(), "records"), api.RecordsUpdate{Records: []api.RecordPatch{
		{ID: d["APAC"].ID, Values: map[string]any{g.parent.ID.String(): []string{d["HQ"].ID.String(), d["Ops"].ID.String()}}}}}).
		refused(http.StatusUnprocessableEntity, "one record at most")
	// Two changes of one request that close a loop together are refused as well.
	r = g.ada.send(http.MethodPatch, url("tables", g.depts.ID.String(), "records"), api.RecordsUpdate{Records: []api.RecordPatch{
		{ID: d["Ops"].ID, Values: map[string]any{g.parent.ID.String(): []string{d["APAC"].ID.String()}}},
		{ID: d["APAC"].ID, Values: map[string]any{g.parent.ID.String(): []string{d["Berlin"].ID.String()}}},
	}})
	r.refused(http.StatusUnprocessableEntity, "loop")
	// A new record linked to itself cannot be told apart from a loop: a create
	// that names a parent below itself is not possible, and a plain create works.
	addRecordsWith(g.ada, g.depts.ID, []api.RecordInput{{Values: map[string]any{g.deptName.ID.String(): "Lab", g.parent.ID.String(): []string{d["HQ"].ID.String()}}}})

	// The option is for a link of a table to itself.
	other := linkBody(g.people.ID, "", "")
	other["hierarchy"] = true
	g.ada.send(http.MethodPost, url("tables", g.depts.ID.String(), "fields"), map[string]any{"name": "Boss", "type": "link", "options": other}).
		refused(http.StatusUnprocessableEntity, "itself")
}

func TestHierarchyIsCheckedWhenTurnedOn(t *testing.T) {
	g := newGraph(t)
	d := g.d
	up := addField(g.ada, g.depts.ID, "Up", "link", linkBody(g.depts.ID, "", ""))
	setUp := func(child api.Record, parents ...api.Record) {
		ids := make([]string, len(parents))
		for i, p := range parents {
			ids[i] = p.ID.String()
		}
		updateRecords(g.ada, g.depts.ID, api.RecordPatch{ID: child.ID, Values: map[string]any{up.ID.String(): ids}})
	}
	on := func() response {
		options := linkBody(g.depts.ID, "", "")
		options["hierarchy"] = true
		return updateField(g.ada, up.ID, map[string]any{"options": options})
	}
	// A loop of three: the refusal names its records and the option stays off.
	setUp(d["Sales"], d["EMEA"])
	setUp(d["EMEA"], d["APAC"])
	setUp(d["APAC"], d["Sales"])
	r := on()
	r.refused(http.StatusConflict, "loop")
	for _, name := range []string{"Sales", "EMEA", "APAC"} {
		if !strings.Contains(string(r.body), name) {
			t.Errorf("the refusal does not name %s: %s", name, r.body)
		}
	}
	if f := fieldNamed(g.ada, getTable(g.ada, g.depts.ID), "Up"); f.Link == nil || f.Link.Hierarchy {
		t.Fatalf("the option is on after a refusal: %+v", f.Link)
	}
	// A record that is its own parent is a loop.
	setUp(d["APAC"], d["APAC"])
	on().refused(http.StatusConflict, "APAC")
	// A record with two parents is no hierarchy.
	setUp(d["APAC"], d["HQ"], d["Ops"])
	setUp(d["EMEA"])
	setUp(d["Sales"])
	on().refused(http.StatusConflict, "several")
	// A tree is.
	setUp(d["APAC"], d["HQ"])
	setUp(d["Sales"], d["HQ"])
	setUp(d["EMEA"], d["Sales"])
	on().wantStatus(http.StatusOK)
	if f := fieldNamed(g.ada, getTable(g.ada, g.depts.ID), "Up"); f.Link == nil || !f.Link.Hierarchy {
		t.Fatalf("the option is off after it was accepted: %+v", f.Link)
	}
	// From now on the field refuses loops.
	g.ada.send(http.MethodPatch, url("tables", g.depts.ID.String(), "records"), api.RecordsUpdate{Records: []api.RecordPatch{
		{ID: d["HQ"].ID, Values: map[string]any{up.ID.String(): []string{d["EMEA"].ID.String()}}}}}).refused(http.StatusUnprocessableEntity, "loop")
}

func TestGraphOperatorsInFilters(t *testing.T) {
	g := newGraph(t)
	filter := func(table api.Table, field api.Field, op string, value any) []string {
		t.Helper()
		page := query(g.ada, table.ID, api.RecordsQuery{
			Filter: &api.Filter{Operator: op, FieldID: &field.ID, Value: value}, Limit: 100,
		})
		return names(g.ada, table, page)
	}
	sales := g.d["Sales"].ID.String()
	sameStrings(t, "below Sales", filter(g.depts, g.parent, "descendant_of", sales), "EMEA", "APAC", "Berlin")
	sameStrings(t, "below Sales to depth 1", filter(g.depts, g.parent, "descendant_of", map[string]any{"record": sales, "depth": 1}), "EMEA", "APAC")
	sameStrings(t, "above Berlin", filter(g.depts, g.parent, "ancestor_of", g.d["Berlin"].ID.String()), "EMEA", "Sales", "HQ")
	sameStrings(t, "below Berlin", filter(g.depts, g.parent, "descendant_of", g.d["Berlin"].ID.String()))
	// Around a person: both directions, two links by default.
	ann := g.p["Ann"].ID.String()
	sameStrings(t, "one link from Ann", filter(g.people, g.knows, "within_links_of", map[string]any{"record": ann, "depth": 1}), "Bob", "Cy")
	sameStrings(t, "two links from Ann", filter(g.people, g.knows, "within_links_of", ann), "Bob", "Cy", "Dee")
	sameStrings(t, "six links from Ann", filter(g.people, g.knows, "within_links_of", map[string]any{"record": ann, "depth": 6}), "Bob", "Cy", "Dee", "Eve")
	// A link into another table: the people of a department, and the projects of a person.
	sameStrings(t, "people of Sales", filter(g.people, g.dept, "within_links_of", sales), "Ann")
	sameStrings(t, "projects of Dee", filter(g.projects, g.team, "within_links_of", g.p["Dee"].ID.String()), "Apollo")
	// Together with other conditions.
	page := query(g.ada, g.depts.ID, api.RecordsQuery{Filter: &api.Filter{Operator: "and", Args: []api.Filter{
		{Operator: "descendant_of", FieldID: &g.parent.ID, Value: g.d["HQ"].ID.String()},
		{Operator: "isNotEmpty", FieldID: &g.parent.ID},
		{Operator: "neq", FieldID: &g.deptName.ID, Value: "Ops"},
	}}, Limit: 100})
	sameStrings(t, "below HQ but Ops", names(g.ada, g.depts, page), "Sales", "EMEA", "APAC", "Berlin")

	// Refusals: a field that is no hierarchy, a value that is no record.
	bad := func(field api.Field, op string, value any, about string) {
		t.Helper()
		g.ada.send(http.MethodPost, url("tables", g.people.ID.String(), "records", "query"), api.RecordsQuery{
			Filter: &api.Filter{Operator: op, FieldID: &field.ID, Value: value}}).refused(http.StatusUnprocessableEntity, about)
	}
	bad(g.knows, "descendant_of", ann, "hierarchy")
	bad(g.knows, "ancestor_of", ann, "hierarchy")
	bad(g.knows, "within_links_of", "not an id", "id of a record")
	bad(g.knows, "within_links_of", nil, "record")
	g.ada.send(http.MethodPost, url("tables", g.people.ID.String(), "records", "query"), api.RecordsQuery{
		Filter: &api.Filter{Operator: "within_links_of", FieldID: &g.personName.ID, Value: ann}}).refused(http.StatusUnprocessableEntity, "does not apply")

	// The operators are part of what the field says it offers.
	for _, f := range getTable(g.ada, g.depts.ID).Fields {
		if f.ID == g.parent.ID && !slices.Contains(f.FilterOperators, "descendant_of") {
			t.Errorf("the hierarchy field offers %v", f.FilterOperators)
		}
	}

	// A saved view keeps such a filter.
	view := createView(g.ada, g.depts.ID, "Below Sales")
	g.ada.ok(http.MethodPatch, url("views", view.ID.String()), map[string]any{"config": map[string]any{
		"filter": map[string]any{"operator": "descendant_of", "fieldId": g.parent.ID, "value": sales},
	}}, nil)
	var saved api.View
	g.ada.ok(http.MethodGet, url("views", view.ID.String()), nil, &saved)
	if !strings.Contains(fmt.Sprint(saved.Config), "descendant_of") {
		t.Fatalf("the view lost its filter: %+v", saved.Config)
	}
}

func TestTraverseOverMCP(t *testing.T) {
	f := newMCPFixture(t)
	g := &graph{s: f.s, ada: f.ada, ws: f.wsA, d: map[string]api.Record{}, p: map[string]api.Record{}}
	g.base = f.baseA
	g.depts = createTable(f.ada, g.base.ID, "Departments")
	g.deptName = primary(f.ada, g.depts)
	hierarchy := linkBody(g.depts.ID, "", "")
	hierarchy["hierarchy"] = true
	g.parent = addField(f.ada, g.depts.ID, "Parent", "link", hierarchy)
	for _, r := range addRecords(f.ada, g.depts, "HQ", "Sales", "EMEA") {
		g.d[g.name(r, g.deptName)] = r
	}
	updateRecords(f.ada, g.depts.ID,
		api.RecordPatch{ID: g.d["Sales"].ID, Values: map[string]any{g.parent.ID.String(): []string{g.d["HQ"].ID.String()}}},
		api.RecordPatch{ID: g.d["EMEA"].ID, Values: map[string]any{g.parent.ID.String(): []string{g.d["Sales"].ID.String()}}})

	if !slices.Contains(f.read.toolNames(), "deskdb_traverse") {
		t.Fatalf("a read token does not see deskdb_traverse: %v", f.read.toolNames())
	}
	res := f.read.call("deskdb_traverse", map[string]any{
		"base": "Projects", "table": "Departments", "mode": "subtree", "start": []string{g.d["HQ"].ID.String()}})
	data := res["data"].(map[string]any)
	nodes := data["nodes"].([]any)
	if len(nodes) != 3 || res["truncated"] == true {
		t.Fatalf("the subtree of HQ: %v", data)
	}
	first := nodes[0].(map[string]any)
	if first["label"] != "HQ" || first["table"] != "Departments" || first["depth"] != float64(0) {
		t.Errorf("the first node: %v", first)
	}
	edges := data["edges"].([]any)
	if len(edges) != 2 || edges[0].(map[string]any)["field"] != "Parent" {
		t.Errorf("the edges: %v", edges)
	}
	// By field name, and the path mode.
	res = f.read.call("deskdb_traverse", map[string]any{
		"table": g.depts.ID.String(), "mode": "path", "start": []string{g.d["HQ"].ID.String()}, "to": g.d["EMEA"].ID.String(), "linkFields": []string{"parent"}})
	data = res["data"].(map[string]any)
	if data["found"] != true || len(data["path"].([]any)) != 3 {
		t.Errorf("the path: %v", data)
	}
	// Limits and mistakes come back as tool errors that say what to do.
	_, text := f.read.callRaw("deskdb_traverse", map[string]any{"table": "Departments", "mode": "subtree", "start": []string{g.d["HQ"].ID.String()}, "limit": 500})
	if !strings.Contains(text, "200") {
		t.Errorf("limit 500: %q", text)
	}
	_, text = f.read.callRaw("deskdb_traverse", map[string]any{"table": "Departments", "mode": "subtree", "start": []string{"HQ"}})
	if !strings.Contains(text, "record id") {
		t.Errorf("a start that is no id: %q", text)
	}
	_, text = f.read.callRaw("deskdb_traverse", map[string]any{"table": "Departments", "mode": "subtree", "start": []string{g.d["HQ"].ID.String()}, "linkFields": []string{"Nope"}})
	if !strings.Contains(text, "Parent") {
		t.Errorf("an unknown link field: %q", text)
	}
	// A truncated walk says so and what to narrow.
	res = f.read.call("deskdb_traverse", map[string]any{"table": "Departments", "mode": "subtree", "start": []string{g.d["HQ"].ID.String()}, "limit": 2})
	if res["truncated"] != true || !strings.Contains(fmt.Sprint(res["hint"]), "maxDepth") {
		t.Errorf("a cut walk: %v", res)
	}
	// The tool description says when to use it.
	desc := ""
	r := f.read.rawPost("tools/list", nil, nil)
	var list struct {
		Result struct {
			Tools []struct{ Name, Description string }
		}
	}
	r.into(&list)
	for _, tool := range list.Result.Tools {
		if tool.Name == "deskdb_traverse" {
			desc = tool.Description
		}
	}
	if !strings.Contains(desc, "deskdb_query_records") {
		t.Errorf("the description does not say when to use it instead of repeated queries: %q", desc)
	}
}

// TestTraverseAtScale measures the walks over 100,000 records and 500,000
// links, and shows with their plans that the two indexes of deskdb.links are
// enough (so that migration 0083 is not needed).
func TestTraverseAtScale(t *testing.T) {
	if testing.Short() {
		t.Skip("builds 500,000 links")
	}
	s := startConfigured(t, nil)
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Big")
	nodes := createTable(ada, base.ID, "Nodes")
	name := primary(ada, nodes)
	tree := addField(ada, nodes.ID, "Parent", "link", func() map[string]any {
		o := linkBody(nodes.ID, "", "")
		o["hierarchy"] = true
		return o
	}())
	net := addField(ada, nodes.ID, "Knows", "link", linkBody(nodes.ID, "", ""))

	ctx := context.Background()
	schema, physical := s.physical(nodes.ID)
	owner := s.owner()
	var primaryColumn string
	if err := owner.QueryRow(ctx, `SELECT physical_name FROM deskdb.fields WHERE id = $1`, name.ID).Scan(&primaryColumn); err != nil {
		t.Fatal(err)
	}
	const n = 100_000
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := owner.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	// Record number i has the id of a number: ids are made from i, so the
	// links can be made without reading the table back.
	id := func(col string) string {
		return `('00000000-0000-4000-8000-' || lpad(to_hex(` + col + `), 12, '0'))::uuid`
	}
	exec(fmt.Sprintf(`INSERT INTO %s.%s (id, %s) SELECT %s, 'Node ' || i FROM generate_series(1, %d) AS i`,
		quote(schema), quote(physical), quote(primaryColumn), id("i"), n))
	// A tree of fan-out 5 (100,000 links) and 400,000 random links.
	exec(fmt.Sprintf(`INSERT INTO deskdb.links (field_id, source_record_id, target_record_id, ordinal)
		SELECT $1::uuid, %s, %s, 0 FROM generate_series(2, %d) AS i`, id("i"), id("((i - 2) / 5 + 1)"), n), tree.ID)
	exec(fmt.Sprintf(`INSERT INTO deskdb.links (field_id, source_record_id, target_record_id, ordinal)
		SELECT DISTINCT $1::uuid, %s, %s, 0 FROM (
			-- Fixed pseudo-random pairs, so the shortest path below always exists.
			SELECT 1 + abs(hashint4(g)::bigint) %% %d AS a, 1 + abs(hashint4(g + 1000003)::bigint) %% %d AS b FROM generate_series(1, 400000) AS g) r
		WHERE a <> b`, id("a"), id("b"), n-1, n-1), net.ID)
	exec(`ANALYZE deskdb.links`)
	var links int
	if err := owner.QueryRow(ctx, `SELECT count(*) FROM deskdb.links`).Scan(&links); err != nil {
		t.Fatal(err)
	}
	if links < 480_000 {
		t.Fatalf("%d links, want about 500,000", links)
	}
	root := uuid.MustParse("00000000-0000-4000-8000-000000000001")
	timed := func(what string, req traverse.Request) traverse.Result {
		t.Helper()
		began := time.Now()
		res := (&graph{s: s, ada: ada, base: base}).walk(ada, req)
		took := time.Since(began)
		t.Logf("%s: %d nodes, %d edges, truncated %v, %v", what, len(res.Nodes), len(res.Edges), res.Truncated, took)
		if took > 2*time.Second {
			t.Errorf("%s took %v, want less than the 2 seconds of the statement timeout", what, took)
		}
		return res
	}
	res := timed("subtree of the root", traverse.Request{Mode: traverse.ModeSubtree, TableID: nodes.ID, Start: []uuid.UUID{root},
		LinkFieldIDs: []uuid.UUID{tree.ID}, Limit: 2000})
	if len(res.Nodes) != 2000 || !res.Truncated {
		t.Errorf("the subtree of the root is cut at 2000: %d nodes, truncated %v", len(res.Nodes), res.Truncated)
	}
	res = timed("subtree of a branch", traverse.Request{Mode: traverse.ModeSubtree, TableID: nodes.ID,
		Start: []uuid.UUID{uuid.MustParse("00000000-0000-4000-8000-000000000003")}, LinkFieldIDs: []uuid.UUID{tree.ID}, MaxDepth: 6})
	if len(res.Nodes) < 100 {
		t.Errorf("a branch of the tree has %d nodes", len(res.Nodes))
	}
	timed("neighbours in the network", traverse.Request{Mode: traverse.ModeNeighbours, TableID: nodes.ID, Start: []uuid.UUID{root},
		LinkFieldIDs: []uuid.UUID{net.ID}, MaxDepth: 4, Limit: 2000})
	// A record four links away along the network: with 2,000 records at most
	// visited, a random pair of a sparse graph is not always connected in
	// reach, so the test picks one that is.
	var far uuid.UUID
	if err := owner.QueryRow(ctx, `SELECT l4.target_record_id FROM deskdb.links l1
		JOIN deskdb.links l2 ON l2.field_id = $1 AND l2.source_record_id = l1.target_record_id
		JOIN deskdb.links l3 ON l3.field_id = $1 AND l3.source_record_id = l2.target_record_id
		JOIN deskdb.links l4 ON l4.field_id = $1 AND l4.source_record_id = l3.target_record_id
		WHERE l1.field_id = $1 AND l1.source_record_id = $2 AND l4.target_record_id <> $2
		ORDER BY l4.target_record_id LIMIT 1`, net.ID, root).Scan(&far); err != nil {
		t.Fatal(err)
	}
	res = timed("shortest path in the network", traverse.Request{Mode: traverse.ModePath, TableID: nodes.ID, Start: []uuid.UUID{root}, To: &far,
		LinkFieldIDs: []uuid.UUID{net.ID}})
	if res.Found == nil || !*res.Found {
		t.Errorf("no path between two records of a network of 400,000 random links: %+v", res.Truncated)
	}
	timed("path across tree and network", traverse.Request{Mode: traverse.ModePath, TableID: nodes.ID, Start: []uuid.UUID{root}, To: &far})

	// The plans: every walk step and every operator reads deskdb.links by its
	// two indexes and never scans it.
	plans := map[string]string{
		"the step out of a record": `EXPLAIN SELECT l.field_id, l.source_record_id, l.target_record_id FROM deskdb.links l
			WHERE l.field_id = ANY($1::uuid[]) AND l.source_record_id = $2 ORDER BY l.field_id, l.ordinal LIMIT 101`,
		"the step into a record": `EXPLAIN SELECT l.field_id, l.source_record_id, l.target_record_id FROM deskdb.links l
			WHERE l.field_id = ANY($1::uuid[]) AND l.target_record_id = $2 ORDER BY l.field_id, l.source_record_id LIMIT 101`,
		"the step out of 500 records": `EXPLAIN SELECT n.node, e.field_id FROM unnest($2::uuid[]) AS n(node)
			CROSS JOIN LATERAL (SELECT l.field_id FROM deskdb.links l WHERE l.field_id = ANY($1::uuid[]) AND l.source_record_id = n.node ORDER BY l.field_id, l.ordinal LIMIT 101) e`,
		"the step into 500 records": `EXPLAIN SELECT n.node, e.field_id FROM unnest($2::uuid[]) AS n(node)
			CROSS JOIN LATERAL (SELECT l.field_id FROM deskdb.links l WHERE l.field_id = ANY($1::uuid[]) AND l.target_record_id = n.node ORDER BY l.field_id, l.source_record_id LIMIT 101) e`,
	}
	var frontier []uuid.UUID
	if err := owner.QueryRow(ctx, `SELECT array_agg(source_record_id) FROM (SELECT source_record_id FROM deskdb.links WHERE field_id = $1 LIMIT 500) s`, net.ID).Scan(&frontier); err != nil {
		t.Fatal(err)
	}
	for what, sql := range plans {
		var arg any = root
		if strings.Contains(sql, "500") || strings.Contains(sql, "unnest") {
			arg = frontier
		}
		rows, err := owner.Query(ctx, sql, []uuid.UUID{tree.ID, net.ID}, arg)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		var plan strings.Builder
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			plan.WriteString(line + "\n")
		}
		rows.Close()
		t.Logf("plan of %s:\n%s", what, plan.String())
		if strings.Contains(plan.String(), "Seq Scan on links") {
			t.Errorf("%s scans the table:\n%s", what, plan.String())
		}
	}

	// The operators at scale.
	began := time.Now()
	page := query(ada, nodes.ID, api.RecordsQuery{Filter: &api.Filter{Operator: "descendant_of", FieldID: &tree.ID, Value: "00000000-0000-4000-8000-000000000003"}, Limit: 500, IncludeCount: true})
	t.Logf("descendant_of: %d records, %v", *page.Total, time.Since(began))
	if *page.Total < 100 || time.Since(began) > 2*time.Second {
		t.Errorf("descendant_of: %d records in %v", *page.Total, time.Since(began))
	}
	began = time.Now()
	page = query(ada, nodes.ID, api.RecordsQuery{Filter: &api.Filter{Operator: "within_links_of", FieldID: &net.ID, Value: map[string]any{"record": root.String(), "depth": 3}}, Limit: 500, IncludeCount: true})
	t.Logf("within_links_of: %d records, %v", *page.Total, time.Since(began))
	if *page.Total < 10 || time.Since(began) > 2*time.Second {
		t.Errorf("within_links_of: %d records in %v", *page.Total, time.Since(began))
	}
}

func quote(ident string) string { return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"` }
