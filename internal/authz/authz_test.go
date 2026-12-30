package authz

import (
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/testutil"
)

func TestMembersAnswersManyPairsAtOnce(t *testing.T) {
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	svc := New(pool)

	ada := testutil.NewUser(t, pool, "ada@example.org", "Ada")
	grace := testutil.NewUser(t, pool, "grace@example.org", "Grace")
	// Grace also belongs to Ada's workspace; Ada does not belong to Grace's.
	testutil.AddMembership(t, pool, ada.WorkspaceID, grace.ID, "editor")

	pairs := []Membership{
		{UserID: ada.ID, WorkspaceID: ada.WorkspaceID},     // yes
		{UserID: grace.ID, WorkspaceID: ada.WorkspaceID},   // yes
		{UserID: ada.ID, WorkspaceID: grace.WorkspaceID},   // no
		{UserID: uuid.New(), WorkspaceID: ada.WorkspaceID}, // no
		{UserID: ada.ID, WorkspaceID: uuid.New()},          // no
	}
	members, err := svc.Members(t.Context(), pairs)
	if err != nil {
		t.Fatalf("members: %v", err)
	}
	want := map[Membership]bool{
		{UserID: ada.ID, WorkspaceID: ada.WorkspaceID}:   true,
		{UserID: grace.ID, WorkspaceID: ada.WorkspaceID}: true,
	}
	if len(members) != len(want) {
		t.Fatalf("found %d members, want %d: %v", len(members), len(want), members)
	}
	for pair := range want {
		if !members[pair] {
			t.Fatalf("user %s is a member of %s but was not found", pair.UserID, pair.WorkspaceID)
		}
	}

	// Nothing to ask, nothing to answer, and no query to fail.
	if empty, err := svc.Members(t.Context(), nil); err != nil || len(empty) != 0 {
		t.Fatalf("no pairs: %v %v", empty, err)
	}
}

// TestTheRoleMatrix pins the matrix in docs/PERMISSIONS.md. A change to what
// a role may do is a change to this table, made on purpose.
func TestTheRoleMatrix(t *testing.T) {
	const (
		o = RoleOwner
		a = RoleAdmin
		e = RoleEditor
		c = RoleCommenter
		v = RoleViewer
	)
	want := map[Action][]Role{
		ActionRead:             {o, a, e, c, v},
		ActionWorkspaceUpdate:  {o, a},
		ActionMembersManage:    {o, a},
		ActionSchemaEdit:       {o, a, e},
		ActionSchemaDelete:     {o, a, e},
		ActionViewEdit:         {o, a, e},
		ActionPersonalViewEdit: {o, a, e, c, v},
		ActionRecordWrite:      {o, a, e},
		ActionRecordDelete:     {o, a, e},
		ActionComment:          {o, a, e, c},
		ActionShareManage:      {o, a},
		ActionWebhooksManage:   {o, a},
		ActionImport:           {o, a, e},
		ActionExport:           {o, a, e, c, v},
		ActionTrashRestore:     {o, a, e},
		ActionTrashPurge:       {o, a},
		ActionSecurityManage:   {o},
		ActionAutomationManage: {o, a, e},
		ActionAuditRead:        {o, a},
		ActionSnapshotsManage:  {o, a},
		ActionPgConnect:        {o, a, e, c, v},
		ActionPgConnManage:     {o},
		ActionPageRead:         {o, a, e, c, v},
		ActionPageWrite:        {o, a, e},
		ActionPageAccess:       {o, a, e},
	}
	if len(want) != len(Actions) {
		t.Fatalf("the table covers %d actions, the package has %d", len(want), len(Actions))
	}
	for _, action := range Actions {
		allowed, ok := want[action]
		if !ok {
			t.Fatalf("the table says nothing about %s", action)
		}
		for _, role := range Roles {
			if got, expect := Can(role, action), slices.Contains(allowed, role); got != expect {
				t.Errorf("Can(%s, %s) = %v, want %v", role, action, got, expect)
			}
		}
	}
}

func TestUnknownRolesAndActionsAreRefused(t *testing.T) {
	if Can("superuser", ActionRead) || Can("", ActionRead) {
		t.Fatal("an unknown role may read")
	}
	if Can(RoleOwner, "workspace.delete-everything") {
		t.Fatal("an unknown action is allowed")
	}
	if got := Capabilities("nobody"); len(got) != 0 {
		t.Fatalf("an unknown role has capabilities %v", got)
	}
	if got := Capabilities(RoleViewer); !slices.Equal(got, []string{"workspace.read", "views.personal", "data.export", "pgconn.own", "page.read"}) {
		t.Fatalf("a viewer's capabilities are %v", got)
	}
}

func TestSeesPersonal(t *testing.T) {
	for _, role := range Roles {
		if got := role.SeesPersonal(false); got != !role.Restricted() {
			t.Errorf("%s without the flag: %v", role, got)
		}
		if !role.SeesPersonal(true) {
			t.Errorf("%s with the flag does not see personal data", role)
		}
	}
}
