package integration

import (
	"net/http"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
)

// Turning on "require two-factor" ends what live connections of one-factor
// credentials follow, without waiting for them to reconnect.
func TestRequiringTwoFactorCutsOffLiveConnections(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	bob := s.member(ws.ID, "bob@example.org", "Bob", authz.RoleEditor)
	base := createBase(ada, ws.ID, "Projects")
	table := firstTable(ada, base.ID)
	secret := createToken(bob, "feed", authz.AccessRead, ws.ID).Secret

	feed := openLive(t, s, tokenTicket(t, s, secret))
	feed.expect(api.MsgReady)
	feed.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: api.ResourceTable, ID: table.ID.String()})
	if m := feed.expectAnswer(); m.Type != api.MsgSubscribed {
		t.Fatalf("the feed: %+v", m)
	}
	web := openLive(t, s, ticket(t, bob).Ticket)
	web.expect(api.MsgReady)
	web.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: api.ResourceTable, ID: table.ID.String()})
	web.expect(api.MsgSubscribed)

	enrolTOTP(s, ada)
	ada.ok(http.MethodPut, url("workspaces", ws.ID.String(), "security"), api.WorkspaceSecurity{RequireTwoFactor: true}, nil)

	// The token's feed ends at once.
	if m := feed.expectAny(api.MsgUnsubscribed, api.MsgEvent); m.Type != api.MsgUnsubscribed || m.Code != api.CodeRevoked {
		t.Fatalf("the token feed after the switch: %+v", m)
	}
	// Bob's password-only session loses its connection too.
	for range web.msgs {
	}
}
