package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Personal access tokens, driven through HTTP. A token client sends what a
// script would: an Authorization header, and none of the headers a browser
// adds.

// bearerTransport adds a token to every request and nothing else.
type bearerTransport struct{ token string }

func (b bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Del("Origin")
	req.Header.Del("Sec-Fetch-Site")
	req.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(req)
}

// withToken is a client that authenticates with the token alone.
func (s *server) withToken(secret string) *client {
	return &client{t: s.t, base: s.url, http: &http.Client{Transport: bearerTransport{secret}, Timeout: 20 * time.Second}}
}

// createToken makes a token for c with one scope per workspace.
func createToken(c *client, name string, access authz.Access, workspaces ...uuid.UUID) api.APITokenCreated {
	c.t.Helper()
	scopes := make([]api.TokenScope, len(workspaces))
	for i, id := range workspaces {
		scopes[i] = api.TokenScope{WorkspaceID: id, Access: string(access)}
	}
	var created api.APITokenCreated
	r := c.send(http.MethodPost, url("tokens"), api.APITokenCreate{Name: name, ExpiresInDays: 30, Scopes: scopes})
	r.wantStatus(http.StatusCreated)
	r.into(&created)
	return created
}

func TestTokenAuthenticatesAPIRequestsOnly(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Projects")
	table := createTable(ada, base.ID, "Tasks")

	created := createToken(ada, "Nightly sync", authz.AccessWrite, ws.ID)
	if !strings.HasPrefix(created.Secret, "dsk_") || len(created.Secret) < 40 {
		t.Fatalf("secret %q, want a long dsk_ token", created.Secret)
	}
	if created.Token.Hint != created.Secret[len(created.Secret)-4:] {
		t.Errorf("hint %q is not the end of the secret", created.Token.Hint)
	}

	// The secret is stored only as a hash and listed never again.
	var tokens []api.APIToken
	r := ada.ok(http.MethodGet, url("tokens"), nil, &tokens)
	if len(tokens) != 1 || tokens[0].ID != created.Token.ID || tokens[0].LastUsedAt != nil {
		t.Fatalf("tokens %+v, want the new one, unused", tokens)
	}
	if strings.Contains(string(r.body), created.Secret) {
		t.Fatal("the token list shows the secret")
	}
	if n := s.count(`SELECT count(*) FROM deskdb.sessions WHERE token_hash = convert_to($1, 'UTF8') OR name = $1`, created.Secret); n != 0 {
		t.Fatal("the secret is stored in clear")
	}
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'api_token.create' AND object_id = $1 AND details::text NOT LIKE '%dsk_%'`, created.Token.ID.String()); n != 1 {
		t.Fatalf("%d creation events without the secret, want 1", n)
	}

	// A script reads and writes with the token alone, without the headers a
	// browser sends, so cross-origin protection does not stand in its way.
	bot := s.withToken(created.Secret)
	var workspaces []api.WorkspaceInfo
	bot.ok(http.MethodGet, url("workspaces"), nil, &workspaces)
	if len(workspaces) != 1 || workspaces[0].ID != ws.ID {
		t.Fatalf("workspaces %+v, want the one in scope", workspaces)
	}
	var made []api.Record
	bot.ok(http.MethodPost, url("tables", table.ID.String(), "records"),
		map[string]any{"records": []map[string]any{{"values": map[string]any{primary(ada, table).ID.String(): "From a script"}}}}, &made)
	if len(made) != 1 {
		t.Fatalf("created %d records, want 1", len(made))
	}
	ada.ok(http.MethodGet, url("tokens"), nil, &tokens)
	if tokens[0].LastUsedAt == nil {
		t.Error("the token's last use is not recorded")
	}

	// A token is never a session: not in the cookie, and not for what only
	// the web app does.
	jar := s.browser()
	cookieReq := jar.sendWith(http.MethodGet, url("workspaces"), nil, http.Header{"Cookie": {cookieName + "=" + created.Secret}})
	cookieReq.refused(http.StatusUnauthorized, "Sign in")
	for _, call := range []struct{ method, path string }{
		{http.MethodGet, url("tokens")},
		{http.MethodPost, url("tokens")},
		{http.MethodDelete, url("tokens", created.Token.ID.String())},
		{http.MethodPost, url("auth", "sign-out")},
		{http.MethodPost, url("workspaces")},
	} {
		var body any
		switch {
		case call.path == url("tokens") && call.method == http.MethodPost:
			body = api.APITokenCreate{Name: "More", ExpiresInDays: 1, Scopes: []api.TokenScope{{WorkspaceID: ws.ID, Access: "write"}}}
		case call.path == url("workspaces"):
			body = map[string]string{"name": "Elsewhere"}
		}
		bot.send(call.method, call.path, body).refused(http.StatusForbidden, "API tokens cannot")
	}

	// A cross-site browser request stays refused, whatever it carries.
	ada.sendWith(http.MethodPost, url("tables", table.ID.String(), "records"),
		map[string]any{"records": []map[string]any{{"values": map[string]any{}}}},
		http.Header{"Origin": {"https://evil.example"}, "Sec-Fetch-Site": {"cross-site"}, "Authorization": {"Bearer " + created.Secret}}).
		refused(http.StatusForbidden, "Cross-origin")
}

func TestTokenScopesIntersectTheRoleMatrix(t *testing.T) {
	f := newRoleFixture(t)
	other := createWorkspace(f.ada, "Elsewhere")

	for _, role := range authz.Roles {
		member := f.members[role]
		read := f.s.withToken(createToken(member, "read", authz.AccessRead, f.ws.ID).Secret)
		write := f.s.withToken(createToken(member, "write", authz.AccessWrite, f.ws.ID).Secret)
		for _, rc := range roleCases {
			// A write token may do exactly what the role may.
			r := rc.do(f, write)
			if rc.action == authz.ActionSecurityManage {
				// Security settings are for a session only.
				if r.status != http.StatusForbidden {
					t.Errorf("%s as %s with a write token: status %d, want 403: %s", rc.op, role, r.status, r.body)
				}
			} else if authz.Can(role, rc.action) {
				if r.status < 200 || r.status > 299 {
					t.Errorf("%s as %s with a write token: status %d: %s", rc.op, role, r.status, r.body)
				}
			} else if r.status != http.StatusForbidden {
				t.Errorf("%s as %s with a write token: status %d, want 403: %s", rc.op, role, r.status, r.body)
			}

			// A read token may do only what changes nothing, and only as far
			// as the role allows.
			r = rc.do(f, read)
			if authz.Can(role, rc.action) && authz.ReadOnly(rc.action) {
				if r.status < 200 || r.status > 299 {
					t.Errorf("%s as %s with a read token: status %d: %s", rc.op, role, r.status, r.body)
				}
			} else if r.status != http.StatusForbidden {
				t.Errorf("%s as %s with a read token: status %d, want 403: %s", rc.op, role, r.status, r.body)
			}
		}
	}

	// A token for another workspace does not see this one at all.
	elsewhere := f.s.withToken(createToken(f.ada, "elsewhere", authz.AccessWrite, other.ID).Secret)
	for _, rc := range roleCases {
		if rc.action == authz.ActionSecurityManage {
			continue
		}
		if r := rc.do(f, elsewhere); r.status != http.StatusNotFound {
			t.Errorf("%s with a token for another workspace: status %d, want 404: %s", rc.op, r.status, r.body)
		}
	}
	var workspaces []api.WorkspaceInfo
	elsewhere.ok(http.MethodGet, url("workspaces"), nil, &workspaces)
	if len(workspaces) != 1 || workspaces[0].ID != other.ID {
		t.Fatalf("workspaces %+v, want only the one in scope", workspaces)
	}

	// The capabilities a token client is shown are those of the scope.
	reader := f.s.withToken(createToken(f.ada, "reader", authz.AccessRead, f.ws.ID).Secret)
	var info api.WorkspaceInfo
	reader.ok(http.MethodGet, url("workspaces", f.ws.ID.String()), nil, &info)
	for _, c := range info.Capabilities {
		if !authz.ReadOnly(authz.Action(c)) {
			t.Errorf("a read token is offered %s", c)
		}
	}
}

func TestRoleChangesReachTokensAtOnce(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Projects")
	table := createTable(ada, base.ID, "Tasks")
	main := primary(ada, table)
	editor := s.member(ws.ID, "editor@example.org", "Edda", authz.RoleEditor)
	editorID := userID(s, "editor@example.org")
	bot := s.withToken(createToken(editor, "sync", authz.AccessWrite, ws.ID).Secret)

	add := func() response {
		return bot.send(http.MethodPost, url("tables", table.ID.String(), "records"),
			map[string]any{"records": []map[string]any{{"values": map[string]any{main.ID.String(): "x"}}}})
	}
	add().wantStatus(http.StatusCreated)

	ada.ok(http.MethodPatch, url("workspaces", ws.ID.String(), "members", editorID.String()), map[string]string{"role": "viewer"}, nil)
	add().refused(http.StatusForbidden, "role")
	bot.ok(http.MethodGet, url("tables", table.ID.String()), nil, nil)

	ada.send(http.MethodDelete, url("workspaces", ws.ID.String(), "members", editorID.String()), nil).wantStatus(http.StatusNoContent)
	// Removing the member revokes their tokens for the workspace.
	bot.send(http.MethodGet, url("tables", table.ID.String()), nil).wantStatus(http.StatusUnauthorized)
}

func TestRevokedTokenStopsWorking(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	created := createToken(ada, "laptop", authz.AccessRead, ws.ID)
	bot := s.withToken(created.Secret)
	bot.ok(http.MethodGet, url("workspaces"), nil, nil)

	// Nobody else can revoke it.
	stranger := s.stranger("stranger@example.org", "Stranger")
	stranger.send(http.MethodDelete, url("tokens", created.Token.ID.String()), nil).refused(http.StatusNotFound, "token")
	bot.ok(http.MethodGet, url("workspaces"), nil, nil)

	ada.send(http.MethodDelete, url("tokens", created.Token.ID.String()), nil).wantStatus(http.StatusNoContent)
	bot.send(http.MethodGet, url("workspaces"), nil).refused(http.StatusUnauthorized, "Sign in")
	// Revoking twice is harmless and audited once.
	ada.send(http.MethodDelete, url("tokens", created.Token.ID.String()), nil).wantStatus(http.StatusNoContent)
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'api_token.revoke' AND object_id = $1`, created.Token.ID.String()); n != 1 {
		t.Fatalf("%d revocation events, want 1", n)
	}
	var tokens []api.APIToken
	ada.ok(http.MethodGet, url("tokens"), nil, &tokens)
	if len(tokens) != 1 || tokens[0].RevokedAt == nil {
		t.Fatalf("tokens %+v, want the revoked one marked", tokens)
	}

	// Signing out of the web app leaves tokens working, and a token never
	// keeps a session alive.
	other := s.withToken(createToken(ada, "server", authz.AccessRead, ws.ID).Secret)
	ada.send(http.MethodPost, url("auth", "sign-out"), nil).wantStatus(http.StatusNoContent)
	other.ok(http.MethodGet, url("workspaces"), nil, nil)
}

func TestExpiredTokenStopsWorking(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	created := createToken(ada, "short", authz.AccessRead, ws.ID)
	var expires time.Time
	if err := s.pool.QueryRow(context.Background(), `SELECT absolute_expires_at FROM deskdb.sessions WHERE id = $1`, created.Token.ID).Scan(&expires); err != nil {
		t.Fatal(err)
	}
	if d := time.Until(expires); d < 29*24*time.Hour || d > 31*24*time.Hour {
		t.Fatalf("a 30-day token expires in %v", d)
	}
	bot := s.withToken(created.Secret)
	bot.ok(http.MethodGet, url("workspaces"), nil, nil)
	if _, err := s.pool.Exec(context.Background(), `
		UPDATE deskdb.sessions SET absolute_expires_at = now() - interval '1 second', idle_expires_at = now() - interval '1 second'
		WHERE id = $1`, created.Token.ID); err != nil {
		t.Fatal(err)
	}
	bot.send(http.MethodGet, url("workspaces"), nil).refused(http.StatusUnauthorized, "Sign in")

	// A disabled owner's tokens stop as well.
	fresh := s.withToken(createToken(ada, "fresh", authz.AccessRead, ws.ID).Secret)
	fresh.ok(http.MethodGet, url("workspaces"), nil, nil)
	if _, err := s.pool.Exec(context.Background(), `UPDATE deskdb.users SET disabled_at = now() WHERE email = $1`, adminEmail); err != nil {
		t.Fatal(err)
	}
	fresh.send(http.MethodGet, url("workspaces"), nil).refused(http.StatusUnauthorized, "Sign in")
}

func TestTokenScopesNeedMembership(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	stranger := s.stranger("stranger@example.org", "Stranger")

	body := func(name string, days int, scopes ...api.TokenScope) api.APITokenCreate {
		return api.APITokenCreate{Name: name, ExpiresInDays: days, Scopes: scopes}
	}
	scope := func(id uuid.UUID, access string) api.TokenScope {
		return api.TokenScope{WorkspaceID: id, Access: access}
	}
	stranger.send(http.MethodPost, url("tokens"), body("peek", 1, scope(ws.ID, "read"))).refused(http.StatusNotFound, "workspace")
	ada.send(http.MethodPost, url("tokens"), body("x", 1, scope(uuid.New(), "read"))).refused(http.StatusNotFound, "workspace")
	ada.send(http.MethodPost, url("tokens"), body("x", 1, scope(ws.ID, "admin"))).wantStatus(http.StatusUnprocessableEntity)
	ada.send(http.MethodPost, url("tokens"), body("x", 1)).wantStatus(http.StatusUnprocessableEntity)
	ada.send(http.MethodPost, url("tokens"), body("x", 0, scope(ws.ID, "read"))).wantStatus(http.StatusUnprocessableEntity)
	ada.send(http.MethodPost, url("tokens"), body("x", 367, scope(ws.ID, "read"))).wantStatus(http.StatusUnprocessableEntity)
	ada.send(http.MethodPost, url("tokens"), body("x", 1, scope(ws.ID, "read"), scope(ws.ID, "write"))).refused(http.StatusUnprocessableEntity, "once")
	if n := s.count(`SELECT count(*) FROM deskdb.sessions WHERE kind = 'token'`); n != 0 {
		t.Fatalf("%d tokens made from refused requests", n)
	}
}

func TestRateLimitsPerTokenAndUser(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.Limits.TokenRequestsPerMinute = 6 // a burst of one
		cfg.Limits.UserRequestsPerMinute = 600
	})
	ada, ws := s.admin()
	bot := s.withToken(createToken(ada, "busy", authz.AccessRead, ws.ID).Secret)

	first := bot.send(http.MethodGet, url("workspaces"), nil)
	first.wantStatus(http.StatusOK)
	if p := first.header.Get("RateLimit-Policy"); !strings.Contains(p, `"user";q=600;w=60`) || !strings.Contains(p, `"token";q=6;w=60`) {
		t.Errorf("RateLimit-Policy %q", p)
	}
	if l := first.header.Get("RateLimit"); !strings.HasPrefix(l, `"token";r=0;t=`) {
		t.Errorf("RateLimit %q, want the token's policy with nothing left", l)
	}

	second := bot.send(http.MethodGet, url("workspaces"), nil)
	second.refused(http.StatusTooManyRequests, "this API token")
	if second.header.Get("Retry-After") == "" {
		t.Error("a refused request does not say when to retry")
	}

	// The token's limit is its own: the web app keeps working.
	r := ada.send(http.MethodGet, url("workspaces"), nil)
	r.wantStatus(http.StatusOK)
	if l := r.header.Get("RateLimit"); !strings.HasPrefix(l, `"user";r=`) {
		t.Errorf("RateLimit %q, want the user's policy", l)
	}
}

func TestRateLimitPerUserCoversEveryToken(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.Limits.UserRequestsPerMinute = 6 // a burst of one
	})
	ada, ws := s.admin()
	// Each token creation is a request of the user as well, so the user's
	// burst is spent by the time both tokens exist.
	created := createTokenDirect(s, ada, ws.ID)
	bot := s.withToken(created)
	bot.send(http.MethodGet, url("workspaces"), nil).refused(http.StatusTooManyRequests, "your account")
}

// createTokenDirect makes a token without spending a request of the user.
func createTokenDirect(s *server, c *client, workspaceID uuid.UUID) string {
	s.t.Helper()
	actor := s.actorOf(adminEmail)
	created, err := s.app.Auth.CreateToken(context.Background(), actor, api.APITokenCreate{
		Name: "direct", ExpiresInDays: 1, Scopes: []api.TokenScope{{WorkspaceID: workspaceID, Access: "read"}},
	})
	if err != nil {
		s.t.Fatal(err)
	}
	// Spend the user's single request.
	c.send(http.MethodGet, url("workspaces"), nil)
	return created.Secret
}

// actorOf is the actor of an account, as a session would carry it.
func (s *server) actorOf(email string) auth.Actor {
	s.t.Helper()
	var a auth.Actor
	if err := s.pool.QueryRow(context.Background(), `SELECT id, email, name, is_admin FROM deskdb.users WHERE email = $1`, email).
		Scan(&a.UserID, &a.Email, &a.Name, &a.IsAdmin); err != nil {
		s.t.Fatal(err)
	}
	// As if the person had just signed in.
	a.AuthenticatedAt = time.Now()
	return a
}

// createWorkspace makes another workspace owned by c.
func createWorkspace(c *client, name string) api.WorkspaceInfo {
	c.t.Helper()
	var w api.WorkspaceInfo
	c.ok(http.MethodPost, url("workspaces"), map[string]string{"name": name}, &w)
	return w
}
