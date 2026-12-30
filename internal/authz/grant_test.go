package authz

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/kernel"
)

// TestEveryActionHasACapability fails for an action that no capability group
// holds, so that a new action cannot be added without deciding which tokens
// may take it.
func TestEveryActionHasACapability(t *testing.T) {
	for _, a := range Actions {
		g := GroupOf(a)
		if g == "" {
			t.Errorf("action %s has no capability group", a)
			continue
		}
		if g == CapPersonal || !g.Valid() {
			t.Errorf("action %s is in %q, which is not an action group", a, g)
		}
	}
	for a := range groups {
		found := false
		for _, known := range Actions {
			found = found || known == a
		}
		if !found {
			t.Errorf("the group table lists %s, which is not an action", a)
		}
	}
}

// TestCapabilityGroupsMatchTheContract pins the table of the groups.
func TestCapabilityGroupsMatchTheContract(t *testing.T) {
	want := map[Capability][]Action{
		CapRead:    {ActionRead, ActionExport, ActionPageRead},
		CapRecords: {ActionRecordWrite, ActionComment, ActionImport, ActionPersonalViewEdit},
		CapSchema:  {ActionSchemaEdit, ActionViewEdit, ActionPageWrite},
		CapDelete:  {ActionRecordDelete, ActionSchemaDelete, ActionTrashRestore},
		CapManage: {ActionWorkspaceUpdate, ActionMembersManage, ActionShareManage, ActionWebhooksManage,
			ActionAutomationManage, ActionAuditRead, ActionSnapshotsManage, ActionTrashPurge, ActionSecurityManage,
			ActionPgConnect, ActionPgConnManage, ActionPageAccess},
	}
	n := 0
	for c, actions := range want {
		for _, a := range actions {
			n++
			if GroupOf(a) != c {
				t.Errorf("%s is in %q, want %q", a, GroupOf(a), c)
			}
		}
	}
	if n != len(Actions) {
		t.Errorf("the contract lists %d actions, the package has %d", n, len(Actions))
	}
}

func grantCtx(entries ...*Entry) context.Context {
	g := &Grant{Entries: map[uuid.UUID]*Entry{}}
	for _, e := range entries {
		g.Entries[e.WorkspaceID] = e
	}
	return WithGrant(context.Background(), g)
}

func caps(cs ...Capability) map[Capability]bool {
	out := map[Capability]bool{}
	for _, c := range cs {
		out[c] = true
	}
	return out
}

func TestScopeChecksFollowTheGrant(t *testing.T) {
	ws, other, inside, outside := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	whole := &Entry{WorkspaceID: ws, Capabilities: caps(CapRead, CapRecords)}
	limited := &Entry{WorkspaceID: other, Bases: map[uuid.UUID]bool{inside: true}, Capabilities: caps(CapRead, CapRecords)}
	ctx := grantCtx(whole, limited)

	if err := CheckScope(ctx, ws, ActionRecordWrite); err != nil {
		t.Errorf("records.write with records: %v", err)
	}
	if err := CheckScope(ctx, ws, ActionRecordDelete); err == nil || kernel.AsNotFound(err) {
		t.Errorf("records.delete without delete: %v, want forbidden", err)
	}
	if err := CheckScope(ctx, uuid.New(), ActionRead); !kernel.AsNotFound(err) {
		t.Errorf("a workspace outside the grant: %v, want not found", err)
	}
	// A limited entry covers no workspace-level action, not even read.
	if err := CheckScope(ctx, other, ActionRead); err == nil || kernel.AsNotFound(err) {
		t.Errorf("workspace.read with a base-limited entry: %v, want forbidden", err)
	}
	if err := CheckShell(ctx, other); err != nil {
		t.Errorf("the shell of a base-limited entry: %v", err)
	}
	if err := CheckBaseScope(ctx, other, inside, ActionRecordWrite); err != nil {
		t.Errorf("a granted base: %v", err)
	}
	if err := CheckBaseScope(ctx, other, outside, ActionRead); !kernel.AsNotFound(err) {
		t.Errorf("a base outside the list: %v, want not found", err)
	}
	if err := CheckBaseScope(ctx, other, inside, ActionSchemaEdit); err == nil || kernel.AsNotFound(err) {
		t.Errorf("schema.edit without schema: %v, want forbidden", err)
	}
	if !BaseVisible(ctx, ws, outside) || BaseVisible(ctx, other, outside) || !BaseVisible(ctx, other, inside) {
		t.Error("BaseVisible does not follow the base list")
	}
	if !BaseVisible(context.Background(), ws, outside) || !PersonalData(context.Background(), ws) {
		t.Error("a session sees every base and personal data as far as the token goes")
	}
	if PersonalData(ctx, ws) {
		t.Error("personal data without the capability")
	}
	if !PersonalData(grantCtx(&Entry{WorkspaceID: ws, Capabilities: caps(CapRead, CapPersonal)}), ws) {
		t.Error("no personal data with the capability")
	}
}

func TestForAgentsDropsManageFromACopy(t *testing.T) {
	ws := uuid.New()
	stored := &Grant{Entries: map[uuid.UUID]*Entry{ws: {WorkspaceID: ws, Capabilities: caps(CapRead, CapManage, CapRecords)}}}
	ctx := ForAgents(WithGrant(context.Background(), stored))
	if err := CheckScope(ctx, ws, ActionWebhooksManage); err == nil {
		t.Error("manage survives ForAgents")
	}
	if err := CheckScope(ctx, ws, ActionRecordWrite); err != nil {
		t.Errorf("records lost: %v", err)
	}
	if !stored.Entries[ws].Has(CapManage) {
		t.Error("ForAgents changed the stored grant")
	}
	if ctx := ForAgents(context.Background()); GrantFrom(ctx) != nil {
		t.Error("ForAgents made a grant out of nothing")
	}
}
