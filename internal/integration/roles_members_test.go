package integration

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/migrations"
)

func members(c *client, workspaceID uuid.UUID) map[string]string {
	c.t.Helper()
	var list []api.WorkspaceMember
	c.ok(http.MethodGet, url("workspaces", workspaceID.String(), "members"), nil, &list)
	out := map[string]string{}
	for _, m := range list {
		out[m.Email] = m.Role
	}
	return out
}

func setRole(c *client, workspaceID, userID uuid.UUID, role string) response {
	c.t.Helper()
	return c.send(http.MethodPatch, url("workspaces", workspaceID.String(), "members", userID.String()), map[string]string{"role": role})
}

func removeMember(c *client, workspaceID, userID uuid.UUID) response {
	c.t.Helper()
	return c.send(http.MethodDelete, url("workspaces", workspaceID.String(), "members", userID.String()), nil)
}

func leave(c *client, workspaceID uuid.UUID) response {
	c.t.Helper()
	return c.send(http.MethodPost, url("workspaces", workspaceID.String(), "leave"), nil)
}

func TestMembersAreManagedByOwnersAndAdmins(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	adaID := ada.session().User.ID
	ann := s.member(ws.ID, "ann@example.org", "Ann", authz.RoleAdmin)
	eve := s.member(ws.ID, "eve@example.org", "Eve", authz.RoleEditor)
	s.member(ws.ID, "vic@example.org", "Vic", authz.RoleViewer)
	annID, eveID, vicID := userID(s, "ann@example.org"), userID(s, "eve@example.org"), userID(s, "vic@example.org")

	// Every member sees who else belongs, with their roles.
	if got := members(eve, ws.ID); got["admin@example.org"] != "owner" || got["ann@example.org"] != "admin" ||
		got["eve@example.org"] != "editor" || got["vic@example.org"] != "viewer" {
		t.Fatalf("members = %v", got)
	}

	// An admin changes and removes members below owner.
	var changed api.WorkspaceMember
	setRole(ann, ws.ID, vicID, "commenter").into(&changed)
	if changed.Role != "commenter" || changed.ID != vicID {
		t.Fatalf("changed = %+v", changed)
	}
	// An editor may not, and an unknown role is refused before anything else.
	setRole(eve, ws.ID, vicID, "viewer").refused(http.StatusForbidden, "role")
	removeMember(eve, ws.ID, vicID).refused(http.StatusForbidden, "role")
	setRole(ann, ws.ID, vicID, "superuser").wantStatus(http.StatusUnprocessableEntity)

	// Only an owner makes an owner, or touches one.
	setRole(ann, ws.ID, eveID, "owner").refused(http.StatusForbidden, "owner")
	setRole(ann, ws.ID, adaID, "admin").refused(http.StatusForbidden, "owner")
	removeMember(ann, ws.ID, adaID).refused(http.StatusForbidden, "owner")

	// The last owner can be neither demoted nor removed, and cannot leave.
	setRole(ada, ws.ID, adaID, "admin").refused(http.StatusConflict, "owner")
	leave(ada, ws.ID).refused(http.StatusConflict, "last owner")
	removeMember(ada, ws.ID, adaID).refused(http.StatusConflict, "last owner")

	// With a second owner, the first may step down.
	setRole(ada, ws.ID, annID, "owner").wantStatus(http.StatusOK)
	setRole(ada, ws.ID, adaID, "editor").wantStatus(http.StatusOK)
	// Ada, now an editor, finds her role applied at once.
	ada.send(http.MethodPatch, url("workspaces", ws.ID.String()), map[string]string{"name": "Mine"}).refused(http.StatusForbidden, "role")
	var mine []api.WorkspaceInfo
	ada.ok(http.MethodGet, url("workspaces"), nil, &mine)
	if len(mine) != 1 || mine[0].Role != "editor" || len(mine[0].Capabilities) == 0 {
		t.Fatalf("Ada's workspaces = %+v", mine)
	}

	// Anyone may leave; afterwards the workspace is gone for them.
	leave(eve, ws.ID).wantStatus(http.StatusNoContent)
	eve.send(http.MethodGet, url("workspaces", ws.ID.String(), "bases"), nil).refused(http.StatusNotFound, "not found")
	// A removed member is gone too, and removing them again finds nobody.
	removeMember(ann, ws.ID, vicID).wantStatus(http.StatusNoContent)
	removeMember(ann, ws.ID, vicID).refused(http.StatusNotFound, "member")
	// A stranger learns nothing.
	stranger := s.stranger("x@example.org", "X")
	setRole(stranger, ws.ID, adaID, "viewer").refused(http.StatusNotFound, "workspace")
	leave(stranger, ws.ID).refused(http.StatusNotFound, "workspace")

	if got := members(ann, ws.ID); len(got) != 2 || got["ann@example.org"] != "owner" || got["admin@example.org"] != "editor" {
		t.Fatalf("members at the end = %v", got)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action IN ('member.role_change', 'member.remove', 'member.leave')`); n != 5 {
		t.Fatalf("%d membership changes were audited, want 5", n)
	}
}

func TestTwoOwnersCannotBothLeave(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	olive := s.member(ws.ID, "olive@example.org", "Olive", authz.RoleOwner)

	// Both try to leave at once; one of them must stay.
	results := make(chan int, 2)
	for _, c := range []*client{ada, olive} {
		go func() { results <- leave(c, ws.ID).status }()
	}
	got := []int{<-results, <-results}
	if (got[0] == http.StatusNoContent) == (got[1] == http.StatusNoContent) {
		t.Fatalf("leave answered %v, want one 204 and one 409", got)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.memberships WHERE workspace_id = $1 AND role = 'owner'`, ws.ID); n != 1 {
		t.Fatalf("%d owners remain, want 1", n)
	}
}

func TestPersonalViewsAreOpenToEveryRole(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Projects")
	table := createTable(ada, base.ID, "Tasks")
	shared := createView(ada, table.ID, "Shared")
	vic := s.member(ws.ID, "vic@example.org", "Vic", authz.RoleViewer)

	var mine api.View
	vic.ok(http.MethodPost, url("tables", table.ID.String(), "views"), map[string]any{"name": "Mine", "personal": true}, &mine)
	vic.ok(http.MethodPatch, url("views", mine.ID.String()), map[string]any{"name": "Still mine"}, nil)
	vic.ok(http.MethodPost, url("views", mine.ID.String(), "duplicate"), map[string]any{"name": "Copy of mine"}, nil)
	vic.ok(http.MethodPut, url("tables", table.ID.String(), "views", "order"), map[string]any{
		"personal": true, "ids": personalViews(vic, table.ID),
	}, nil)
	vic.send(http.MethodDelete, url("views", mine.ID.String()), nil).wantStatus(http.StatusNoContent)
	// Her own view comes back from the trash, though she restores nothing shared.
	restore(vic, trashItem(vic, ws.ID, "view", mine.ID)).wantStatus(http.StatusOK)

	vic.send(http.MethodPatch, url("views", shared.ID.String()), map[string]any{"name": "Hers"}).refused(http.StatusForbidden, "role")
	vic.send(http.MethodPost, url("views", shared.ID.String(), "duplicate"), map[string]any{"name": "Copy"}).refused(http.StatusForbidden, "role")
}

func personalViews(c *client, tableID uuid.UUID) []uuid.UUID {
	c.t.Helper()
	var ids []uuid.UUID
	for _, v := range getTable(c, tableID).Views {
		if v.Personal {
			ids = append(ids, v.ID)
		}
	}
	return ids
}

func TestEveryRoleMayFollowChanges(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Projects")
	table := createTable(ada, base.ID, "Tasks")
	for _, role := range authz.Roles {
		c := s.member(ws.ID, "live-"+string(role)+"@example.org", string(role), role)
		live := openLive(t, s, ticket(t, c).Ticket)
		live.expect(api.MsgReady)
		for _, r := range []struct{ resource, id string }{
			{api.ResourceWorkspace, ws.ID.String()},
			{api.ResourceBase, base.ID.String()},
			{api.ResourceTable, table.ID.String()},
		} {
			live.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: r.resource, ID: r.id})
			if got := live.expect(api.MsgSubscribed); got.ID != r.id {
				t.Fatalf("%s subscribed to %s, want %s", role, got.ID, r.id)
			}
		}
	}
}

// TestExistingMembersBecomeOwners runs the roles migration over memberships
// as M2 left them: any role text at all, and no constraint.
func TestExistingMembersBecomeOwners(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	s.member(ws.ID, "grace@example.org", "Grace", authz.RoleViewer)
	_ = ada
	sql, err := migrations.FS.ReadFile("0009_workspace_roles.sql")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := s.owner().Exec(ctx, `
		ALTER TABLE deskdb.memberships DROP CONSTRAINT memberships_role_check;
		UPDATE deskdb.memberships SET role = 'member' WHERE user_id = (SELECT id FROM deskdb.users WHERE email = 'grace@example.org')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.owner().Exec(ctx, string(sql)); err != nil {
		t.Fatalf("apply the migration: %v", err)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.memberships WHERE workspace_id = $1 AND role = 'owner'`, ws.ID); n != 2 {
		t.Fatalf("%d owners after the upgrade, want 2", n)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE deskdb.memberships SET role = 'member'`); err == nil {
		t.Fatal("a role outside the five was stored")
	}
}
