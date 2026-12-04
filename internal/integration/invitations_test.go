package integration

import (
	"context"
	"net/http"
	neturl "net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/testutil"
)

// Invitations by email and by link (#46).

var invitationToken = regexp.MustCompile(`/invite#(inv_[A-Za-z0-9_-]+)`)

// invite has the fixture's first owner invite a fresh address as an editor.
func (f *roleFixture) invite() api.Invitation {
	var inv api.Invitation
	email := strings.ReplaceAll(f.name("invitee")+"@example.org", " ", "")
	f.ada.ok(http.MethodPost, url("workspaces", f.ws.ID.String(), "invitations"),
		map[string]string{"email": email, "role": "editor"}, &inv)
	return inv
}

// backdateInvitation makes an invitation look sent long enough ago that it
// may be sent again.
func (s *server) backdateInvitation(id uuid.UUID) {
	s.t.Helper()
	if _, err := s.pool.Exec(context.Background(), `
		UPDATE deskdb.invitations SET last_sent_at = now() - interval '1 hour' WHERE id = $1`, id); err != nil {
		s.t.Fatal(err)
	}
}

// mailedToken returns the invitation token in the latest email to the
// address, and how many invitation emails it was sent.
func (s *server) mailedToken(to string) (string, int) {
	s.t.Helper()
	var (
		text  string
		count int
	)
	err := s.pool.QueryRow(context.Background(), `
		SELECT coalesce((array_agg(payload->>'text' ORDER BY created_at DESC, id DESC))[1], ''), count(*)
		FROM deskdb.jobs
		WHERE kind = 'mail.send' AND payload->>'template' = 'invitation' AND payload->>'to' IN ($1, '<' || $1 || '>')`, to).Scan(&text, &count)
	if err != nil {
		s.t.Fatalf("read the mail to %s: %v", to, err)
	}
	m := invitationToken.FindStringSubmatch(text)
	if m == nil {
		return "", count
	}
	return m[1], count
}

func invitationsURL(ws uuid.UUID, rest ...string) string {
	return url(append([]string{"workspaces", ws.String(), "invitations"}, rest...)...)
}

func listInvitations(c *client, ws uuid.UUID) []api.Invitation {
	var out []api.Invitation
	c.ok(http.MethodGet, invitationsURL(ws), nil, &out)
	return out
}

func memberRole(s *server, ws uuid.UUID, email string) authz.Role {
	s.t.Helper()
	var role authz.Role
	_ = s.pool.QueryRow(context.Background(), `
		SELECT m.role FROM deskdb.memberships m JOIN deskdb.users u ON u.id = m.user_id
		WHERE m.workspace_id = $1 AND u.email = $2`, ws, email).Scan(&role)
	return role
}

func invitationServer(t *testing.T) *server {
	return startConfigured(t, func(cfg *kernel.Config) {
		cfg.InvitationTTL = 48 * time.Hour
		cfg.Limits.SignInPerMinute = 1000
	})
}

func TestAnEmailInvitationOpensAnAccountWhileRegistrationIsClosed(t *testing.T) {
	s := invitationServer(t)
	ada, ws := s.admin()

	var inv api.Invitation
	r := ada.ok(http.MethodPost, invitationsURL(ws.ID), map[string]string{"email": "Bob@Example.org", "role": "editor"}, &inv)
	r.wantStatus(http.StatusCreated)
	if inv.Kind != "email" || inv.Email != "bob@example.org" || inv.Role != "editor" || inv.Status != "pending" ||
		inv.InvitedBy != adminName || inv.LastSentAt == nil {
		t.Fatalf("invitation %+v", inv)
	}
	if ttl := time.Until(inv.ExpiresAt); ttl < 47*time.Hour || ttl > 49*time.Hour {
		t.Fatalf("expires in %s, want the configured 48h", ttl)
	}
	// Pending invitations show in member management.
	if list := listInvitations(ada, ws.ID); len(list) != 1 || list[0].ID != inv.ID {
		t.Fatalf("listed %+v", list)
	}
	// The email went through the job queue, with the token only in it.
	token, sent := s.mailedToken("bob@example.org")
	if token == "" || sent != 1 {
		t.Fatalf("mailed token %q, %d emails", token, sent)
	}
	if s.count(`SELECT count(*) FROM deskdb.invitations WHERE token_hash = sha256(convert_to($1, 'UTF8'))`, token) != 1 {
		t.Fatal("the token is not stored as its hash only")
	}

	bob := s.browser()
	var preview api.InvitationPreview
	bob.ok(http.MethodPost, url("invitations", "preview"), map[string]string{"token": token}, &preview)
	if preview.WorkspaceName != "Home" || preview.InvitedBy != adminName || preview.Role != "editor" ||
		preview.Email != "bob@example.org" || preview.Expired || preview.AccountExists {
		t.Fatalf("preview %+v", preview)
	}

	var session api.SessionInfo
	bob.ok(http.MethodPost, url("invitations", "register"),
		map[string]string{"token": token, "name": "Bob", "password": password}, &session).wantStatus(http.StatusCreated)
	if session.User.Email != "bob@example.org" || len(session.Workspaces) != 1 ||
		session.Workspaces[0].ID != ws.ID || session.Workspaces[0].Role != "editor" {
		t.Fatalf("session %+v", session)
	}
	if bob.session().User.Name != "Bob" {
		t.Fatal("the new account is not signed in")
	}
	s.signIn("bob@example.org") // and has the password it chose

	// The token is single-use.
	s.browser().send(http.MethodPost, url("invitations", "register"),
		map[string]string{"token": token, "name": "Mallory", "password": password}).wantStatus(http.StatusNotFound)
	s.browser().send(http.MethodPost, url("invitations", "preview"), map[string]string{"token": token}).wantStatus(http.StatusNotFound)
	bob.send(http.MethodPost, url("invitations", "accept"), map[string]string{"token": token}).wantStatus(http.StatusNotFound)
	if list := listInvitations(ada, ws.ID); len(list) != 0 {
		t.Fatalf("an accepted invitation is still listed: %+v", list)
	}

	if audited(s, "invitation.create", map[string]string{"kind": "email", "email": "bob@example.org", "role": "editor"}) != 1 ||
		audited(s, "invitation.accept", map[string]string{"kind": "email", "role": "editor"}) != 1 ||
		audited(s, "auth.sign_up", map[string]string{"method": "invitation"}) != 1 {
		t.Fatal("the invitation and its acceptance are not in the audit log")
	}
}

func TestAnExistingAccountAcceptsOnlyItsOwnInvitation(t *testing.T) {
	s := invitationServer(t)
	ada, ws := s.admin()
	s.addAccount("carol@example.org", "Carol")
	dave := s.stranger("dave@example.org", "Dave")

	ada.ok(http.MethodPost, invitationsURL(ws.ID), map[string]string{"email": "carol@example.org", "role": "commenter"}, nil)
	token, _ := s.mailedToken("carol@example.org")

	var preview api.InvitationPreview
	s.browser().ok(http.MethodPost, url("invitations", "preview"), map[string]string{"token": token}, &preview)
	if !preview.AccountExists {
		t.Fatal("the preview does not say that the address has an account")
	}
	// An account cannot be registered over an existing one.
	s.browser().send(http.MethodPost, url("invitations", "register"),
		map[string]string{"token": token, "name": "Carol", "password": password}).refused(http.StatusConflict, "already exists")

	// Someone else cannot accept it.
	dave.send(http.MethodPost, url("invitations", "accept"), map[string]string{"token": token}).
		refused(http.StatusForbidden, "another email address")
	if memberRole(s, ws.ID, "dave@example.org") != "" {
		t.Fatal("a wrong email joined")
	}

	carol := s.signIn("carol@example.org")
	var joined api.WorkspaceInfo
	carol.ok(http.MethodPost, url("invitations", "accept"), map[string]string{"token": token}, &joined)
	if joined.ID != ws.ID || joined.Role != "commenter" || memberRole(s, ws.ID, "carol@example.org") != authz.RoleCommenter {
		t.Fatalf("joined %+v", joined)
	}
	carol.send(http.MethodPost, url("invitations", "accept"), map[string]string{"token": token}).wantStatus(http.StatusNotFound)

	// Accepting needs a session, and an unknown token is unknown.
	carol.send(http.MethodPost, url("invitations", "accept"), map[string]string{"token": "inv_" + strings.Repeat("x", 43)}).
		wantStatus(http.StatusNotFound)
	s.browser().send(http.MethodPost, url("invitations", "accept"), map[string]string{"token": token}).
		wantStatus(http.StatusUnauthorized)

	// A member cannot be invited again.
	ada.send(http.MethodPost, invitationsURL(ws.ID), map[string]string{"email": "carol@example.org", "role": "viewer"}).
		refused(http.StatusConflict, "already a member")
}

func TestInvitationsExpire(t *testing.T) {
	s := invitationServer(t)
	ada, ws := s.admin()
	var inv api.Invitation
	ada.ok(http.MethodPost, invitationsURL(ws.ID), map[string]string{"email": "erin@example.org", "role": "viewer"}, &inv)
	token, _ := s.mailedToken("erin@example.org")
	ada.send(http.MethodPost, invitationsURL(ws.ID), map[string]string{"email": "erin@example.org", "role": "viewer"}).
		refused(http.StatusConflict, "Resend")

	if _, err := s.pool.Exec(context.Background(),
		`UPDATE deskdb.invitations SET expires_at = now() - interval '1 second' WHERE id = $1`, inv.ID); err != nil {
		t.Fatal(err)
	}
	var preview api.InvitationPreview
	s.browser().ok(http.MethodPost, url("invitations", "preview"), map[string]string{"token": token}, &preview)
	if !preview.Expired {
		t.Fatal("the preview does not say that the invitation expired")
	}
	s.browser().send(http.MethodPost, url("invitations", "register"),
		map[string]string{"token": token, "name": "Erin", "password": password}).refused(http.StatusConflict, "expired")
	if countUsers(s) != 1 {
		t.Fatal("an expired invitation opened an account")
	}
	if list := listInvitations(ada, ws.ID); len(list) != 1 || list[0].Status != "expired" {
		t.Fatalf("listed %+v", list)
	}

	// Inviting the address again replaces the expired invitation.
	ada.ok(http.MethodPost, invitationsURL(ws.ID), map[string]string{"email": "erin@example.org", "role": "viewer"}, nil)
	if list := listInvitations(ada, ws.ID); len(list) != 1 || list[0].Status != "pending" || list[0].ID == inv.ID {
		t.Fatalf("listed %+v", list)
	}
}

func TestResendRenewsAndRevokeEnds(t *testing.T) {
	s := invitationServer(t)
	ada, ws := s.admin()
	var inv api.Invitation
	ada.ok(http.MethodPost, invitationsURL(ws.ID), map[string]string{"email": "finn@example.org", "role": "editor"}, &inv)
	first, _ := s.mailedToken("finn@example.org")

	// Not twice in a minute.
	ada.send(http.MethodPost, invitationsURL(ws.ID, inv.ID.String(), "resend"), nil).wantStatus(http.StatusTooManyRequests)
	s.backdateInvitation(inv.ID)
	ada.ok(http.MethodPost, invitationsURL(ws.ID, inv.ID.String(), "resend")+"?language=de", nil, nil)
	second, sent := s.mailedToken("finn@example.org")
	if sent != 2 || second == "" || second == first {
		t.Fatalf("resend sent %d emails, token changed: %v", sent, second != first)
	}
	if s.count(`SELECT count(*) FROM deskdb.jobs WHERE kind = 'mail.send' AND payload->>'subject' LIKE '%eingeladen%'`) != 1 {
		t.Fatal("the resent email is not in the asked language")
	}
	// The earlier email stops working.
	s.browser().send(http.MethodPost, url("invitations", "preview"), map[string]string{"token": first}).wantStatus(http.StatusNotFound)
	s.browser().ok(http.MethodPost, url("invitations", "preview"), map[string]string{"token": second}, nil)

	ada.send(http.MethodDelete, invitationsURL(ws.ID, inv.ID.String()), nil).wantStatus(http.StatusNoContent)
	s.browser().send(http.MethodPost, url("invitations", "register"),
		map[string]string{"token": second, "name": "Finn", "password": password}).wantStatus(http.StatusNotFound)
	ada.send(http.MethodDelete, invitationsURL(ws.ID, inv.ID.String()), nil).wantStatus(http.StatusNotFound)
	ada.send(http.MethodPost, invitationsURL(ws.ID, inv.ID.String(), "resend"), nil).wantStatus(http.StatusNotFound)
	if len(listInvitations(ada, ws.ID)) != 0 {
		t.Fatal("a revoked invitation is still listed")
	}
	if audited(s, "invitation.resend", map[string]string{"email": "finn@example.org"}) != 1 ||
		audited(s, "invitation.revoke", map[string]string{"email": "finn@example.org"}) != 1 {
		t.Fatal("the resend and the revocation are not in the audit log")
	}

	// An invitation of another workspace is not found here.
	other := createWorkspace(ada, "Elsewhere")
	var elsewhere api.Invitation
	ada.ok(http.MethodPost, invitationsURL(other.ID), map[string]string{"email": "gus@example.org", "role": "editor"}, &elsewhere)
	ada.send(http.MethodDelete, invitationsURL(ws.ID, elsewhere.ID.String()), nil).wantStatus(http.StatusNotFound)
}

func TestInvitationLinks(t *testing.T) {
	s := invitationServer(t)
	ada, ws := s.admin()

	// A link never grants owner.
	ada.send(http.MethodPost, url("workspaces", ws.ID.String(), "invitation-links"), map[string]any{"role": "owner"}).
		wantStatus(http.StatusUnprocessableEntity)
	if _, err := s.pool.Exec(context.Background(), `
		INSERT INTO deskdb.invitations (workspace_id, kind, role, token_hash, expires_at)
		VALUES ($1, 'link', 'owner', '\x00', now() + interval '1 day')`, ws.ID); err == nil {
		t.Fatal("the database stores a link that makes owners")
	}

	var link api.InvitationLinkCreated
	ada.ok(http.MethodPost, url("workspaces", ws.ID.String(), "invitation-links"),
		map[string]any{"role": "viewer", "maxUses": 2, "expiresInDays": 3}, &link)
	if link.Invitation.Kind != "link" || link.Invitation.Role != "viewer" || link.Invitation.MaxUses == nil ||
		*link.Invitation.MaxUses != 2 || !strings.HasPrefix(link.URL, testutil.PublicOrigin+"/invite#inv_") ||
		!strings.HasSuffix(link.URL, link.Token) {
		t.Fatalf("link %+v", link)
	}
	if ttl := time.Until(link.Invitation.ExpiresAt); ttl < 71*time.Hour || ttl > 73*time.Hour {
		t.Fatalf("the link expires in %s, want 3 days", ttl)
	}
	body := map[string]string{"token": link.Token}

	// Existing accounts join with it; joining again uses nothing up.
	hank := s.stranger("hank@example.org", "Hank")
	hank.ok(http.MethodPost, url("invitations", "accept"), body, nil)
	hank.ok(http.MethodPost, url("invitations", "accept"), body, nil)
	if memberRole(s, ws.ID, "hank@example.org") != authz.RoleViewer {
		t.Fatal("the link did not make a viewer")
	}

	// A new person asks for an invitation by email through it, and the
	// answer does not tell whether the address is known.
	anon := s.browser()
	anon.send(http.MethodPost, url("invitations", "request"),
		map[string]string{"token": link.Token, "email": "hank@example.org"}).wantStatus(http.StatusAccepted)
	anon.send(http.MethodPost, url("invitations", "request"),
		map[string]string{"token": link.Token, "email": "ivy@example.org"}).wantStatus(http.StatusAccepted)
	if _, n := s.mailedToken("hank@example.org"); n != 0 {
		t.Fatal("a member was sent an invitation")
	}
	// A link token does not open an account by itself.
	anon.send(http.MethodPost, url("invitations", "register"),
		map[string]string{"token": link.Token, "name": "Ivy", "password": password}).refused(http.StatusUnprocessableEntity, "email")
	token, _ := s.mailedToken("ivy@example.org")
	ivy := s.browser()
	ivy.ok(http.MethodPost, url("invitations", "register"), map[string]string{"token": token, "name": "Ivy", "password": password}, nil)
	if memberRole(s, ws.ID, "ivy@example.org") != authz.RoleViewer {
		t.Fatal("the invitation asked for through the link did not make a viewer")
	}

	// Two people used it up.
	list := listInvitations(ada, ws.ID)
	if len(list) != 1 || list[0].Uses != 2 || list[0].Status != "used" {
		t.Fatalf("listed %+v", list)
	}
	jack := s.stranger("jack@example.org", "Jack")
	jack.send(http.MethodPost, url("invitations", "accept"), body).wantStatus(http.StatusNotFound)
	anon.send(http.MethodPost, url("invitations", "request"),
		map[string]string{"token": link.Token, "email": "kim@example.org"}).wantStatus(http.StatusNotFound)

	// A revoked link stops working.
	var open api.InvitationLinkCreated
	ada.ok(http.MethodPost, url("workspaces", ws.ID.String(), "invitation-links"), map[string]any{"role": "editor"}, &open)
	ada.send(http.MethodDelete, invitationsURL(ws.ID, open.Invitation.ID.String()), nil).wantStatus(http.StatusNoContent)
	jack.send(http.MethodPost, url("invitations", "accept"), map[string]string{"token": open.Token}).wantStatus(http.StatusNotFound)
	if audited(s, "invitation.revoke", map[string]string{"kind": "link"}) != 1 ||
		audited(s, "invitation.request", map[string]string{"email": "ivy@example.org"}) != 1 ||
		audited(s, "invitation.accept", map[string]string{"kind": "link"}) != 1 {
		t.Fatal("the link's events are not in the audit log")
	}
}

func TestInvitationsCannotEscalateRoles(t *testing.T) {
	s := invitationServer(t)
	ada, ws := s.admin()
	admin := s.member(ws.ID, "admin@example.net", "Admin", authz.RoleAdmin)

	// Only an owner invites an owner.
	admin.send(http.MethodPost, invitationsURL(ws.ID), map[string]string{"email": "lee@example.org", "role": "owner"}).
		refused(http.StatusForbidden, "owner")
	var owner api.Invitation
	ada.ok(http.MethodPost, invitationsURL(ws.ID), map[string]string{"email": "lee@example.org", "role": "owner"}, &owner)
	s.backdateInvitation(owner.ID)
	admin.send(http.MethodPost, invitationsURL(ws.ID, owner.ID.String(), "resend"), nil).refused(http.StatusForbidden, "owner")
	admin.send(http.MethodDelete, invitationsURL(ws.ID, owner.ID.String()), nil).refused(http.StatusForbidden, "owner")

	// An invitation is worth no more than its maker may still give.
	var byAdmin api.Invitation
	admin.ok(http.MethodPost, invitationsURL(ws.ID), map[string]string{"email": "mo@example.org", "role": "admin"}, &byAdmin)
	var link api.InvitationLinkCreated
	admin.ok(http.MethodPost, url("workspaces", ws.ID.String(), "invitation-links"), map[string]any{"role": "admin"}, &link)
	adminID := userID(s, "admin@example.net")
	ada.ok(http.MethodPatch, url("workspaces", ws.ID.String(), "members", adminID.String()), map[string]string{"role": "editor"}, nil)

	token, _ := s.mailedToken("mo@example.org")
	s.browser().send(http.MethodPost, url("invitations", "register"),
		map[string]string{"token": token, "name": "Mo", "password": password}).wantStatus(http.StatusNotFound)
	nia := s.stranger("nia@example.org", "Nia")
	nia.send(http.MethodPost, url("invitations", "accept"), map[string]string{"token": link.Token}).wantStatus(http.StatusNotFound)
	if memberRole(s, ws.ID, "nia@example.org") != "" {
		t.Fatal("a demoted admin's link still admitted someone")
	}

	// An owner who resends it vouches for it again.
	s.backdateInvitation(byAdmin.ID)
	ada.ok(http.MethodPost, invitationsURL(ws.ID, byAdmin.ID.String(), "resend"), nil, nil)
	token, _ = s.mailedToken("mo@example.org")
	s.browser().ok(http.MethodPost, url("invitations", "register"), map[string]string{"token": token, "name": "Mo", "password": password}, nil)
	if memberRole(s, ws.ID, "mo@example.org") != authz.RoleAdmin {
		t.Fatal("the resent invitation did not make an admin")
	}
}

func TestSingleSignOnAcceptsAnInvitationWhileRegistrationIsClosed(t *testing.T) {
	s, idp, ada := ssoServer(t, nil)
	ws := ada.session().Workspaces[0]

	ada.ok(http.MethodPost, invitationsURL(ws.ID), map[string]string{"email": "olga@example.com", "role": "editor"}, nil)
	token, _ := s.mailedToken("olga@example.com")

	// Someone else's verified identity cannot use it.
	idp.SignIn(testutil.Person{Subject: "u-2", Email: "pat@example.com", EmailVerified: true, Name: "Pat"})
	pat := s.browser()
	wantLanding(t, pat.invitationSSO(token), "/sign-in", "invitation_invalid")
	if countUsers(s) != 1 {
		t.Fatal("an account was opened for the wrong identity")
	}

	idp.SignIn(testutil.Person{Subject: "u-1", Email: "olga@example.com", EmailVerified: true, Name: "Olga"})
	olga := s.browser()
	landed := olga.invitationSSO(token)
	if landed.Path != "/" || landed.Query().Get("joined") != ws.ID.String() {
		t.Fatalf("landed on %s", landed)
	}
	if olga.session().User.Email != "olga@example.com" || memberRole(s, ws.ID, "olga@example.com") != authz.RoleEditor {
		t.Fatal("the identity did not join as an editor")
	}
	if audited(s, "auth.identity_link", map[string]string{"proof": "invitation"}) != 1 {
		t.Fatal("the account opened through the invitation is not in the audit log")
	}
	// Used up.
	s.browser().send(http.MethodPost, url("invitations", "sso", "oidc"), map[string]string{"token": token}).
		wantStatus(http.StatusNotFound)

	// An existing account signs in through a link and joins.
	other := createWorkspace(ada, "Other")
	idp.SignIn(testutil.Person{Subject: "u-1", Email: "olga@example.com", EmailVerified: true, Name: "Olga"})
	var otherLink api.InvitationLinkCreated
	ada.ok(http.MethodPost, url("workspaces", other.ID.String(), "invitation-links"), map[string]any{"role": "viewer"}, &otherLink)
	landed = s.browser().invitationSSO(otherLink.Token)
	if landed.Query().Get("joined") != other.ID.String() || memberRole(s, other.ID, "olga@example.com") != authz.RoleViewer {
		t.Fatalf("landed on %s", landed)
	}

	// An account with a second factor gives it first, and the invitation
	// waits: it is accepted only by a signed-in account.
	enrolTOTP(s, olga)
	third := createWorkspace(ada, "Third")
	var thirdLink api.InvitationLinkCreated
	ada.ok(http.MethodPost, url("workspaces", third.ID.String(), "invitation-links"), map[string]any{"role": "viewer"}, &thirdLink)
	idp.SignIn(testutil.Person{Subject: "u-1", Email: "olga@example.com", EmailVerified: true, Name: "Olga"})
	landed = s.browser().invitationSSO(thirdLink.Token)
	if landed.Path != "/sign-in" || landed.Query().Get("step") != "second-factor" || memberRole(s, third.ID, "olga@example.com") != "" {
		t.Fatalf("landed on %s", landed)
	}
}

// invitationSSO walks a browser through a sign-in that accepts an invitation
// and returns where it ended up.
func (c *client) invitationSSO(token string) *neturl.URL {
	c.t.Helper()
	var start api.LinkStart
	c.ok(http.MethodPost, url("invitations", "sso", "oidc"), map[string]string{"token": token}, &start)
	return c.linkFlow(start.RedirectURL)
}
