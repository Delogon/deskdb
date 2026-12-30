package integration

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/pages"
	"github.com/Delogon/deskdb/internal/snapshots"
)

// Who sees a page (M8-P11).

func pageFor(c *client, baseID uuid.UUID, name, access string, roles ...string) pages.Page {
	c.t.Helper()
	r := c.send(http.MethodPost, url("bases", baseID.String(), "pages"),
		pages.CreateInput{Name: name, Access: access, Roles: roles, Document: &pages.Document{Version: 1,
			Blocks: []pages.Block{heading("b1", 0, "In "+name)}}})
	r.wantStatus(http.StatusCreated)
	var p pages.Page
	r.into(&p)
	return p
}

func setBaseRole(c *client, s *server, baseID uuid.UUID, email, role string) {
	c.t.Helper()
	c.send(http.MethodPut, url("bases", baseID.String(), "members", userID(s, email).String(), "role"),
		api.BaseRoleRequest{Role: role}).wantStatus(http.StatusOK)
}

func TestPageAccessByRoleAndMode(t *testing.T) {
	f := newPageFixture(t)
	members := map[authz.Role]*client{authz.RoleOwner: f.ada}
	for _, role := range []authz.Role{authz.RoleAdmin, authz.RoleEditor, authz.RoleCommenter, authz.RoleViewer} {
		members[role] = f.s.member(f.ws.ID, "as-"+string(role)+"@example.org", string(role), role)
	}
	maker := f.s.member(f.ws.ID, "maker@example.org", "Maker", authz.RoleEditor)

	all := []authz.Role{authz.RoleOwner, authz.RoleAdmin, authz.RoleEditor, authz.RoleCommenter, authz.RoleViewer}
	cases := []struct {
		page pages.Page
		sees []authz.Role
	}{
		{pageFor(maker, f.base.ID, "All", "base"), all},
		{pageFor(maker, f.base.ID, "Viewers", "roles", "viewer"),
			[]authz.Role{authz.RoleOwner, authz.RoleAdmin, authz.RoleViewer}},
		{pageFor(maker, f.base.ID, "Writers", "roles", "commenter", "editor"),
			[]authz.Role{authz.RoleOwner, authz.RoleAdmin, authz.RoleEditor, authz.RoleCommenter}},
		{pageFor(maker, f.base.ID, "Mine", "draft"), nil},
	}
	if got := cases[2].page.Roles; !slices.Equal(got, []string{"editor", "commenter"}) {
		t.Fatalf("roles %v", got)
	}
	for _, c := range cases {
		// The creator sees each of them.
		if got := getPage(maker, c.page.ID); got.Name != c.page.Name {
			t.Fatalf("maker: %+v", got)
		}
		for role, m := range members {
			want := http.StatusNotFound
			if slices.Contains(c.sees, role) {
				want = http.StatusOK
			}
			what := c.page.Name + " as " + string(role)
			if r := m.send(http.MethodGet, pagePath(c.page.ID), nil); r.status != want {
				t.Errorf("%s: get %d, want %d", what, r.status, want)
			}
			if r := m.send(http.MethodPost, pagePath(c.page.ID)+"/data", map[string]any{}); r.status != want {
				t.Errorf("%s: data %d, want %d", what, r.status, want)
			}
			listed := slices.ContainsFunc(listPages(m, f.base.ID), func(p pages.Summary) bool { return p.ID == c.page.ID })
			if listed != (want == http.StatusOK) {
				t.Errorf("%s: listed %v", what, listed)
			}
		}
	}
}

func TestLosingTheRoleLosesThePage(t *testing.T) {
	f := newPageFixture(t)
	eve := f.s.member(f.ws.ID, "eve@example.org", "Eve", authz.RoleViewer)
	p := pageFor(f.ada, f.base.ID, "Viewers only", "roles", "viewer")
	eve.ok(http.MethodGet, pagePath(p.ID), nil, nil)

	// The base role counts, not the workspace role.
	setBaseRole(f.ada, f.s, f.base.ID, "eve@example.org", "commenter")
	eve.send(http.MethodGet, pagePath(p.ID), nil).wantStatus(http.StatusNotFound)
	if got := pageNames(eve, f.base.ID); got != "" {
		t.Fatalf("still listed: %q", got)
	}
	f.ada.ok(http.MethodPatch, pagePath(p.ID), map[string]any{"roles": []string{"commenter"}}, nil)
	if got := getPage(eve, p.ID); got.Version != 1 || !slices.Equal(got.Roles, []string{"commenter"}) {
		t.Fatalf("after the roles changed: %+v", got)
	}
	if n := f.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'page.access_update' AND object_id = $1
		AND details->>'from' = 'roles:viewer' AND details->>'to' = 'roles:commenter'`, p.ID.String()); n != 1 {
		t.Fatalf("%d audit entries of the change", n)
	}
	// Back to everybody, and no row stays behind.
	f.ada.ok(http.MethodPatch, pagePath(p.ID), map[string]any{"access": "base"}, nil)
	if n := f.s.count(`SELECT count(*) FROM deskdb.page_access`); n != 0 {
		t.Fatalf("%d rows of page_access", n)
	}
}

func TestWhoMayChangeWhoSeesAPage(t *testing.T) {
	f := newPageFixture(t)
	eve := f.s.member(f.ws.ID, "eve@example.org", "Eve", authz.RoleEditor)
	p := pageFor(f.ada, f.base.ID, "Shared", "base")
	// Nobody locks themselves out, and only the creator makes a draft.
	eve.send(http.MethodPatch, pagePath(p.ID), map[string]any{"access": "roles", "roles": []string{"viewer"}}).
		refused(http.StatusUnprocessableEntity, "Include your own role")
	eve.send(http.MethodPatch, pagePath(p.ID), map[string]any{"access": "draft"}).refused(http.StatusForbidden, "creator")
	f.ada.send(http.MethodPatch, pagePath(p.ID), map[string]any{"access": "roles", "roles": []string{"admin"}}).
		wantStatus(http.StatusUnprocessableEntity)
	eve.ok(http.MethodPatch, pagePath(p.ID), map[string]any{"access": "roles", "roles": []string{"editor"}}, nil)

	// A creator publishes their own draft.
	mine := pageFor(eve, f.base.ID, "Mine", "draft")
	eve.ok(http.MethodPatch, pagePath(mine.ID), map[string]any{"access": "roles", "roles": []string{"editor", "viewer"}}, nil)
	eve.ok(http.MethodPatch, pagePath(mine.ID), map[string]any{"access": "base"}, nil)
}

func TestARoleLimitedPageIsNamedToNobodyElse(t *testing.T) {
	f := newPageFixture(t)
	eve := f.s.member(f.ws.ID, "eve@example.org", "Eve", authz.RoleEditor)
	p := pageFor(f.ada, f.base.ID, "Board figures", "roles", "viewer")
	pageFor(f.ada, f.base.ID, "Open", "base")

	// A template of somebody who does not see it leaves it out; one that has
	// it keeps its roles.
	mine, _, _ := exportTemplate(f.ada, f.base.ID, false)
	theirs, _, _ := exportTemplate(eve, f.base.ID, false)
	if len(mine.Pages) != 2 || !slices.Equal(mine.Pages[0].Roles, []string{"viewer"}) || len(theirs.Pages) != 1 || theirs.Pages[0].Name != "Open" {
		t.Fatalf("templates: %+v and %+v", mine.Pages, theirs.Pages)
	}
	imported := importOK(f.ada, f.ws.ID, map[string]any{"template": mine, "name": "Copy"})
	for _, got := range listPages(f.ada, imported.ID) {
		if got.Name == "Board figures" && got.Access != pages.AccessRoles {
			t.Fatalf("imported as %s", got.Access)
		}
	}
	if got := pageNames(eve, imported.ID); got != "Open" {
		t.Fatalf("eve sees of the import: %q", got)
	}

	// Nor do the changes or the trash name it.
	changes := eve.send(http.MethodGet, url("bases", f.base.ID.String(), "changes"), nil)
	changes.wantStatus(http.StatusOK)
	if strings.Contains(string(changes.body), "Board figures") {
		t.Fatalf("the changes name it: %s", changes.body)
	}
	f.ada.send(http.MethodDelete, pagePath(p.ID), nil).wantStatus(http.StatusNoContent)
	for _, item := range listTrash(eve, f.ws.ID) {
		if item.ObjectID == p.ID {
			t.Fatal("the trash shows it")
		}
	}
	restore(f.ada, trashItem(f.ada, f.ws.ID, "page", p.ID)).wantStatus(http.StatusOK)
	if got := getPage(f.ada, p.ID); !slices.Equal(got.Roles, []string{"viewer"}) {
		t.Fatalf("restored with %v", got.Roles)
	}
}

func TestPageRolesAreInSnapshotsAndForks(t *testing.T) {
	in := buildSnapInstance(t)
	admin := in.admin
	eve := in.s.member(in.ws.ID, "eve@example.org", "Eve", authz.RoleViewer)
	p := pageFor(admin, in.base.ID, "Viewers", "roles", "viewer")
	snap := in.take("With roles")
	admin.ok(http.MethodPatch, pagePath(p.ID), map[string]any{"access": "base"}, nil)

	var run snapshots.SnapshotRun
	admin.ok(http.MethodPost, url("snapshots", snap.ID.String(), "fork"), map[string]any{"name": "The fork"}, &run)
	if run = waitSnapRun(t, admin, run.ID); run.State != "done" || run.ResultBaseID == nil {
		t.Fatalf("fork run = %+v", run)
	}
	fork := listPages(admin, *run.ResultBaseID)
	if len(fork) != 1 || !slices.Equal(getPage(admin, fork[0].ID).Roles, []string{"viewer"}) {
		t.Fatalf("the fork has %+v", fork)
	}
	admin.ok(http.MethodPost, url("snapshots", snap.ID.String(), "restore"), nil, &run)
	if run = waitSnapRun(t, admin, run.ID); run.State != "done" {
		t.Fatalf("restore run = %+v", run)
	}
	if got := getPage(eve, p.ID); got.Access != pages.AccessRoles || !slices.Equal(got.Roles, []string{"viewer"}) {
		t.Fatalf("after the restore: %+v", got)
	}
}

func TestMCPNeverShowsAnothersDraft(t *testing.T) {
	f := newMCPPageFixture(t)
	eve := f.s.member(f.ws.ID, "eve@example.org", "Eve", authz.RoleEditor)
	draft := pageFor(eve, f.base.ID, "Eve's secret", "draft")
	for _, m := range []mcpClient{f.all, f.ro} {
		list := jsonOf(m.call("deskdb_get_page", map[string]any{"base": f.base.ID.String()}))
		if strings.Contains(list, "secret") || strings.Contains(list, draft.ID.String()) {
			t.Fatalf("the list has the draft: %s", list)
		}
		for _, ref := range []string{draft.ID.String(), "Eve's secret"} {
			res, msg := m.callRaw("deskdb_get_page", map[string]any{"base": f.base.ID.String(), "page": ref})
			if msg == "" || strings.Contains(jsonOf(res), "In Eve") {
				t.Fatalf("get %s: %q %v", ref, msg, res)
			}
		}
	}
}

func TestPagesSayWhatDrifted(t *testing.T) {
	f := newPageFixture(t)
	eve := f.s.member(f.ws.ID, "eve@example.org", "Eve", authz.RoleViewer)
	createPage(f.ada, f.base.ID, "Uses the count", f.items("b1", 0), f.items("b2", 1))
	createPage(f.ada, f.base.ID, "Fine", heading("b1", 0, "Hello"))
	drifted := func(c *client) map[string][]pages.Problem {
		var out struct{ Pages []pages.Summary }
		c.ok(http.MethodGet, url("bases", f.base.ID.String(), "pages")+"?problems=true", nil, &out)
		got := map[string][]pages.Problem{}
		for _, p := range out.Pages {
			if len(p.Problems) > 0 {
				got[p.Name] = p.Problems
			}
		}
		return got
	}
	if got := drifted(f.ada); len(got) != 0 {
		t.Fatalf("before: %+v", got)
	}
	f.ada.send(http.MethodDelete, url("fields", f.count.ID.String()), nil).wantStatus(http.StatusNoContent)
	got := drifted(f.ada)
	if len(got) != 1 || !slices.Contains(problemCodes(got["Uses the count"]), pages.CodeUnknownField) {
		t.Fatalf("after: %+v", got)
	}
	if got := drifted(eve); len(got) != 0 {
		t.Fatalf("a viewer gets %+v", got)
	}
}
