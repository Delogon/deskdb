package authz

import (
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
