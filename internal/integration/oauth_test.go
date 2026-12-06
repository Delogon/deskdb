package integration

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/mcp"
	"github.com/Delogon/deskdb/internal/oauth"
)

// M6-A13: the OAuth 2.1 authorization server, through HTTP against a real
// server. The instance's public origin is https://db.example.test; the test
// server itself is plain HTTP on a loopback address, so every endpoint is
// called at its real path on that server.

const oauthOrigin = "https://db.example.test"

func init() {
	off := func(method, path string) nonAPIRoute {
		return nonAPIRoute{
			note: "OAuth (M6-A13): 404 for everyone while oauth.enabled is off (the default); oauth_test.go covers it switched on",
			do:   func(_ *roleFixture, c *client) response { return c.send(method, path, nil) },
			want: map[string]int{"*": http.StatusNotFound},
		}
	}
	nonAPIRoutes[oauth.PathAuthorize] = off(http.MethodGet, oauth.PathAuthorize)
	nonAPIRoutes[oauth.PathToken] = off(http.MethodPost, oauth.PathToken)
	nonAPIRoutes[oauth.PathRegister] = off(http.MethodPost, oauth.PathRegister)
	nonAPIRoutes[oauth.PathRevoke] = off(http.MethodPost, oauth.PathRevoke)
	nonAPIRoutes[oauth.PathASMetadata] = off(http.MethodGet, oauth.PathASMetadata)
	nonAPIRoutes[oauth.PathPRMetadata] = off(http.MethodGet, oauth.PathPRMetadata)
	nonAPIRoutes[oauth.PathPRMetadataMCP] = off(http.MethodGet, oauth.PathPRMetadataMCP)
	auditedElsewhere[audit.OAuthClientRegister] = "TestOAuthFullFlowWithAMetadataDocumentClient"
	auditedElsewhere[audit.OAuthConnectionApprove] = "TestOAuthFullFlowWithAMetadataDocumentClient"
	auditedElsewhere[audit.OAuthConnectionRefresh] = "TestOAuthFullFlowWithAMetadataDocumentClient"
	auditedElsewhere[audit.OAuthConnectionRevoke] = "TestOAuthFullFlowWithAMetadataDocumentClient"
	auditedElsewhere[audit.OAuthConnectionDeny] = "TestOAuthApproveRules"
	auditedElsewhere[audit.OAuthReplayDetected] = "TestOAuthRefreshReplayEndsTheConnection"
	auditedElsewhere[audit.OAuthClientBlock] = "TestOAuthAdminRemovesAndBlocksAClient"
}

// oauthFixture is an instance with MCP and OAuth on, a client metadata
// document server, and Ada signed in.
type oauthFixture struct {
	t        *testing.T
	s        *server
	ada      *client
	ws       api.WorkspaceInfo
	docs     *httptest.Server
	clientID string
	redirect string
	// raw is an HTTP client that follows no redirect, as an app's server.
	raw *http.Client
}

func newOAuth(t *testing.T) *oauthFixture {
	t.Helper()
	s := startConfigured(t, func(c *kernel.Config) { c.PublicOrigin = oauthOrigin })
	// testutil.Reset empties the tables that hang off users; clients do not.
	emptyOAuthClients(t, s)
	t.Cleanup(func() { emptyOAuthClients(t, s) })
	ada, ws := s.admin()
	f := &oauthFixture{t: t, s: s, ada: ada, ws: ws, redirect: "https://app.example.com/callback",
		raw: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Timeout: 20 * time.Second}}
	f.docs = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		self := "https://" + r.Host + r.URL.Path
		name := "Test App"
		if r.URL.Path == "/spoof.json" {
			name = "DeskDB\u202e Admin\u200b"
		}
		if r.URL.Path == "/other.json" {
			self = "https://" + r.Host + "/client.json" // names another document
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"client_id": self, "client_name": name, "client_uri": "https://app.example.com",
			"logo_uri":      "https://tracker.example/pixel.png",
			"redirect_uris": []string{f.redirect, "http://localhost/callback"},
			"grant_types":   []string{"authorization_code", "refresh_token"}, "token_endpoint_auth_method": "none",
		})
	}))
	t.Cleanup(f.docs.Close)
	f.clientID = f.docs.URL + "/client.json"
	s.app.OAuth.SetFetch(f.docs.Client())
	enableMCP(ada)
	updateAdminSettings(ada, map[string]any{oauth.KeyEnabled: true}).wantStatus(http.StatusOK)
	return f
}

func emptyOAuthClients(t *testing.T, s *server) {
	t.Helper()
	if _, err := s.pool.Exec(context.Background(), `DELETE FROM deskdb.oauth_clients`); err != nil {
		t.Fatal(err)
	}
}

func pkcePair() (verifier, challenge string) {
	verifier = base64.RawURLEncoding.EncodeToString([]byte(uuid.NewString() + uuid.NewString()))
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

// get sends a GET as the app's browser would, without following a redirect.
func (f *oauthFixture) get(path string) response {
	f.t.Helper()
	resp, err := f.raw.Get(f.s.url + path)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return response{t: f.t, status: resp.StatusCode, header: resp.Header, body: body}
}

// form posts a form as an app's server would: no Origin, no cookie.
func (f *oauthFixture) form(path string, values neturl.Values) (int, map[string]any) {
	f.t.Helper()
	resp, err := f.raw.Post(f.s.url+path, "application/x-www-form-urlencoded", strings.NewReader(values.Encode()))
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode == http.StatusOK && path == oauth.PathToken && resp.Header.Get("Cache-Control") != "no-store" {
		f.t.Fatalf("a token answer without Cache-Control: no-store")
	}
	return resp.StatusCode, out
}

type authorizeParams struct {
	clientID, redirect, challenge, state, scope, resource string
}

func (f *oauthFixture) authorizeURL(p authorizeParams) string {
	q := neturl.Values{"response_type": {"code"}, "client_id": {p.clientID}, "redirect_uri": {p.redirect},
		"code_challenge": {p.challenge}, "code_challenge_method": {"S256"}, "state": {p.state}, "resource": {p.resource}}
	if p.scope != "" {
		q.Set("scope", p.scope)
	}
	return oauth.PathAuthorize + "?" + q.Encode()
}

// authorize starts a flow in Ada's browser and returns the consent request id.
func (f *oauthFixture) authorize(clientID, redirect, challenge, scope string) string {
	f.t.Helper()
	return f.authorizeIn(f.ada, clientID, redirect, challenge, scope)
}

// authorizeIn starts a flow in c's browser: the cookie that binds the
// request to the browser goes into c's cookie jar. The test server is plain
// HTTP, so the cookie is stored without its Secure flag.
func (f *oauthFixture) authorizeIn(c *client, clientID, redirect, challenge, scope string) string {
	f.t.Helper()
	base, _ := neturl.Parse(f.s.url)
	req, err := http.NewRequest(http.MethodGet, f.s.url+f.authorizeURL(authorizeParams{clientID, redirect, challenge, "st-1", scope, oauthOrigin + "/mcp"}), nil)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, k := range c.http.Jar.Cookies(base) {
		req.AddCookie(k)
	}
	resp, err := f.raw.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	r := response{t: f.t, status: resp.StatusCode, header: resp.Header, body: body}
	for _, k := range resp.Cookies() {
		if k.Name == oauth.BrowserCookie {
			if !k.HttpOnly || !k.Secure || k.SameSite != http.SameSiteLaxMode || k.Path != "/" || k.MaxAge != 600 {
				f.t.Fatalf("browser cookie %+v", k)
			}
			c.http.Jar.SetCookies(base, []*http.Cookie{{Name: k.Name, Value: k.Value, Path: "/"}})
		}
	}
	if r.status != http.StatusFound {
		f.t.Fatalf("authorize: %d %s", r.status, r.body)
	}
	loc, _ := neturl.Parse(r.header.Get("Location"))
	if loc.Path != oauth.PathConsent || loc.Host != "" {
		f.t.Fatalf("authorize went to %s", loc)
	}
	return loc.Query().Get("request")
}

func readGrants(ws uuid.UUID, caps ...string) []api.TokenGrant {
	return []api.TokenGrant{{WorkspaceID: ws, Capabilities: append([]string{"read"}, caps...)}}
}

// approve approves as c and returns the code, checking state and iss.
func (f *oauthFixture) approve(c *client, request string, grants []api.TokenGrant) string {
	f.t.Helper()
	var d oauth.Decision
	c.ok(http.MethodPost, url("oauth", "requests", request, "approve"), oauth.ApproveBody{Grants: grants, ExpiresInDays: 30}, &d)
	to, _ := neturl.Parse(d.RedirectTo)
	if !strings.HasPrefix(d.RedirectTo, f.redirect) && to.Hostname() != "localhost" {
		f.t.Fatalf("redirectTo %s", d.RedirectTo)
	}
	if to.Query().Get("iss") != oauthOrigin || to.Query().Get("state") != "st-1" {
		f.t.Fatalf("redirectTo without iss or state: %s", d.RedirectTo)
	}
	return to.Query().Get("code")
}

func (f *oauthFixture) exchange(clientID, code, verifier, redirect string) (int, map[string]any) {
	return f.form(oauth.PathToken, neturl.Values{"grant_type": {"authorization_code"}, "code": {code},
		"code_verifier": {verifier}, "client_id": {clientID}, "redirect_uri": {redirect}, "resource": {oauthOrigin + "/mcp"}})
}

func (f *oauthFixture) refresh(clientID, token string) (int, map[string]any) {
	return f.form(oauth.PathToken, neturl.Values{"grant_type": {"refresh_token"}, "refresh_token": {token},
		"client_id": {clientID}, "resource": {oauthOrigin + "/mcp"}})
}

// connect runs the whole flow for c and returns the token answer.
func (f *oauthFixture) connect(c *client, caps ...string) map[string]any {
	f.t.Helper()
	verifier, challenge := pkcePair()
	request := f.authorizeIn(c, f.clientID, f.redirect, challenge, "")
	code := f.approve(c, request, readGrants(f.ws.ID, caps...))
	status, tok := f.exchange(f.clientID, code, verifier, f.redirect)
	if status != http.StatusOK {
		f.t.Fatalf("exchange: %d %v", status, tok)
	}
	return tok
}

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }

func (f *oauthFixture) mcpWorks(token string) bool {
	f.t.Helper()
	r := mcpClient{t: f.t, s: f.s, token: token}.rawPost("tools/list", nil, nil)
	return r.status == http.StatusOK
}

func (f *oauthFixture) auditCount(action audit.Action) int {
	return f.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = $1`, string(action))
}

func wantOAuthError(t *testing.T, status int, body map[string]any, wantStatus int, code string) {
	t.Helper()
	if status != wantStatus || body["error"] != code {
		t.Fatalf("status %d %v, want %d %s", status, body, wantStatus, code)
	}
}

// ----------------------------------------------------------------- tests

func TestOAuthNeedsAnHTTPSOrigin(t *testing.T) {
	s := start(t) // http://localhost:5173
	ada, _ := s.admin()
	enableMCP(ada)
	updateAdminSettings(ada, map[string]any{oauth.KeyEnabled: true}).refused(http.StatusUnprocessableEntity, "https")
}

func TestOAuthIsOffUntilAnAdminTurnsItOnWithHTTPSAndMCP(t *testing.T) {
	s := startConfigured(t, func(c *kernel.Config) { c.PublicOrigin = oauthOrigin })
	ada, ws := s.admin()
	updateAdminSettings(ada, map[string]any{oauth.KeyEnabled: true}).refused(http.StatusUnprocessableEntity, "MCP")
	enableMCP(ada)
	for _, p := range []string{oauth.PathASMetadata, oauth.PathPRMetadataMCP, oauth.PathAuthorize} {
		ada.send(http.MethodGet, p, nil).wantStatus(http.StatusNotFound)
	}
	// While off, a 401 from /mcp names no authorization server.
	r := mcpClient{t: t, s: s}.rawPost("tools/list", nil, nil)
	if r.status != http.StatusUnauthorized || r.header.Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("%d %q", r.status, r.header.Get("WWW-Authenticate"))
	}
	updateAdminSettings(ada, map[string]any{oauth.KeyEnabled: true}).wantStatus(http.StatusOK)
	r = mcpClient{t: t, s: s}.rawPost("tools/list", nil, nil)
	if got := r.header.Get("WWW-Authenticate"); got != `Bearer resource_metadata="`+oauthOrigin+`/.well-known/oauth-protected-resource/mcp"` {
		t.Fatalf("challenge %q", got)
	}
	_ = ws
}

func TestOAuthDiscoveryDocuments(t *testing.T) {
	f := newOAuth(t)
	var as map[string]any
	f.ada.ok(http.MethodGet, oauth.PathASMetadata, nil, &as)
	if as["issuer"] != oauthOrigin || as["authorization_endpoint"] != oauthOrigin+"/oauth/authorize" ||
		as["token_endpoint"] != oauthOrigin+"/oauth/token" || as["registration_endpoint"] != oauthOrigin+"/oauth/register" ||
		as["client_id_metadata_document_supported"] != true || as["authorization_response_iss_parameter_supported"] != true {
		t.Fatalf("%v", as)
	}
	for _, p := range []string{oauth.PathPRMetadata, oauth.PathPRMetadataMCP} {
		var pr map[string]any
		r := f.ada.ok(http.MethodGet, p, nil, &pr)
		if pr["resource"] != oauthOrigin+"/mcp" || pr["authorization_servers"].([]any)[0] != oauthOrigin ||
			r.header.Get("Access-Control-Allow-Origin") != "*" {
			t.Fatalf("%s: %v", p, pr)
		}
	}
}

func TestOAuthFullFlowWithAMetadataDocumentClient(t *testing.T) {
	f := newOAuth(t)
	verifier, challenge := pkcePair()
	request := f.authorize(f.clientID, f.redirect, challenge, "read records offline_access")

	// The consent screen's view of the request.
	var req oauth.AuthorizationRequest
	f.ada.ok(http.MethodGet, url("oauth", "requests", request), nil, &req)
	if req.Client.Name != "Test App" || req.Client.RedirectHost != "app.example.com" || req.Client.Registration != "metadata" ||
		req.Client.MetadataURL != f.clientID || strings.Join(req.RequestedCapabilities, " ") != "read records" {
		t.Fatalf("%+v", req)
	}
	// A request is not a token's to see.
	pat := createToken(f.ada, "pat", accessRead, f.ws.ID).Secret
	f.s.withToken(pat).send(http.MethodGet, url("oauth", "requests", request), nil).wantStatus(http.StatusForbidden)

	code := f.approve(f.ada, request, readGrants(f.ws.ID, "records"))
	status, tok := f.exchange(f.clientID, code, verifier, f.redirect)
	if status != http.StatusOK || !strings.HasPrefix(str(tok, "access_token"), "dso_") ||
		!strings.HasPrefix(str(tok, "refresh_token"), "dsr_") || tok["token_type"] != "Bearer" ||
		tok["expires_in"].(float64) != 3600 || tok["scope"] != "read records" {
		t.Fatalf("%d %v", status, tok)
	}
	access := str(tok, "access_token")
	if !f.mcpWorks(access) {
		t.Fatal("the access token does not work on /mcp")
	}
	// The REST API refuses an OAuth token: it is for /mcp only.
	f.s.withToken(access).send(http.MethodGet, url("workspaces"), nil).wantStatus(http.StatusUnauthorized)
	// The token screen lists it as an oauth token of the app.
	var tokens []api.APIToken
	f.ada.ok(http.MethodGet, url("tokens"), nil, &tokens)
	var found bool
	for _, tk := range tokens {
		found = found || (tk.Kind == "oauth" && tk.ClientName == "Test App")
	}
	if !found {
		t.Fatalf("%+v", tokens)
	}

	// Refresh rotates both tokens and keeps the token id.
	status, next := f.refresh(f.clientID, str(tok, "refresh_token"))
	if status != http.StatusOK || str(next, "refresh_token") == str(tok, "refresh_token") || str(next, "access_token") == access {
		t.Fatalf("%d %v", status, next)
	}
	if f.mcpWorks(access) || !f.mcpWorks(str(next, "access_token")) {
		t.Fatal("the old access token works on, or the new one does not")
	}
	// A second refresh is not a "first refresh" event.
	status, third := f.refresh(f.clientID, str(next, "refresh_token"))
	if status != http.StatusOK {
		t.Fatalf("%d %v", status, third)
	}
	if n := f.auditCount(audit.OAuthConnectionRefresh); n != 1 {
		t.Fatalf("%d refresh events", n)
	}

	// The person's connected apps, and Disconnect.
	var list struct{ Connections []oauth.Connection }
	f.ada.ok(http.MethodGet, url("oauth", "connections"), nil, &list)
	if len(list.Connections) != 1 || list.Connections[0].Client.Name != "Test App" ||
		list.Connections[0].Grants[0].WorkspaceID != f.ws.ID {
		t.Fatalf("%+v", list)
	}
	grace := f.s.stranger("grace@example.org", "Grace")
	grace.send(http.MethodDelete, url("oauth", "connections", list.Connections[0].ID.String()), nil).wantStatus(http.StatusNotFound)
	f.ada.ok(http.MethodDelete, url("oauth", "connections", list.Connections[0].ID.String()), nil, nil)
	if f.mcpWorks(str(third, "access_token")) {
		t.Fatal("a disconnected app's token works")
	}
	status, body := f.refresh(f.clientID, str(third, "refresh_token"))
	wantOAuthError(t, status, body, http.StatusBadRequest, "invalid_grant")

	for _, a := range []audit.Action{audit.OAuthClientRegister, audit.OAuthConnectionApprove, audit.OAuthConnectionRevoke} {
		if f.auditCount(a) != 1 {
			t.Errorf("%s: %d events", a, f.auditCount(a))
		}
	}
	// What the audit log holds: no token, code or request id.
	var details string
	if err := f.s.pool.QueryRow(context.Background(),
		`SELECT coalesce(string_agg(details::text, ' '), '') FROM deskdb.audit_events WHERE action LIKE 'oauth.%'`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{access, str(tok, "refresh_token"), code, request, "dso_", "dsr_"} {
		if strings.Contains(details, secret) {
			t.Fatalf("the audit log holds a secret: %s", details)
		}
	}
}

func TestOAuthDynamicClientWithALoopbackRedirect(t *testing.T) {
	f := newOAuth(t)
	post := func(body string) (int, map[string]any) {
		resp, err := f.raw.Post(f.s.url+oauth.PathRegister, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		out := map[string]any{}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	status, reg := post(`{"client_name":"CLI","redirect_uris":["http://127.0.0.1/callback"],"grant_types":["authorization_code","refresh_token"]}`)
	if status != http.StatusCreated || reg["token_endpoint_auth_method"] != "none" || reg["client_secret"] != nil {
		t.Fatalf("%d %v", status, reg)
	}
	clientID := str(reg, "client_id")
	// Refused registrations.
	for _, bad := range []string{
		`{"client_name":"x","redirect_uris":["http://evil.example/cb"]}`,
		`{"client_name":"x","redirect_uris":["https://*.example/cb"]}`,
		`{"client_name":"x","redirect_uris":["https://a.example/cb"],"token_endpoint_auth_method":"client_secret_basic"}`,
		`{"client_name":"x","redirect_uris":["https://a.example/cb"],"grant_types":["implicit"]}`,
		`{"client_name":"x"}`,
		`{"client_name":"` + strings.Repeat("x", 20<<10) + `","redirect_uris":["https://a.example/cb"]}`,
	} {
		if status, _ := post(bad); status != http.StatusBadRequest && status != http.StatusRequestEntityTooLarge && status != http.StatusTooManyRequests {
			t.Errorf("%.80s: %d", bad, status)
		}
	}

	verifier, challenge := pkcePair()
	redirect := "http://127.0.0.1:43123/callback"
	request := f.authorize(clientID, redirect, challenge, "")
	var req oauth.AuthorizationRequest
	f.ada.ok(http.MethodGet, url("oauth", "requests", request), nil, &req)
	if req.Client.Registration != "dynamic" || req.Client.RedirectHost != "127.0.0.1:43123" || len(req.RequestedCapabilities) != 5 {
		t.Fatalf("%+v", req)
	}
	var d oauth.Decision
	f.ada.ok(http.MethodPost, url("oauth", "requests", request, "approve"), oauth.ApproveBody{Grants: readGrants(f.ws.ID), ExpiresInDays: 1}, &d)
	to, _ := neturl.Parse(d.RedirectTo)
	if to.Host != "127.0.0.1:43123" {
		t.Fatalf("%s", d.RedirectTo)
	}
	status, tok := f.exchange(clientID, to.Query().Get("code"), verifier, redirect)
	if status != http.StatusOK || !f.mcpWorks(str(tok, "access_token")) {
		t.Fatalf("%d %v", status, tok)
	}
}

func TestOAuthRegistrationIsRateLimited(t *testing.T) {
	f := newOAuth(t)
	body := `{"client_name":"x","redirect_uris":["https://a.example/cb"]}`
	limited := false
	for range 12 {
		resp, err := f.raw.Post(f.s.url+oauth.PathRegister, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		limited = limited || resp.StatusCode == http.StatusTooManyRequests
	}
	if !limited {
		t.Fatal("registration is not rate limited")
	}
}

func TestOAuthClientsAreCappedAndUnusedOnesExpire(t *testing.T) {
	register := func(f *oauthFixture, redirect string) int {
		t.Helper()
		body := `{"client_name":"x","redirect_uris":["` + redirect + `"]}`
		resp, err := f.raw.Post(f.s.url+oauth.PathRegister, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	// The cap: a kind that is full refuses a new client of that kind.
	f2 := newOAuth(t)
	if _, err := f2.s.pool.Exec(context.Background(), `
		INSERT INTO deskdb.oauth_clients (registration, client_id, name, redirect_uris)
		SELECT 'dynamic', 'flood' || g, 'x', ARRAY['https://a.example/cb'] FROM generate_series(1, 500) g`); err != nil {
		t.Fatal(err)
	}
	if status := register(f2, "https://a.example/cb"); status != http.StatusServiceUnavailable {
		t.Fatalf("status %d", status)
	}
	// A flood of registrations leaves metadata clients working.
	_, challenge := pkcePair()
	f2.authorize(f2.clientID, f2.redirect, challenge, "")
	// Blocked clients do not count.
	if _, err := f2.s.pool.Exec(context.Background(), `UPDATE deskdb.oauth_clients SET blocked_at = now() WHERE client_id LIKE 'flood%'`); err != nil {
		t.Fatal(err)
	}
	// (Another redirect URI: the blocked ones' own is refused, see OA6.)
	if status := register(f2, "https://b.example/cb"); status != http.StatusCreated {
		t.Fatalf("status %d with only blocked clients", status)
	}
	if _, err := f2.s.pool.Exec(context.Background(), `DELETE FROM deskdb.oauth_clients WHERE blocked_at IS NOT NULL`); err != nil {
		t.Fatal(err)
	}

	// A client that never connected goes after an hour; one that connected
	// stays for a day after its last use.
	if _, err := f2.s.pool.Exec(context.Background(), `
		DELETE FROM deskdb.oauth_requests;
		INSERT INTO deskdb.oauth_clients (registration, client_id, name, redirect_uris, created_at, last_used_at) VALUES
			('dynamic', 'connected-recently', 'x', ARRAY['https://a.example/cb'], now() - interval '3 days', now() - interval '2 hours'),
			('dynamic', 'connected-long-ago', 'x', ARRAY['https://a.example/cb'], now() - interval '3 days', now() - interval '25 hours'),
			('dynamic', 'new', 'x', ARRAY['https://a.example/cb'], now() - interval '10 minutes', NULL);
		UPDATE deskdb.oauth_clients SET created_at = now() - interval '61 minutes'
		 WHERE client_id NOT IN ('connected-recently', 'connected-long-ago', 'new')`); err != nil {
		t.Fatal(err)
	}
	if err := f2.s.app.OAuth.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	var left []string
	rows, err := f2.s.pool.Query(context.Background(), `SELECT client_id FROM deskdb.oauth_clients ORDER BY client_id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		left = append(left, id)
	}
	if strings.Join(left, " ") != "connected-recently new" {
		t.Fatalf("left after the sweep: %v", left)
	}
}

// OA3: the sweep must not take a client that is reconnecting. Refreshes
// keep a client in use, and a code not yet exchanged keeps it too.
func TestOAuthDisconnectThenReconnectSurvivesTheSweep(t *testing.T) {
	f := newOAuth(t)
	resp, err := f.raw.Post(f.s.url+oauth.PathRegister, "application/json",
		strings.NewReader(`{"client_name":"CLI","redirect_uris":["http://127.0.0.1/callback"]}`))
	if err != nil {
		t.Fatal(err)
	}
	reg := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&reg)
	_ = resp.Body.Close()
	clientID := str(reg, "client_id")
	redirect := "http://127.0.0.1:43123/callback"
	connectOnce := func() map[string]any {
		t.Helper()
		verifier, challenge := pkcePair()
		request := f.authorize(clientID, redirect, challenge, "")
		var d oauth.Decision
		f.ada.ok(http.MethodPost, url("oauth", "requests", request, "approve"), oauth.ApproveBody{Grants: readGrants(f.ws.ID), ExpiresInDays: 30}, &d)
		to, _ := neturl.Parse(d.RedirectTo)
		// The sweep runs between the approval and the exchange.
		if err := f.s.app.OAuth.Sweep(context.Background()); err != nil {
			t.Fatal(err)
		}
		status, tok := f.exchange(clientID, to.Query().Get("code"), verifier, redirect)
		if status != http.StatusOK {
			t.Fatalf("exchange: %d %v", status, tok)
		}
		return tok
	}
	backdate := func() {
		t.Helper()
		if _, err := f.s.pool.Exec(context.Background(), `UPDATE deskdb.oauth_clients
			SET created_at = now() - interval '3 days', last_used_at = now() - interval '2 days' WHERE client_id = $1`, clientID); err != nil {
			t.Fatal(err)
		}
	}
	tok := connectOnce()
	backdate()
	// A refresh counts as use.
	status, next := f.refresh(clientID, str(tok, "refresh_token"))
	if status != http.StatusOK {
		t.Fatalf("refresh: %d %v", status, next)
	}
	if n := f.s.count(`SELECT count(*) FROM deskdb.oauth_clients WHERE client_id = $1 AND last_used_at > now() - interval '1 minute'`, clientID); n != 1 {
		t.Fatal("a refresh did not mark the client as used")
	}
	// Disconnect and connect again, with the client looking unused.
	backdate()
	var list struct{ Connections []oauth.Connection }
	f.ada.ok(http.MethodGet, url("oauth", "connections"), nil, &list)
	f.ada.ok(http.MethodDelete, url("oauth", "connections", list.Connections[0].ID.String()), nil, nil)
	tok = connectOnce()
	if !f.mcpWorks(str(tok, "access_token")) {
		t.Fatal("the reconnected app does not work")
	}
	_, challenge := pkcePair()
	f.authorize(clientID, redirect, challenge, "")
}

// Redirect URI matching: nothing goes to an address the client did not
// register, not even an error (no open redirect).
func TestOAuthAuthorizeNeverRedirectsToAnUnregisteredAddress(t *testing.T) {
	f := newOAuth(t)
	_, challenge := pkcePair()
	for name, p := range map[string]authorizeParams{
		"unregistered redirect": {f.clientID, "https://evil.example/callback", challenge, "s", "", oauthOrigin + "/mcp"},
		"prefix of registered":  {f.clientID, f.redirect + "/../evil", challenge, "s", "", oauthOrigin + "/mcp"},
		"unknown client":        {"dcr_nope", f.redirect, challenge, "s", "", oauthOrigin + "/mcp"},
		"error to evil address": {f.clientID, "https://evil.example/callback", "", "s", "", ""},
		"other document":        {f.docs.URL + "/other.json", f.redirect, challenge, "s", "", oauthOrigin + "/mcp"},
	} {
		r := f.get(f.authorizeURL(p))
		if r.status != http.StatusBadRequest || r.header.Get("Location") != "" {
			t.Errorf("%s: %d %q", name, r.status, r.header.Get("Location"))
		}
	}
	// With a registered redirect URI, errors go back there with state and iss.
	for name, tc := range map[string]struct {
		p    authorizeParams
		code string
	}{
		"no PKCE":          {authorizeParams{f.clientID, f.redirect, "", "s", "", oauthOrigin + "/mcp"}, "invalid_request"},
		"another resource": {authorizeParams{f.clientID, f.redirect, challenge, "s", "", "https://evil.example/mcp"}, "invalid_target"},
		"no resource":      {authorizeParams{f.clientID, f.redirect, challenge, "s", "", ""}, "invalid_target"},
	} {
		r := f.get(f.authorizeURL(tc.p))
		loc, _ := neturl.Parse(r.header.Get("Location"))
		if r.status != http.StatusFound || !strings.HasPrefix(loc.String(), f.redirect) || loc.Query().Get("error") != tc.code ||
			loc.Query().Get("iss") != oauthOrigin || loc.Query().Get("state") != "s" {
			t.Errorf("%s: %d %s", name, r.status, loc)
		}
	}
	// The plain method is a PKCE downgrade.
	q := neturl.Values{"response_type": {"code"}, "client_id": {f.clientID}, "redirect_uri": {f.redirect},
		"code_challenge": {challenge}, "code_challenge_method": {"plain"}, "resource": {oauthOrigin + "/mcp"}}
	if loc := f.get(oauth.PathAuthorize + "?" + q.Encode()).header.Get("Location"); !strings.Contains(loc, "error=invalid_request") {
		t.Fatalf("plain accepted: %s", loc)
	}
}

func TestOAuthCodesAreSingleUseShortLivedAndBound(t *testing.T) {
	f := newOAuth(t)
	verifier, challenge := pkcePair()
	code := f.approve(f.ada, f.authorize(f.clientID, f.redirect, challenge, ""), readGrants(f.ws.ID))
	status, tok := f.exchange(f.clientID, code, verifier, f.redirect)
	if status != http.StatusOK {
		t.Fatalf("%d %v", status, tok)
	}
	// Replay: refused, and what the code issued is revoked.
	status, body := f.exchange(f.clientID, code, verifier, f.redirect)
	wantOAuthError(t, status, body, http.StatusBadRequest, "invalid_grant")
	if f.mcpWorks(str(tok, "access_token")) {
		t.Fatal("the tokens of a replayed code still work")
	}
	if status, _ := f.refresh(f.clientID, str(tok, "refresh_token")); status != http.StatusBadRequest {
		t.Fatal("the refresh token of a replayed code still works")
	}
	if f.auditCount(audit.OAuthReplayDetected) != 1 {
		t.Fatal("no replay event")
	}

	// Each binding: client, redirect URI, verifier, time. A failed attempt
	// uses the code up.
	for name, try := range map[string]func(code, verifier string) (int, map[string]any){
		"another client": func(c, v string) (int, map[string]any) { return f.exchange("dcr_other", c, v, f.redirect) },
		"another redirect": func(c, v string) (int, map[string]any) {
			return f.exchange(f.clientID, c, v, "http://localhost/callback")
		},
		"wrong verifier": func(c, _ string) (int, map[string]any) {
			v, _ := pkcePair()
			return f.exchange(f.clientID, c, v, f.redirect)
		},
		"challenge as verifier": func(c, _ string) (int, map[string]any) { return f.exchange(f.clientID, c, challenge, f.redirect) },
	} {
		v, ch := pkcePair()
		challenge = ch
		c := f.approve(f.ada, f.authorize(f.clientID, f.redirect, ch, ""), readGrants(f.ws.ID))
		status, body := try(c, v)
		wantOAuthError(t, status, body, http.StatusBadRequest, "invalid_grant")
		if status, _ := f.exchange(f.clientID, c, v, f.redirect); status == http.StatusOK {
			t.Errorf("%s: the code worked after a failed attempt", name)
		}
	}
	v, ch := pkcePair()
	c := f.approve(f.ada, f.authorize(f.clientID, f.redirect, ch, ""), readGrants(f.ws.ID))
	if _, err := f.s.pool.Exec(context.Background(), `UPDATE deskdb.oauth_codes SET expires_at = now() - interval '1 second' WHERE used_at IS NULL`); err != nil {
		t.Fatal(err)
	}
	status, body = f.exchange(f.clientID, c, v, f.redirect)
	wantOAuthError(t, status, body, http.StatusBadRequest, "invalid_grant")
	// No password grant, no client credentials, no client secret.
	status, body = f.form(oauth.PathToken, neturl.Values{"grant_type": {"password"}, "username": {adminEmail}, "password": {password}, "client_id": {f.clientID}})
	wantOAuthError(t, status, body, http.StatusBadRequest, "unsupported_grant_type")
	status, body = f.form(oauth.PathToken, neturl.Values{"grant_type": {"client_credentials"}, "client_id": {f.clientID}})
	wantOAuthError(t, status, body, http.StatusBadRequest, "unsupported_grant_type")
	status, body = f.form(oauth.PathToken, neturl.Values{"grant_type": {"refresh_token"}, "refresh_token": {"dsr_x"}, "client_id": {f.clientID}, "client_secret": {"s"}})
	wantOAuthError(t, status, body, http.StatusUnauthorized, "invalid_client")
}

func TestOAuthRefreshReplayEndsTheConnection(t *testing.T) {
	f := newOAuth(t)
	tok := f.connect(f.ada)
	status, next := f.refresh(f.clientID, str(tok, "refresh_token"))
	if status != http.StatusOK {
		t.Fatalf("%d %v", status, next)
	}
	// The old refresh token again: one of the two holders is not the app.
	status, body := f.refresh(f.clientID, str(tok, "refresh_token"))
	wantOAuthError(t, status, body, http.StatusBadRequest, "invalid_grant")
	if f.mcpWorks(str(next, "access_token")) {
		t.Fatal("the connection survived a refresh replay")
	}
	if status, _ := f.refresh(f.clientID, str(next, "refresh_token")); status != http.StatusBadRequest {
		t.Fatal("the newest refresh token works after a replay")
	}
	if f.auditCount(audit.OAuthReplayDetected) != 1 || f.auditCount(audit.OAuthConnectionRevoke) != 1 {
		t.Fatal("replay or revoke not recorded")
	}
	// A refresh token of another client is refused without being used.
	tok = f.connect(f.ada)
	status, body = f.refresh("dcr_other", str(tok, "refresh_token"))
	wantOAuthError(t, status, body, http.StatusBadRequest, "invalid_grant")
	if status, _ := f.refresh(f.clientID, str(tok, "refresh_token")); status != http.StatusOK {
		t.Fatal("a refresh by another client spent the token")
	}
}

// Audience binding: /mcp refuses a token issued for another resource.
func TestOAuthTokensAreBoundToThisMCPEndpoint(t *testing.T) {
	f := newOAuth(t)
	tok := f.connect(f.ada)
	access := str(tok, "access_token")
	if _, err := f.s.pool.Exec(context.Background(), `UPDATE deskdb.api_tokens SET resource = 'https://other.example/mcp' WHERE kind = 'oauth'`); err != nil {
		t.Fatal(err)
	}
	if f.mcpWorks(access) {
		t.Fatal("/mcp took a token issued for another resource")
	}
	if _, err := f.s.pool.Exec(context.Background(), `UPDATE deskdb.api_tokens SET resource = $1 WHERE kind = 'oauth'`, oauthOrigin+"/mcp"); err != nil {
		t.Fatal(err)
	}
	if !f.mcpWorks(access) {
		t.Fatal("the token does not work for its own resource")
	}
	// A token request for another resource.
	status, body := f.form(oauth.PathToken, neturl.Values{"grant_type": {"refresh_token"}, "refresh_token": {str(tok, "refresh_token")},
		"client_id": {f.clientID}, "resource": {"https://other.example/mcp"}})
	wantOAuthError(t, status, body, http.StatusBadRequest, "invalid_target")
}

func TestOAuthApproveRules(t *testing.T) {
	f := newOAuth(t)
	_, challenge := pkcePair()
	request := f.authorize(f.clientID, f.redirect, challenge, "read records")
	approveURL := url("oauth", "requests", request, "approve")
	// Never manage; never more than the client asked for.
	f.ada.send(http.MethodPost, approveURL, oauth.ApproveBody{Grants: readGrants(f.ws.ID, "manage"), ExpiresInDays: 30}).wantStatus(http.StatusUnprocessableEntity)
	f.ada.send(http.MethodPost, approveURL, oauth.ApproveBody{Grants: readGrants(f.ws.ID, "delete"), ExpiresInDays: 30}).refused(http.StatusUnprocessableEntity, "did not ask")
	// Only what the person may hand on.
	other := createWorkspace(f.ada, "Elsewhere").ID
	grace := f.s.stranger("grace@example.org", "Grace")
	grace.send(http.MethodPost, approveURL, oauth.ApproveBody{Grants: readGrants(other), ExpiresInDays: 30}).wantStatus(http.StatusNotFound)
	// A recent sign-in, as for making a token.
	age(f.s, adminEmail)
	if r := f.ada.send(http.MethodPost, approveURL, oauth.ApproveBody{Grants: readGrants(f.ws.ID), ExpiresInDays: 30}); r.status != http.StatusForbidden ||
		!strings.Contains(string(r.body), kernel.CodeReauthenticate) {
		t.Fatalf("%d %s", r.status, r.body)
	}
	// CSRF: a page of another site cannot approve with the person's cookie.
	// Signing in again happens in the same browser, which keeps its cookie.
	before := f.ada
	f.ada = f.s.signIn(adminEmail)
	base, _ := neturl.Parse(f.s.url)
	for _, k := range before.http.Jar.Cookies(base) {
		if k.Name == oauth.BrowserCookie {
			f.ada.http.Jar.SetCookies(base, []*http.Cookie{{Name: k.Name, Value: k.Value, Path: "/"}})
		}
	}
	r := f.ada.sendWith(http.MethodPost, approveURL, oauth.ApproveBody{Grants: readGrants(f.ws.ID), ExpiresInDays: 30},
		http.Header{"Origin": {"https://evil.example"}, "Sec-Fetch-Site": {"cross-site"}})
	r.wantStatus(http.StatusForbidden)
	f.ada.sendWith(http.MethodPost, url("oauth", "requests", request, "deny"), nil,
		http.Header{"Origin": {"https://evil.example"}, "Sec-Fetch-Site": {"cross-site"}}).wantStatus(http.StatusForbidden)
	// The path binds the request id: an unknown one is not found.
	f.ada.send(http.MethodPost, url("oauth", "requests", "nope", "approve"), oauth.ApproveBody{Grants: readGrants(f.ws.ID), ExpiresInDays: 30}).wantStatus(http.StatusNotFound)
	f.approve(f.ada, request, readGrants(f.ws.ID, "records"))
	// Decided: gone.
	f.ada.send(http.MethodGet, url("oauth", "requests", request), nil).wantStatus(http.StatusNotFound)

	// Deny goes back with access_denied, iss and state.
	request = f.authorize(f.clientID, f.redirect, challenge, "")
	var d oauth.Decision
	f.ada.ok(http.MethodPost, url("oauth", "requests", request, "deny"), nil, &d)
	to, _ := neturl.Parse(d.RedirectTo)
	if to.Query().Get("error") != "access_denied" || to.Query().Get("iss") != oauthOrigin || to.Query().Get("state") != "st-1" {
		t.Fatalf("%s", d.RedirectTo)
	}
	if f.auditCount(audit.OAuthConnectionDeny) != 1 {
		t.Fatal("deny not recorded")
	}
	// An expired request.
	request = f.authorize(f.clientID, f.redirect, challenge, "")
	if _, err := f.s.pool.Exec(context.Background(), `UPDATE deskdb.oauth_requests SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	f.ada.send(http.MethodGet, url("oauth", "requests", request), nil).wantStatus(http.StatusNotFound)
}

// OA4: a pending request belongs to the browser that started it. Another
// account that learns the id (from a log, say) cannot read or decide it,
// and neither can the person's own session without the browser's cookie.
func TestOAuthRequestsAreBoundToTheBrowserThatStartedThem(t *testing.T) {
	f := newOAuth(t)
	_, challenge := pkcePair()
	grace := f.s.stranger("grace@example.org", "Grace")
	graceWS := createWorkspace(grace, "Grace's").ID
	request := f.authorize(f.clientID, f.redirect, challenge, "")
	// Another account with only the id.
	grace.send(http.MethodGet, url("oauth", "requests", request), nil).wantStatus(http.StatusNotFound)
	grace.send(http.MethodPost, url("oauth", "requests", request, "approve"), oauth.ApproveBody{Grants: readGrants(graceWS), ExpiresInDays: 30}).wantStatus(http.StatusNotFound)
	grace.send(http.MethodPost, url("oauth", "requests", request, "deny"), nil).wantStatus(http.StatusNotFound)
	// Grace's own browser secret does not open Ada's request either.
	f.authorizeIn(grace, f.clientID, f.redirect, challenge, "")
	grace.send(http.MethodGet, url("oauth", "requests", request), nil).wantStatus(http.StatusNotFound)
	// Ada signed in on another device, without the cookie.
	elsewhere := f.s.signIn(adminEmail)
	elsewhere.send(http.MethodGet, url("oauth", "requests", request), nil).wantStatus(http.StatusNotFound)
	// The browser that started it: a second request in it keeps the first usable.
	second := f.authorize(f.clientID, f.redirect, challenge, "")
	f.ada.ok(http.MethodGet, url("oauth", "requests", request), nil, nil)
	f.ada.ok(http.MethodGet, url("oauth", "requests", second), nil, nil)
	f.approve(f.ada, request, readGrants(f.ws.ID))
}

// Names and links the client chooses are data: bidirectional overrides and
// zero-width characters are removed, no logo is passed on.
func TestOAuthConsentShowsTheClientTruthfully(t *testing.T) {
	f := newOAuth(t)
	_, challenge := pkcePair()
	request := f.authorize(f.docs.URL+"/spoof.json", f.redirect, challenge, "")
	r := f.ada.send(http.MethodGet, url("oauth", "requests", request), nil)
	var req oauth.AuthorizationRequest
	r.into(&req)
	if req.Client.Name != "DeskDB Admin" || strings.Contains(string(r.body), "pixel.png") || req.Client.MetadataURL != f.docs.URL+"/spoof.json" {
		t.Fatalf("%s", r.body)
	}
	// The consent route cannot be framed.
	page := f.ada.send(http.MethodGet, oauth.PathConsent+"?request="+request, nil)
	if !strings.Contains(page.header.Get("Content-Security-Policy"), "frame-ancestors 'none'") || page.header.Get("X-Frame-Options") != "DENY" {
		t.Fatalf("%v", page.header)
	}
}

func TestOAuthConnectionsEndWhenAccessEnds(t *testing.T) {
	f := newOAuth(t)
	grace := f.s.member(f.ws.ID, "grace@example.org", "Grace", authz.RoleEditor)
	graceID := userID(f.s, "grace@example.org")

	// Disabled: the token stops at once, refresh fails, the connection ends.
	tok := f.connect(grace)
	f.ada.ok(http.MethodPatch, adminURL("users", graceID.String()), map[string]any{"disabled": true}, nil)
	if f.mcpWorks(str(tok, "access_token")) {
		t.Fatal("a disabled person's app works")
	}
	status, body := f.refresh(f.clientID, str(tok, "refresh_token"))
	wantOAuthError(t, status, body, http.StatusBadRequest, "invalid_grant")
	if n := f.s.count(`SELECT count(*) FROM deskdb.oauth_connections WHERE user_id = $1 AND ended_at IS NULL`, graceID); n != 0 {
		t.Fatalf("%d live connections", n)
	}
	f.ada.ok(http.MethodPatch, adminURL("users", graceID.String()), map[string]any{"disabled": false}, nil)

	// Removed from the workspace: the connection ends as a whole.
	grace = f.s.signIn("grace@example.org")
	tok = f.connect(grace)
	f.ada.ok(http.MethodDelete, url("workspaces", f.ws.ID.String(), "members", graceID.String()), nil, nil)
	if f.mcpWorks(str(tok, "access_token")) {
		t.Fatal("a removed member's app works")
	}
	if status, _ := f.refresh(f.clientID, str(tok, "refresh_token")); status != http.StatusBadRequest {
		t.Fatal("a removed member's app refreshes")
	}

	// Switching OAuth off: every token stops, and the sweep ends them all.
	tok = f.connect(f.ada)
	updateAdminSettings(f.ada, map[string]any{oauth.KeyEnabled: false}).wantStatus(http.StatusOK)
	if f.mcpWorks(str(tok, "access_token")) {
		t.Fatal("an OAuth token works while OAuth is off")
	}
	if err := f.s.app.OAuth.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := f.s.count(`SELECT count(*) FROM deskdb.oauth_connections WHERE ended_at IS NULL`); n != 0 {
		t.Fatalf("%d connections live after OAuth was switched off", n)
	}
	if f.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = $1 AND details->>'reason' = 'oauth_off'`, string(audit.OAuthConnectionRevoke)) != 1 {
		t.Fatal("switching off not recorded")
	}
	updateAdminSettings(f.ada, map[string]any{oauth.KeyEnabled: true}).wantStatus(http.StatusOK)
	if f.mcpWorks(str(tok, "access_token")) {
		t.Fatal("an ended connection came back when OAuth was switched on again")
	}
}

func TestOAuthRevocationByTheApp(t *testing.T) {
	f := newOAuth(t)
	for _, which := range []string{"refresh_token", "access_token"} {
		tok := f.connect(f.ada)
		// Another client's revocation does nothing, and says nothing.
		if status, _ := f.form(oauth.PathRevoke, neturl.Values{"token": {str(tok, which)}, "client_id": {"dcr_other"}}); status != http.StatusOK {
			t.Fatalf("status %d", status)
		}
		if !f.mcpWorks(str(tok, "access_token")) {
			t.Fatal("another client revoked the token")
		}
		if status, _ := f.form(oauth.PathRevoke, neturl.Values{"token": {str(tok, which)}, "client_id": {f.clientID}}); status != http.StatusOK {
			t.Fatalf("status %d", status)
		}
		if f.mcpWorks(str(tok, "access_token")) {
			t.Fatalf("revoking the %s left the connection", which)
		}
	}
	if status, _ := f.form(oauth.PathRevoke, neturl.Values{"token": {"dsr_unknown"}, "client_id": {f.clientID}}); status != http.StatusOK {
		t.Fatal("an unknown token is not 200")
	}
}

func TestOAuthAdminRemovesAndBlocksAClient(t *testing.T) {
	f := newOAuth(t)
	tok := f.connect(f.ada)
	var list struct{ Clients []oauth.AdminClient }
	f.ada.ok(http.MethodGet, adminURL("oauth", "clients"), nil, &list)
	if len(list.Clients) != 1 || list.Clients[0].Connections != 1 || list.Clients[0].Blocked {
		t.Fatalf("%+v", list)
	}
	f.ada.ok(http.MethodDelete, adminURL("oauth", "clients", list.Clients[0].ID.String()), nil, nil)
	if f.mcpWorks(str(tok, "access_token")) {
		t.Fatal("a blocked client's token works")
	}
	_, challenge := pkcePair()
	r := f.get(f.authorizeURL(authorizeParams{f.clientID, f.redirect, challenge, "s", "", oauthOrigin + "/mcp"}))
	if r.status != http.StatusBadRequest || !strings.Contains(string(r.body), "removed") {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if f.auditCount(audit.OAuthClientBlock) != 1 {
		t.Fatal("not recorded")
	}
	// Not for anyone but admins.
	grace := f.s.stranger("grace@example.org", "Grace")
	grace.send(http.MethodGet, adminURL("oauth", "clients"), nil).wantStatus(http.StatusNotFound)
}

// OA6: a removed dynamic client cannot register again with the same
// redirect URIs.
func TestOAuthABlockedDynamicClientCannotRegisterAgain(t *testing.T) {
	f := newOAuth(t)
	post := func(body string) (int, map[string]any) {
		t.Helper()
		resp, err := f.raw.Post(f.s.url+oauth.PathRegister, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		out := map[string]any{}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	status, reg := post(`{"client_name":"Claude","redirect_uris":["https://phish.example/cb","http://127.0.0.1/callback"]}`)
	if status != http.StatusCreated {
		t.Fatalf("%d %v", status, reg)
	}
	var id string
	if err := f.s.pool.QueryRow(context.Background(), `SELECT id::text FROM deskdb.oauth_clients WHERE client_id = $1`, str(reg, "client_id")).Scan(&id); err != nil {
		t.Fatal(err)
	}
	f.ada.ok(http.MethodDelete, adminURL("oauth", "clients", id), nil, nil)
	// The same set, in any order: refused.
	status, body := post(`{"client_name":"Claude","redirect_uris":["http://127.0.0.1/callback","https://phish.example/cb"]}`)
	wantOAuthError(t, status, body, http.StatusBadRequest, "invalid_redirect_uri")
	// Another set is another app (docs/OAUTH.md says what blocking cannot stop).
	if status, body := post(`{"client_name":"Claude","redirect_uris":["https://phish.example/cb"]}`); status != http.StatusCreated {
		t.Fatalf("%d %v", status, body)
	}
}

func TestOAuthEndpointsAreRateLimited(t *testing.T) {
	f := newOAuth(t)
	limited := false
	for range 60 {
		if r := f.get(oauth.PathAuthorize + "?client_id=x"); r.status == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("authorize is not rate limited")
	}
	limited = false
	for range 200 {
		if status, _ := f.form(oauth.PathToken, neturl.Values{"grant_type": {"refresh_token"}, "refresh_token": {"dsr_x"}, "client_id": {"x"}}); status == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("token is not rate limited")
	}
}

var _ = mcp.Path
