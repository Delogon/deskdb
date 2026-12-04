package integration

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Fixes from the M3 review of authentication and identity (A1-A11, P4, P11).

func TestEnablingTwoFactorEndsOtherSessionsAndPasswordNoLongerConfirms(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.Limits.SignInPerMinute = 1000 })
	ada, _ := s.admin()
	other := s.signIn(adminEmail)
	other.ok(http.MethodGet, apiPrefix+"/auth/two-factor", nil, nil)

	secret, _ := enrolTOTP(s, ada)
	other.send(http.MethodGet, apiPrefix+"/auth/two-factor", nil).wantStatus(http.StatusUnauthorized)
	ada.ok(http.MethodGet, apiPrefix+"/auth/two-factor", nil, nil)

	// With a second factor, the password does not confirm.
	age(s, adminEmail)
	ada.send(http.MethodPost, apiPrefix+"/auth/reauthenticate", api.ReauthenticateInput{Password: password}).
		refused(http.StatusUnprocessableEntity, "authenticator app or a passkey")
	ada.send(http.MethodDelete, apiPrefix+"/auth/two-factor/totp", nil).wantStatus(http.StatusForbidden)
	ada.ok(http.MethodPost, apiPrefix+"/auth/reauthenticate", api.ReauthenticateInput{Code: freshCode(s, adminEmail, secret)}, nil)
	ada.send(http.MethodDelete, apiPrefix+"/auth/two-factor/totp", nil).wantStatus(http.StatusNoContent)
}

func TestIdentitiesAndSecuritySettingsAreSessionOnlyAndNeedARecentSignIn(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.Limits.SignInPerMinute = 1000 })
	ada, ws := s.admin()
	bot := s.withToken(createToken(ada, "bot", authz.AccessWrite, ws.ID).Secret)
	security := url("workspaces", ws.ID.String(), "security")

	bot.send(http.MethodGet, apiPrefix+"/auth/identities", nil).wantStatus(http.StatusForbidden)
	bot.send(http.MethodPost, apiPrefix+"/auth/identities/github", nil).wantStatus(http.StatusForbidden)
	bot.send(http.MethodDelete, apiPrefix+"/auth/identities/"+uuid.NewString(), nil).wantStatus(http.StatusForbidden)
	bot.send(http.MethodPut, security, api.WorkspaceSecurity{RequireTwoFactor: false}).wantStatus(http.StatusForbidden)

	age(s, adminEmail)
	for _, r := range []response{
		ada.send(http.MethodPost, apiPrefix+"/auth/identities/github", nil),
		ada.send(http.MethodDelete, apiPrefix+"/auth/identities/"+uuid.NewString(), nil),
		ada.send(http.MethodPut, security, api.WorkspaceSecurity{RequireTwoFactor: false}),
	} {
		r.refused(http.StatusForbidden, "Confirm it is you")
	}
	ada.ok(http.MethodPost, apiPrefix+"/auth/reauthenticate", api.ReauthenticateInput{Password: password}, nil)
	ada.ok(http.MethodPut, security, api.WorkspaceSecurity{RequireTwoFactor: false}, nil)
}

func TestReadTokensCannotReadTheAuditLogAndTokenActionsAreAudited(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	reader := s.withToken(createToken(ada, "reader", authz.AccessRead, ws.ID).Secret)
	writer := createToken(ada, "writer", authz.AccessWrite, ws.ID)
	w := s.withToken(writer.Secret)

	reader.send(http.MethodGet, url("workspaces", ws.ID.String(), "audit"), nil).wantStatus(http.StatusForbidden)
	createBase(w, ws.ID, "By token")
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events
		WHERE workspace_id = $1 AND details->>'via' = 'api_token' AND details->>'viaId' = $2`,
		ws.ID, writer.Token.ID.String()); n == 0 {
		t.Fatal("no audit entry names the token that acted")
	}
}

func TestMembershipChangesHoldToTwoFactorAndCleanUp(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.Limits.SignInPerMinute = 1000 })
	ada, ws := s.admin()
	bob := s.member(ws.ID, "bob@example.org", "Bob", authz.RoleAdmin)
	carol := s.member(ws.ID, "carol@example.org", "Carol", authz.RoleViewer)
	carolID, bobID := userID(s, "carol@example.org"), userID(s, "bob@example.org")
	member := func(id uuid.UUID) string { return url("workspaces", ws.ID.String(), "members", id.String()) }

	// P11: a base role does not survive a promotion.
	base := createBase(ada, ws.ID, "Projects")
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.pool.Exec(context.Background(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO deskdb.base_roles (base_id, workspace_id, user_id, role) VALUES ($1, $2, $3, 'editor')`, base.ID, ws.ID, carolID)
	ada.ok(http.MethodPatch, member(carolID), map[string]string{"role": "admin"}, nil)
	if n := s.count(`SELECT count(*) FROM deskdb.base_roles WHERE user_id = $1`, carolID); n != 0 {
		t.Fatalf("%d base roles outlived a promotion to admin", n)
	}
	ada.ok(http.MethodPatch, member(carolID), map[string]string{"role": "viewer"}, nil)

	// P4: with the requirement on, a one-factor admin cannot change members,
	// but may leave.
	enrolTOTP(s, ada)
	ada.ok(http.MethodPut, url("workspaces", ws.ID.String(), "security"), api.WorkspaceSecurity{RequireTwoFactor: true}, nil)
	bob.send(http.MethodPatch, member(carolID), map[string]string{"role": "editor"}).refused(http.StatusForbidden, "requires two-factor")
	bob.send(http.MethodDelete, member(carolID), nil).refused(http.StatusForbidden, "requires two-factor")
	bob.send(http.MethodDelete, member(bobID), nil).wantStatus(http.StatusNoContent)

	// A11: removing a member revokes their tokens for the workspace.
	exec(`UPDATE deskdb.workspaces SET require_two_factor = false WHERE id = $1`, ws.ID)
	token := createToken(carol, "carol's", authz.AccessWrite, ws.ID)
	ada.send(http.MethodDelete, member(carolID), nil).wantStatus(http.StatusNoContent)
	if n := s.count(`SELECT count(*) FROM deskdb.sessions WHERE id = $1 AND revoked_at IS NOT NULL`, token.Token.ID); n != 1 {
		t.Fatal("the removed member's token was not revoked")
	}
}

func TestALinkCannotReviveAnotherInvitation(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	var mail api.Invitation
	ada.ok(http.MethodPost, invitationsURL(ws.ID), map[string]string{"email": "x@example.org", "role": "admin"}, &mail)
	var link api.InvitationLinkCreated
	ada.ok(http.MethodPost, url("workspaces", ws.ID.String(), "invitation-links"), map[string]any{"role": "viewer"}, &link)
	s.backdateInvitation(mail.ID)
	_, before := s.mailedToken("x@example.org")

	s.browser().send(http.MethodPost, url("invitations", "request"),
		map[string]string{"token": link.Token, "email": "x@example.org"}).wantStatus(http.StatusAccepted)
	if _, after := s.mailedToken("x@example.org"); after != before {
		t.Fatalf("the link sent the invitation again (%d to %d mails)", before, after)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'invitation.resend'`); n != 0 {
		t.Fatal("the link caused a resend")
	}
}
