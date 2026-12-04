package integration

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
)

// sessionCookie is the session cookie a response set, if any.
func sessionCookie(t *testing.T, r response) *http.Cookie {
	t.Helper()
	raw := r.header.Get("Set-Cookie")
	if raw == "" {
		t.Fatalf("the answer sets no cookie: %s", r.body)
	}
	cookie, err := http.ParseSetCookie(raw)
	if err != nil {
		t.Fatalf("the Set-Cookie header %q: %v", raw, err)
	}
	return cookie
}

func TestSetupCreatesTheFirstAdminThenCloses(t *testing.T) {
	s := start(t)
	token := s.setupToken()
	c := s.browser()

	// Before setup completes, the status endpoint reports that setup is needed.
	var status api.SetupStatus
	c.ok(http.MethodGet, apiPrefix+"/setup", nil, &status)
	if !status.NeedsSetup {
		t.Fatal("GET /setup reported needsSetup=false before any account existed")
	}

	r := c.send(http.MethodPost, apiPrefix+"/setup", setupBody(token, "Admin@Example.org", adminName, "Home"))
	r.wantStatus(http.StatusOK)
	var session api.SessionInfo
	r.into(&session)
	if session.User.Email != adminEmail || session.User.Name != adminName || !session.User.IsAdmin {
		t.Fatalf("the account is %+v, want the lower-cased email and an admin", session.User)
	}
	if len(session.Workspaces) != 1 || session.Workspaces[0].Name != "Home" || session.Workspaces[0].Role != "owner" {
		t.Fatalf("the workspaces are %+v, want one owned workspace called Home", session.Workspaces)
	}

	// The session travels in a cookie that only the server may read.
	cookie := sessionCookie(t, r)
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" || cookie.Name != cookieName {
		t.Fatalf("the session cookie is %+v, want HttpOnly, SameSite=Lax, path / and the name %s",
			cookie, cookieName)
	}
	// It is marked Secure only when the public origin is https, which the
	// test server's is not.
	if cookie.Secure {
		t.Fatal("over http the cookie cannot be __Host- and Secure at once; it would never be sent")
	}
	if !strings.HasPrefix(cookie.Value, "sess_") || len(cookie.Value) < 40 {
		t.Fatalf("the session token looks too short to be 256 random bits: %q", cookie.Value)
	}
	// Only a hash of it is stored.
	if s.count(`SELECT count(*) FROM deskdb.sessions WHERE encode(token_hash, 'escape') LIKE '%' || $1 || '%'`, cookie.Value) != 0 {
		t.Fatal("the session token is stored as it was sent")
	}

	// The session works.
	if got := c.session(); got.User.ID != session.User.ID {
		t.Fatalf("the session belongs to %s, want %s", got.User.ID, session.User.ID)
	}

	// Setup is closed: no new token is issued, and the old one is spent.
	c.ok(http.MethodGet, apiPrefix+"/setup", nil, &status)
	if status.NeedsSetup {
		t.Fatal("GET /setup reported needsSetup=true after the first account was created")
	}
	if next, err := s.app.Auth.EnsureSetupToken(t.Context()); err != nil || next.Token != "" {
		t.Fatalf("after the first account a setup token was still issued: %q %v", next.Token, err)
	}
	other := s.browser()
	other.send(http.MethodPost, apiPrefix+"/setup", setupBody(token, "eve@example.org", "Eve", "Eve's")).refused(http.StatusUnauthorized, "setup token")
	other.send(http.MethodPost, apiPrefix+"/setup", setupBody("setup_"+strings.Repeat("x", 43), "eve@example.org", "Eve", "Eve's")).refused(http.StatusUnauthorized, "setup token")
	if s.count(`SELECT count(*) FROM deskdb.users`) != 1 {
		t.Fatal("a second account was created")
	}
}

func TestSetupRefusesBadInputBeforeItTouchesAnything(t *testing.T) {
	s := start(t)
	token := s.setupToken()

	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"a short password", "short", "password"},
		{"a malformed email", "not-an-address", "email"},
		{"an empty name", "", "name"},
	} {
		body := setupBody(token, adminEmail, adminName, "Home")
		switch tc.name {
		case "a short password":
			body["password"] = tc.body
		case "a malformed email":
			body["email"] = tc.body
		case "an empty name":
			body["name"] = tc.body
		}
		s.browser().send(http.MethodPost, apiPrefix+"/setup", body).refused(http.StatusUnprocessableEntity, tc.want)
	}

	// A valid request still goes through: nothing above left a half-made account.
	s.admin()
}

func TestSignInAnswersTheSameForAWrongEmailAndAWrongPassword(t *testing.T) {
	s := start(t)
	s.admin()

	for _, email := range []string{adminEmail, "nobody@example.org"} {
		s.browser().send(http.MethodPost, apiPrefix+"/auth/sign-in",
			map[string]string{"email": email, "password": "not the right password"}).
			refused(http.StatusUnauthorized, "Email or password is incorrect.")
	}
	// Neither answer said which part was wrong.
	if s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'auth.sign_in_failed' AND details->>'result' = 'refused'`) != 2 {
		t.Fatal("the refused sign-ins are not in the audit log")
	}

	// The email matches whatever its case, and each sign-in opens a session.
	for range 2 {
		c := s.browser()
		r := c.ok(http.MethodPost, apiPrefix+"/auth/sign-in",
			map[string]string{"email": "ADMIN@EXAMPLE.ORG", "password": password}, nil)
		sessionCookie(t, r)
		if got := c.session(); got.User.Email != adminEmail {
			t.Fatalf("signed in as %q, want %q", got.User.Email, adminEmail)
		}
	}
}

func TestSignOutEndsTheSessionForGood(t *testing.T) {
	s := start(t)
	c, _ := s.admin()

	// Open a session and keep a copy of its cookie.
	r := c.ok(http.MethodPost, apiPrefix+"/auth/sign-in",
		map[string]string{"email": adminEmail, "password": password}, nil)
	cookie := sessionCookie(t, r)

	c.ok(http.MethodPost, apiPrefix+"/auth/sign-out", nil, nil)
	c.send(http.MethodGet, apiPrefix+"/auth/session", nil).wantStatus(http.StatusUnauthorized)

	// A copy of the cookie taken before signing out is refused as well: the
	// session ended on the server, it was not merely forgotten by the browser.
	c.sendWith(http.MethodGet, apiPrefix+"/auth/session", nil,
		http.Header{"Cookie": {cookieName + "=" + cookie.Value}}).wantStatus(http.StatusUnauthorized)
}

func TestEveryDataEndpointRefusesAStrangerToTheSession(t *testing.T) {
	s := start(t)
	id := uuid.New().String()
	for _, e := range []struct{ method, path string }{
		{http.MethodGet, apiPrefix + "/workspaces"},
		{http.MethodPost, apiPrefix + "/workspaces"},
		{http.MethodPatch, apiPrefix + "/workspaces/" + id},
		{http.MethodGet, apiPrefix + "/workspaces/" + id + "/bases"},
		{http.MethodPost, apiPrefix + "/workspaces/" + id + "/bases"},
		{http.MethodGet, apiPrefix + "/workspaces/" + id + "/trash"},
		{http.MethodGet, apiPrefix + "/bases/" + id},
		{http.MethodPatch, apiPrefix + "/bases/" + id},
		{http.MethodDelete, apiPrefix + "/bases/" + id},
		{http.MethodGet, apiPrefix + "/bases/" + id + "/tables"},
		{http.MethodPost, apiPrefix + "/bases/" + id + "/tables"},
		{http.MethodPut, apiPrefix + "/bases/" + id + "/tables/order"},
		{http.MethodGet, apiPrefix + "/tables/" + id},
		{http.MethodPatch, apiPrefix + "/tables/" + id},
		{http.MethodDelete, apiPrefix + "/tables/" + id},
		{http.MethodPost, apiPrefix + "/tables/" + id + "/fields"},
		{http.MethodPut, apiPrefix + "/tables/" + id + "/fields/order"},
		{http.MethodPost, apiPrefix + "/tables/" + id + "/views"},
		{http.MethodPost, apiPrefix + "/tables/" + id + "/records/query"},
		{http.MethodPost, apiPrefix + "/tables/" + id + "/records"},
		{http.MethodPost, apiPrefix + "/tables/" + id + "/records/delete"},
		{http.MethodPost, apiPrefix + "/tables/" + id + "/trash/restore-records"},
		{http.MethodGet, apiPrefix + "/tables/" + id + "/records/" + id},
		{http.MethodPatch, apiPrefix + "/tables/" + id + "/records"},
		{http.MethodPatch, apiPrefix + "/fields/" + id},
		{http.MethodDelete, apiPrefix + "/fields/" + id},
		{http.MethodPatch, apiPrefix + "/views/" + id},
		{http.MethodDelete, apiPrefix + "/views/" + id},
		{http.MethodPost, apiPrefix + "/trash/" + id + "/restore"},
		{http.MethodDelete, apiPrefix + "/trash/" + id},
		{http.MethodPost, apiPrefix + "/realtime/tickets"},
	} {
		r := s.browser().send(e.method, e.path, map[string]any{})
		if r.status != http.StatusUnauthorized {
			t.Errorf("%s %s without a session: status %d, want 401", e.method, e.path, r.status)
		}
	}
}

func TestAnotherPageCannotMakeTheBrowserWrite(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	path := apiPrefix + "/workspaces/" + ws.ID.String() + "/bases"

	// The browser sends Ada's cookie along, as it would from any page. A
	// Sec-Fetch-Site of same-origin is not among these: no page can make a
	// browser say that about a request to another origin, so the server
	// rightly believes it.
	for _, headers := range []http.Header{
		{"Origin": {"https://evil.example"}, "Sec-Fetch-Site": {"cross-site"}},
		{"Origin": {"https://evil.example"}},
		{"Sec-Fetch-Site": {"cross-site"}},
		{"Origin": {"null"}, "Sec-Fetch-Site": {"cross-site"}},
		{"Origin": {"http://localhost:5173.evil.example"}, "Sec-Fetch-Site": {"cross-site"}},
	} {
		admin.sendWith(http.MethodPost, path, map[string]string{"name": "Sneaked in"}, headers).
			wantStatus(http.StatusForbidden)
	}
	for _, base := range listBases(admin, ws.ID) {
		if base.Name == "Sneaked in" {
			t.Fatal("a base was created through a cross-origin request")
		}
	}

	// The app's own origin is of course allowed: it is the only base made.
	createBase(admin, ws.ID, "Projects")
	if bases := listBases(admin, ws.ID); len(bases) != 1 || bases[0].Name != "Projects" {
		t.Fatalf("the workspace has %+v, want only Projects", bases)
	}
}

func listBases(c *client, workspaceID uuid.UUID) []api.Base {
	c.t.Helper()
	var bases []api.Base
	c.ok(http.MethodGet, apiPrefix+"/workspaces/"+workspaceID.String()+"/bases", nil, &bases)
	return bases
}

func TestSignInAttemptsAreLimited(t *testing.T) {
	s := start(t)
	s.admin()

	// Guessing the same password again and again stops being checked.
	c := s.browser()
	var limited *response
	for range 30 {
		r := c.send(http.MethodPost, apiPrefix+"/auth/sign-in",
			map[string]string{"email": adminEmail, "password": "still not it"})
		if r.status == http.StatusTooManyRequests {
			limited = &r
			break
		}
		if r.status != http.StatusUnauthorized {
			t.Fatalf("status %d, want 401 until the limit: %s", r.status, r.body)
		}
	}
	if limited == nil {
		t.Fatal("30 wrong passwords in a row were all checked")
	}
	limited.refused(http.StatusTooManyRequests, "later")
	if limited.header.Get("Retry-After") == "" {
		t.Fatal("the limit does not say when to try again")
	}
	// Until then even the right password waits, so the limit cannot be probed.
	c.send(http.MethodPost, apiPrefix+"/auth/sign-in",
		map[string]string{"email": adminEmail, "password": password}).wantStatus(http.StatusTooManyRequests)

	// The count is per address and email together: another account from the
	// same address is not held up by Ada's guesses.
	s.addAccount("grace@example.org", "Grace")
	s.signIn("grace@example.org")
}
