package authz

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/testutil"
)

// Recheck must agree with the single-item functions on the same data.
func TestRecheckAgreesWithMembershipAndMembershipIn(t *testing.T) {
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	svc := New(pool)
	ctx := context.Background()

	ada := testutil.NewUser(t, pool, "ada@example.org", "Ada")
	grace := testutil.NewUser(t, pool, "grace@example.org", "Grace")
	hopper := testutil.NewUser(t, pool, "hopper@example.org", "Hopper")
	testutil.AddMembership(t, pool, ada.WorkspaceID, grace.ID, "viewer")
	testutil.AddMembership(t, pool, ada.WorkspaceID, hopper.ID, "admin")

	baseID := uuid.New()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO deskdb.bases (id, workspace_id, schema_name, name) VALUES ($1::uuid, $2, 'b_' || replace($1::uuid::text, '-', ''), 'Base')`, []any{baseID, ada.WorkspaceID}},
		// A base role raises a viewer; an admin keeps the workspace role.
		{`INSERT INTO deskdb.base_roles (base_id, workspace_id, user_id, role) VALUES ($1, $2, $3, 'editor')`, []any{baseID, ada.WorkspaceID, grace.ID}},
		{`INSERT INTO deskdb.base_roles (base_id, workspace_id, user_id, role) VALUES ($1, $2, $3, 'viewer')`, []any{baseID, ada.WorkspaceID, hopper.ID}},
		{`UPDATE deskdb.workspaces SET require_two_factor = true WHERE id = $1`, []any{grace.WorkspaceID}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("fixture: %v", err)
		}
	}

	asked := []Membership{
		{UserID: ada.ID, WorkspaceID: ada.WorkspaceID},
		{UserID: grace.ID, WorkspaceID: ada.WorkspaceID},
		{UserID: grace.ID, WorkspaceID: ada.WorkspaceID, BaseID: baseID},
		{UserID: hopper.ID, WorkspaceID: ada.WorkspaceID, BaseID: baseID},
		{UserID: ada.ID, WorkspaceID: grace.WorkspaceID},               // not a member
		{UserID: grace.ID, WorkspaceID: grace.WorkspaceID},             // two-factor required
		{UserID: uuid.New(), WorkspaceID: ada.WorkspaceID},             // no such user
		{UserID: ada.ID, WorkspaceID: uuid.New()},                      // no such workspace
		{UserID: ada.ID, WorkspaceID: ada.WorkspaceID, BaseID: baseID}, // owner in a base
		{UserID: ada.ID, WorkspaceID: ada.WorkspaceID},                 // asked twice
	}
	got, err := svc.Recheck(ctx, asked)
	if err != nil {
		t.Fatalf("recheck: %v", err)
	}
	for _, a := range asked {
		var want Membership
		var werr error
		if a.BaseID == uuid.Nil {
			want, werr = svc.Membership(ctx, a.UserID, a.WorkspaceID)
		} else {
			want, werr = svc.MembershipIn(ctx, a.UserID, a.WorkspaceID, a.BaseID)
		}
		d := got[a]
		if d.Member != (werr == nil) {
			t.Fatalf("%+v: member = %v, single-item error = %v", a, d.Member, werr)
		}
		if werr == nil && d.Membership != want {
			t.Errorf("%+v:\n got  %+v\n want %+v", a, d.Membership, want)
		}
	}
	if d := got[asked[2]]; d.Membership.Role != RoleEditor || d.Membership.WorkspaceRole != RoleViewer {
		t.Errorf("grace in the base: %+v", d.Membership)
	}
	if d := got[asked[3]]; d.Membership.Role != RoleAdmin {
		t.Errorf("an admin keeps the workspace role in a base: %+v", d.Membership)
	}
	if d := got[asked[5]]; !d.TwoFactorMissing(false) || d.TwoFactorMissing(true) {
		t.Errorf("two-factor: %+v", d)
	}
	if d := got[asked[4]]; d.TwoFactorMissing(false) {
		t.Errorf("a non-member has no two-factor decision: %+v", d)
	}

	if empty, err := svc.Recheck(ctx, nil); err != nil || len(empty) != 0 {
		t.Fatalf("nothing asked: %v %v", empty, err)
	}
}
