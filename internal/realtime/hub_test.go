package realtime

import (
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
)

// A subscription made while a revalidation round ran was not asked about, so
// that round has no answer for it and must not read the missing answer as
// "no longer a member" (it was checked when it arrived).
func TestCloseIfRevokedLeavesUnaskedSubscriptions(t *testing.T) {
	user, asked, arrived := uuid.New(), uuid.New(), uuid.New()
	c := &conn{
		actor: auth.Actor{UserID: user},
		subs: map[resourceKey]uuid.UUID{
			{api.ResourceTable, uuid.New()}: asked,
			{api.ResourceTable, uuid.New()}: arrived,
		},
	}
	askedPair := authz.Membership{WorkspaceID: asked, UserID: user}
	queried := map[authz.Membership]bool{askedPair: true}
	decisions := map[authz.Membership]authz.Decision{askedPair: {Member: true}}

	(&Service{}).closeIfRevoked(c, queried, decisions)
	if c.closing.Load() {
		t.Fatal("the connection was closed for a subscription the round did not ask about")
	}
}
