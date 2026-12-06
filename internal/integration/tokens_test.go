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
	"github.com/Delogon/deskdb/internal/db"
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

// tokenAccess is the shorthand most tests use for a token: read, or every
// capability a script over REST may hold.
type tokenAccess string

const (
	accessRead  tokenAccess = "read"
	accessWrite tokenAccess = "write"
)

// capabilities of the shorthand. write is everything except personal.
func (a tokenAccess) capabilities() []string {
	if a == accessRead {
		return []string{"read"}
	}
	return []string{"read", "records", "schema", "delete", "manage"}
}

// createToken makes a token for c with one all-bases grant per workspace.
func createToken(c *client, name string, access tokenAccess, workspaces ...uuid.UUID) api.APITokenCreated {
	c.t.Helper()
	grants := make([]api.TokenGrant, len(workspaces))
	for i, id := range workspaces {
		grants[i] = api.TokenGrant{WorkspaceID: id, Capabilities: access.capabilities()}
	}
	return createGrantToken(c, name, grants...)
}

// createGrantToken makes a token for c with the given grants.
func createGrantToken(c *client, name string, grants ...api.TokenGrant) api.APITokenCreated {
	c.t.Helper()
	var created api.APITokenCreated
	r := c.send(http.MethodPost, url("tokens"), api.APITokenCreate{Name: name, ExpiresInDays: 30, Grants: grants})
	r.wantStatus(http.StatusCreated)
	r.into(&created)
	return created
}

func TestTokenAuthenticatesAPIRequestsOnly(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Projects")
	table := createTable(ada, base.ID, "Tasks")

	created := createToken(ada, "Nightly sync", accessWrite, ws.ID)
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
	if n := s.count(`SELECT count(*) FROM deskdb.api_tokens WHERE hash = convert_to($1, 'UTF8') OR name = $1`, created.Secret); n != 0 {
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
			body = api.APITokenCreate{Name: "More", ExpiresInDays: 1, Grants: []api.TokenGrant{{WorkspaceID: ws.ID, Capabilities: []string{"read", "manage"}}}}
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

func TestRoleChangesReachTokensAtOnce(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Projects")
	table := createTable(ada, base.ID, "Tasks")
	main := primary(ada, table)
	editor := s.member(ws.ID, "editor@example.org", "Edda", authz.RoleEditor)
	editorID := userID(s, "editor@example.org")
	bot := s.withToken(createToken(editor, "sync", accessWrite, ws.ID).Secret)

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
	created := createToken(ada, "laptop", accessRead, ws.ID)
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
	other := s.withToken(createToken(ada, "server", accessRead, ws.ID).Secret)
	ada.send(http.MethodPost, url("auth", "sign-out"), nil).wantStatus(http.StatusNoContent)
	other.ok(http.MethodGet, url("workspaces"), nil, nil)
}

func TestExpiredTokenStopsWorking(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	created := createToken(ada, "short", accessRead, ws.ID)
	var expires time.Time
	if err := s.pool.QueryRow(context.Background(), `SELECT expires_at FROM deskdb.api_tokens WHERE id = $1`, created.Token.ID).Scan(&expires); err != nil {
		t.Fatal(err)
	}
	if d := time.Until(expires); d < 29*24*time.Hour || d > 31*24*time.Hour {
		t.Fatalf("a 30-day token expires in %v", d)
	}
	bot := s.withToken(created.Secret)
	bot.ok(http.MethodGet, url("workspaces"), nil, nil)
	if _, err := s.pool.Exec(context.Background(), `
		UPDATE deskdb.api_tokens SET expires_at = now() - interval '1 second'
		WHERE id = $1`, created.Token.ID); err != nil {
		t.Fatal(err)
	}
	bot.send(http.MethodGet, url("workspaces"), nil).refused(http.StatusUnauthorized, "Sign in")

	// A disabled owner's tokens stop as well.
	fresh := s.withToken(createToken(ada, "fresh", accessRead, ws.ID).Secret)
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

	body := func(name string, days int, grants ...api.TokenGrant) api.APITokenCreate {
		return api.APITokenCreate{Name: name, ExpiresInDays: days, Grants: grants}
	}
	scope := func(id uuid.UUID, access string) api.TokenGrant {
		if access == "write" {
			return api.TokenGrant{WorkspaceID: id, Capabilities: []string{"read", "records"}}
		}
		if access == "admin" {
			return api.TokenGrant{WorkspaceID: id, Capabilities: []string{"read", "root"}}
		}
		return api.TokenGrant{WorkspaceID: id, Capabilities: []string{"read"}}
	}
	stranger.send(http.MethodPost, url("tokens"), body("peek", 1, scope(ws.ID, "read"))).refused(http.StatusNotFound, "workspace")
	ada.send(http.MethodPost, url("tokens"), body("x", 1, scope(uuid.New(), "read"))).refused(http.StatusNotFound, "workspace")
	ada.send(http.MethodPost, url("tokens"), body("x", 1, scope(ws.ID, "admin"))).wantStatus(http.StatusUnprocessableEntity)
	ada.send(http.MethodPost, url("tokens"), body("x", 1)).wantStatus(http.StatusUnprocessableEntity)
	ada.send(http.MethodPost, url("tokens"), body("x", 0, scope(ws.ID, "read"))).wantStatus(http.StatusUnprocessableEntity)
	ada.send(http.MethodPost, url("tokens"), body("x", 367, scope(ws.ID, "read"))).wantStatus(http.StatusUnprocessableEntity)
	ada.send(http.MethodPost, url("tokens"), body("x", 1, scope(ws.ID, "read"), scope(ws.ID, "write"))).refused(http.StatusUnprocessableEntity, "once")
	if n := s.count(`SELECT count(*) FROM deskdb.api_tokens`); n != 0 {
		t.Fatalf("%d tokens made from refused requests", n)
	}
}

func TestRateLimitsPerTokenAndUser(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.Limits.TokenRequestsPerMinute = 6 // a burst of one
		cfg.Limits.UserRequestsPerMinute = 600
	})
	ada, ws := s.admin()
	bot := s.withToken(createToken(ada, "busy", accessRead, ws.ID).Secret)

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
		Name: "direct", ExpiresInDays: 1, Grants: []api.TokenGrant{{WorkspaceID: workspaceID, Capabilities: []string{"read"}}},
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

// TestTokensOfTheOldModelAreGoneAfterTheMigration: tokens made with the
// workspace-wide scopes are deleted by migration 0060 (no compatibility before
// v0.1), while sessions and the rest of the data stay.
func TestTokensOfTheOldModelAreGoneAfterTheMigration(t *testing.T) {
	pool := restoreTarget(t, "tokmig")
	ctx := context.Background()
	all, err := db.LoadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := all.UpTo(59).Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	user, workspace := uuid.New(), uuid.New()
	for _, q := range []string{
		`INSERT INTO deskdb.users (id, email, name) VALUES ('` + user.String() + `', 'old@example.org', 'Old')`,
		`INSERT INTO deskdb.workspaces (id, name) VALUES ('` + workspace.String() + `', 'Kept')`,
		`INSERT INTO deskdb.sessions (user_id, token_hash, idle_expires_at, absolute_expires_at)
		 VALUES ('` + user.String() + `', 'session-hash', now() + interval '1 day', now() + interval '1 day')`,
		`INSERT INTO deskdb.sessions (user_id, token_hash, kind, name, scopes, hint, idle_expires_at, absolute_expires_at)
		 VALUES ('` + user.String() + `', 'token-hash', 'token', 'old', '[{"workspaceId":"` + workspace.String() + `","access":"write"}]', 'abcd',
		         now() + interval '1 day', now() + interval '1 day')`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := all.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	var sessions, tokens, workspaces int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM deskdb.sessions), (SELECT count(*) FROM deskdb.api_tokens),
		(SELECT count(*) FROM deskdb.workspaces WHERE id = $1)`, workspace).Scan(&sessions, &tokens, &workspaces); err != nil {
		t.Fatal(err)
	}
	if sessions != 1 || tokens != 0 || workspaces != 1 {
		t.Fatalf("after the migration: %d sessions, %d tokens, %d workspaces; want 1, 0, 1", sessions, tokens, workspaces)
	}
	var columns int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema = 'deskdb' AND table_name = 'sessions' AND column_name IN ('kind', 'name', 'scopes', 'hint', 'last_used_at')`).Scan(&columns); err != nil || columns != 0 {
		t.Fatalf("token columns left on sessions: %d %v", columns, err)
	}
}
