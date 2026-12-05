package integration

import (
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
)

// The authorisation matrix (#89), the layer on top of roles_test.go.
//
// Every way into the server has a recorded outcome, and a way in that has none
// fails a test. There are five kinds of way in:
//
//   - A workspace endpoint of the API: roleCases in roles_test.go. Each is tried
//     by every role, by a stranger, and (tokens_test.go) by tokens of each scope.
//     TestEveryEndpointIsInTheRoleMatrix fails for one that is missing there.
//   - An instance administration endpoint (/api/v1/admin/...): below, every one
//     found in the API description is tried as anonymous, a stranger, every
//     role and tokens, and must be 401 or 404. Nothing needs adding for a new
//     one, except to the route list in admin_test.go that its own test keeps.
//   - An account endpoint that acts on the caller only: notInTheMatrix in
//     roles_test.go, with the test that covers it. Add the new one there.
//   - A public endpoint (no credential by design): publicOperations below.
//   - A route outside the API description: nonAPIRoutes below. Add the pattern
//     that httpx.Server.Patterns reports and what each kind of caller gets.
//
// Whatever else the matrix cannot say is held by two more checks: every
// protected operation refuses a caller with no credential (401), and no
// workspace's data shows up for members of another.

// publicOperations are the operations that take no credential. Each reason
// says what protects it instead.
var publicOperations = map[string]string{
	"getSetupStatus":                   "says only whether setup is open",
	"setup":                            "needs the setup token printed in the server log",
	"getRegistration":                  "the registration policy, shown on the sign-up page",
	"listSignInOptions":                "the sign-in methods, shown on the sign-in page",
	"signIn":                           "checks the password; rate limited",
	"signUp":                           "only when the registration policy allows it; mails a confirmation link, creates no account",
	"verifySignUp":                     "the single-use link mailed to the address is the credential",
	"getPendingSignIn":                 "needs the half-open sign-in cookie",
	"completeSignIn":                   "needs the half-open sign-in cookie and a second factor",
	"startSecondFactorPasskey":         "needs the half-open sign-in cookie",
	"startPasskeySignIn":               "a challenge for a passkey",
	"passkeySignIn":                    "checks a signed passkey assertion",
	"resetPassword":                    "needs the emailed reset token",
	"signInThroughProxy":               "only from the trusted proxy with the configured header",
	"startSingleSignOn":                "redirects to the configured provider",
	"finishSingleSignOn":               "checks the provider's answer against the stored state",
	"previewInvitation":                "needs the invitation token",
	"registerWithInvitation":           "needs the invitation token",
	"requestInvitation":                "only when the registration policy allows requests; rate limited",
	"startInvitationSingleSignOn":      "needs the invitation token",
	"unsubscribeFromNotificationEmail": "needs the signed unsubscribe token",
	"getPublishedForm":                 "needs the form's link token (forms_test.go, TestPublicRoutesRevealOnlyWhatTheirTokenNames)",
	"submitPublishedForm":              "needs the form's link token and takes only the form's fields",
	"receiveAutomationWebhook":         "needs the automation's webhook token",
}

// nonAPIRoute is a route that is not an operation of the API description.
// want gives the status each kind of caller gets by name (see matrixPrincipals);
// "*" is for every kind not named.
type nonAPIRoute struct {
	note string
	do   func(f *roleFixture, c *client) response
	want map[string]int
	// only limits the callers that are tried, when the route is rate limited.
	only []string
}

// sameAsAnonymous is the status of a route that answers every caller alike.
const sameAsAnonymous = 0

const metricsSecret = "matrix-metrics-secret"

var nonAPIRoutes = map[string]nonAPIRoute{
	"GET /healthz": {
		note: "liveness: public by design, says nothing but ok",
		do:   func(_ *roleFixture, c *client) response { return c.send(http.MethodGet, "/healthz", nil) },
		want: map[string]int{"*": http.StatusOK},
	},
	"GET /readyz": {
		note: "readiness: public by design, names checks but no data",
		do:   func(_ *roleFixture, c *client) response { return c.send(http.MethodGet, "/readyz", nil) },
		want: map[string]int{"*": http.StatusOK},
	},
	"/csp-report": {
		note: "browser reports: public, POST only, rate limited, never stored",
		do:   func(_ *roleFixture, c *client) response { return c.send(http.MethodGet, "/csp-report", nil) },
		want: map[string]int{"*": http.StatusMethodNotAllowed},
	},
	"/shared/{token}": {
		note: "shared view link: the token is the credential; an unknown one is 404 for everyone",
		do: func(_ *roleFixture, c *client) response {
			return c.send(http.MethodGet, "/shared/"+uuid.NewString(), nil)
		},
		want: map[string]int{"*": http.StatusNotFound},
	},
	apiPrefix + "/realtime": {
		note: "WebSocket: a plain request without the upgrade and a ticket gets nothing",
		do:   func(_ *roleFixture, c *client) response { return c.send(http.MethodGet, apiPrefix+"/realtime", nil) },
		want: map[string]int{"*": http.StatusUpgradeRequired},
	},
	"/metrics": {
		note: "metrics: the bearer token alone opens it; a session, even an admin's, does not",
		do: func(f *roleFixture, c *client) response {
			return c.send(http.MethodGet, "/metrics", nil)
		},
		want: map[string]int{"*": http.StatusUnauthorized},
	},
	// M5-S11
	"GET /.well-known/security.txt": {
		note: "security.txt (RFC 9116): public for everyone, and 404 until an admin sets a security contact",
		do: func(_ *roleFixture, c *client) response {
			return c.send(http.MethodGet, "/.well-known/security.txt", nil)
		},
		want: map[string]int{"*": http.StatusNotFound},
	},
	"/api/": {
		note: "a path under the API that is no operation is 404 for everyone, whoever asks",
		do: func(_ *roleFixture, c *client) response {
			return c.send(http.MethodGet, apiPrefix+"/no-such-operation", nil)
		},
		want: map[string]int{"*": http.StatusNotFound},
	},
	"/": {
		note: "the web app's files: public, the same for everyone (503 where the web app is not built)",
		do:   func(_ *roleFixture, c *client) response { return c.send(http.MethodGet, "/", nil) },
		want: map[string]int{"*": sameAsAnonymous},
	},
}

// matrixPrincipals are the kinds of caller, by name.
func matrixPrincipals(f *roleFixture) map[string]*client {
	owner := f.members[authz.RoleOwner]
	ps := map[string]*client{
		"anonymous":   f.s.browser(),
		"stranger":    f.s.stranger("matrix-stranger@example.org", "Stranger"),
		"read token":  f.s.withToken(createToken(owner, "matrix read", authz.AccessRead, f.ws.ID).Secret),
		"write token": f.s.withToken(createToken(owner, "matrix write", authz.AccessWrite, f.ws.ID).Secret),
		"admin":       f.ada,
	}
	for role, c := range f.members {
		ps[string(role)] = c
	}
	return ps
}

func TestEveryRouteOutsideTheAPIHasAnOutcome(t *testing.T) {
	f := newRoleFixture(t)

	// The routes the server mounts, against the table.
	have := f.s.router.Patterns()
	for _, p := range have {
		if _, ok := nonAPIRoutes[p]; !ok {
			t.Errorf("the route %q is mounted but has no entry in nonAPIRoutes: say what anonymous, a stranger, each role and a token get from it", p)
		}
	}
	for p := range nonAPIRoutes {
		if !slices.Contains(have, p) {
			t.Errorf("nonAPIRoutes lists %q, which the server does not mount", p)
		}
	}

	principals := matrixPrincipals(f)
	for pattern, route := range nonAPIRoutes {
		for name, c := range principals {
			if len(route.only) > 0 && !slices.Contains(route.only, name) {
				continue
			}
			want, ok := route.want[name]
			if !ok {
				want = route.want["*"]
			}
			r := route.do(f, c)
			if want == sameAsAnonymous {
				want = route.do(f, principals["anonymous"]).status
				if want != http.StatusOK && want != http.StatusServiceUnavailable {
					t.Errorf("%s as anonymous: status %d", pattern, want)
				}
			}
			if r.status != want {
				t.Errorf("%s as %s: status %d, want %d (%s): %.200s", pattern, name, r.status, want, route.note, r.body)
			}
		}
	}

	// The metrics token is the only way in.
	anonymous := principals["anonymous"]
	with := func(token string) response {
		return anonymous.sendWith(http.MethodGet, "/metrics", nil, http.Header{"Authorization": {"Bearer " + token}})
	}
	if r := with(metricsSecret); r.status != http.StatusOK {
		t.Errorf("/metrics with its token: status %d", r.status)
	}
	if r := with(metricsSecret + "x"); r.status != http.StatusUnauthorized {
		t.Errorf("/metrics with a wrong token: status %d", r.status)
	}
	if r := with(""); r.status != http.StatusUnauthorized {
		t.Errorf("/metrics with an empty token: status %d", r.status)
	}
	// A report is taken from anyone, and a malformed one is turned away.
	if r := anonymous.send(http.MethodPost, "/csp-report", map[string]any{"csp-report": map[string]any{"violated-directive": "img-src"}}); r.status != http.StatusNoContent {
		t.Errorf("a CSP report: status %d, want 204: %s", r.status, r.body)
	}
}

// operations lists the operations of the API description.
type operation struct {
	method, path, id string
	protected        bool
}

func apiOperations(t *testing.T) []operation {
	t.Helper()
	data, err := os.ReadFile("../../api/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
			Security    []any  `json:"security"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var ops []operation
	for path, methods := range doc.Paths {
		for method, op := range methods {
			ops = append(ops, operation{strings.ToUpper(method), path, op.OperationID, len(op.Security) > 0})
		}
	}
	slices.SortFunc(ops, func(a, b operation) int { return strings.Compare(a.path+a.method, b.path+b.method) })
	return ops
}

var pathParam = regexp.MustCompile(`\{[^}]*\}`)

// concrete fills the path parameters of an operation with ids nobody has.
func (o operation) concrete() string {
	return pathParam.ReplaceAllStringFunc(o.path, func(string) string { return uuid.NewString() })
}

func TestEveryPublicOperationIsListedWithItsReason(t *testing.T) {
	seen := map[string]bool{}
	for _, op := range apiOperations(t) {
		if op.protected {
			if _, ok := publicOperations[op.id]; ok {
				t.Errorf("%s is listed in publicOperations but needs a credential", op.id)
			}
			continue
		}
		seen[op.id] = true
		if _, ok := publicOperations[op.id]; !ok {
			t.Errorf("%s needs no credential and is not in publicOperations: add it with what protects it, or mark it protected", op.id)
		}
	}
	for id := range publicOperations {
		if !seen[id] {
			t.Errorf("publicOperations lists %s, which the API does not have", id)
		}
	}
}

func TestProtectedOperationsRefuseCallersWithoutACredential(t *testing.T) {
	f := newRoleFixture(t)
	anonymous := f.s.browser()
	badToken := f.s.withToken("dsk_" + strings.Repeat("0", 40))
	for _, op := range apiOperations(t) {
		if !op.protected {
			continue
		}
		path := op.concrete()
		for who, c := range map[string]*client{"no credential": anonymous, "an unknown token": badToken} {
			var body any
			if op.method != http.MethodGet && op.method != http.MethodDelete {
				body = map[string]any{}
			}
			r := c.send(op.method, path, body)
			if r.status != http.StatusUnauthorized {
				t.Errorf("%s %s (%s) with %s: status %d, want 401: %.200s", op.method, op.path, op.id, who, r.status, r.body)
			}
		}
	}
}

func TestPublicOperationsNeverFailWithoutACredential(t *testing.T) {
	f := newRoleFixture(t)
	anonymous := f.s.browser()
	for _, op := range apiOperations(t) {
		if op.protected {
			continue
		}
		var body any
		if op.method != http.MethodGet {
			body = map[string]any{}
		}
		r := anonymous.send(op.method, op.concrete(), body)
		if r.status >= 500 {
			t.Errorf("%s %s (%s): status %d: %.200s", op.method, op.path, op.id, r.status, r.body)
		}
		if r.status == http.StatusOK && strings.Contains(string(r.body), f.ws.ID.String()) {
			t.Errorf("%s %s (%s) shows a workspace to nobody", op.method, op.path, op.id)
		}
	}
}

// TestAdminOperationsAreInvisibleToEveryoneButInstanceAdmins tries every
// operation under /api/v1/admin, as the API description has it, as every kind
// of caller but an instance admin's own session. A route added later is
// covered without an entry here.
func TestAdminOperationsAreInvisibleToEveryoneButInstanceAdmins(t *testing.T) {
	f := newRoleFixture(t)
	principals := matrixPrincipals(f)
	delete(principals, "admin") // the one that is let in: admin_test.go
	adminToken := f.s.withToken(createToken(f.ada, "matrix admin", authz.AccessWrite, f.ws.ID).Secret)
	principals["admin's token"] = adminToken

	n := 0
	for _, op := range apiOperations(t) {
		if !strings.HasPrefix(op.path, apiPrefix+"/admin/") {
			continue
		}
		n++
		if !op.protected {
			t.Errorf("%s %s is an admin route that needs no credential", op.method, op.path)
		}
		for name, c := range principals {
			var body any
			if op.method != http.MethodGet && op.method != http.MethodDelete {
				body = "not an object"
			}
			r := c.send(op.method, op.concrete(), body)
			want := http.StatusNotFound
			if name == "anonymous" {
				want = http.StatusUnauthorized
			}
			if r.status != want {
				t.Errorf("%s %s as %s: status %d, want %d: %.200s", op.method, op.path, name, r.status, want, r.body)
			}
		}
	}
	if n == 0 {
		t.Fatal("found no admin operations in the API description")
	}
}

// TestNothingLeaksBetweenWorkspaces gives a second workspace its own data and
// owner, then runs every endpoint of the role matrix in the first workspace
// as each of its members, and as the second one's owner, who is a stranger
// to the first. It checks what the first workspace's own endpoints show; the
// opposite direction, a member naming the other workspace's ids in paths and
// bodies, is TestForeignIdsInRequestsAreRefusedAndChangeNothing.
func TestNothingLeaksBetweenWorkspaces(t *testing.T) {
	f := newRoleFixture(t)
	eve := f.s.stranger("eve@example.org", "Eve")
	other := createWorkspace(eve, "Eve's own")
	base := createBase(eve, other.ID, "Eve's base")
	table := createTable(eve, base.ID, "Eve's table")
	rec := addRecords(eve, table, "ZZ-EVE-MARKER")[0]
	view := createView(eve, table.ID, "Eve's board")
	secrets := []string{"ZZ-EVE-MARKER", other.ID.String(), base.ID.String(), table.ID.String(), rec.ID.String(), view.ID.String(), "eve@example.org"}

	for _, rc := range roleCases {
		for _, role := range authz.Roles {
			r := rc.do(f, f.members[role])
			for _, s := range secrets {
				if strings.Contains(string(r.body), s) {
					t.Errorf("%s as %s shows %q from another workspace: %.300s", rc.op, role, s, r.body)
				}
			}
		}
		// Eve is signed in and in a workspace of her own, which does not help
		// her here.
		if r := rc.do(f, eve); r.status != http.StatusNotFound {
			t.Errorf("%s as the owner of another workspace: status %d, want 404: %.200s", rc.op, r.status, r.body)
		}
	}

	// The lists that span workspaces show a caller their own.
	var mine []api.WorkspaceInfo
	f.members[authz.RoleViewer].ok(http.MethodGet, url("workspaces"), nil, &mine)
	for _, w := range mine {
		if w.ID == other.ID {
			t.Error("a viewer is shown another workspace")
		}
	}
}

// TestAccountEndpointsActOnTheCallerOnly checks the account endpoints that
// notInTheMatrix lists as "the caller's own": another account cannot reach
// what they hold.
func TestAccountEndpointsActOnTheCallerOnly(t *testing.T) {
	f := newRoleFixture(t)
	eve := f.s.stranger("eve-own@example.org", "Eve")
	created := createToken(f.ada, "ada's", authz.AccessRead, f.ws.ID)

	var list []api.APIToken
	eve.ok(http.MethodGet, url("tokens"), nil, &list)
	for _, tk := range list {
		if tk.ID == created.Token.ID {
			t.Error("another account's token is listed")
		}
	}
	eve.send(http.MethodDelete, url("tokens", created.Token.ID.String()), nil).wantStatus(http.StatusNotFound)
	eve.send(http.MethodPatch, url("notifications", uuid.NewString()), map[string]any{"read": true}).wantStatus(http.StatusNotFound)
	eve.send(http.MethodDelete, url("auth", "passkeys", uuid.NewString()), nil).wantStatus(http.StatusNotFound)
	// The token still works.
	f.s.withToken(created.Secret).ok(http.MethodGet, url("workspaces"), nil, nil)
}

// TestPublicRoutesRevealOnlyWhatTheirTokenNames covers the routes that take a
// link token instead of a credential: shared views, published forms and
// automation webhooks. An unknown or revoked token is 404 and says nothing,
// and a valid one shows its own view or form only.
func TestPublicRoutesRevealOnlyWhatTheirTokenNames(t *testing.T) {
	f := newRoleFixture(t)
	anonymous := f.s.browser()

	for _, path := range []string{
		"/shared/" + uuid.NewString(),
		url("forms", uuid.NewString()),
	} {
		anonymous.send(http.MethodGet, path, nil).wantStatus(http.StatusNotFound)
	}
	anonymous.send(http.MethodPost, url("forms", uuid.NewString(), "responses"), map[string]any{"values": map[string]any{}}).wantStatus(http.StatusNotFound)
	anonymous.send(http.MethodPost, url("hooks", uuid.NewString()), map[string]any{}).wantStatus(http.StatusNotFound)

	// A shared view shows its rows, and stops when the link is revoked.
	var link struct {
		Path string `json:"path"`
	}
	f.ada.ok(http.MethodPost, urlPathView(f.grid.ID.String())+"/link", map[string]any{}, &link)
	page := anonymous.send(http.MethodGet, link.Path, nil)
	page.wantStatus(http.StatusOK)
	if !strings.Contains(string(page.body), "First") {
		t.Errorf("the shared view does not show its record: %.300s", page.body)
	}
	// A changed token opens nothing.
	anonymous.send(http.MethodGet, link.Path+"x", nil).wantStatus(http.StatusNotFound)
	f.ada.send(http.MethodDelete, urlPathView(f.grid.ID.String())+"/link", nil).wantStatus(http.StatusNoContent)
	anonymous.send(http.MethodGet, link.Path, nil).wantStatus(http.StatusNotFound)

	// A published form shows its questions, and stops when it is revoked.
	f.ada.ok(http.MethodPost, urlPathView(f.form.ID.String())+"/form-link", map[string]any{}, &link)
	public := url("forms", strings.TrimPrefix(link.Path, "/forms/"))
	anonymous.send(http.MethodGet, public, nil).wantStatus(http.StatusOK)
	// A form link is no view link.
	anonymous.send(http.MethodGet, "/shared/"+strings.TrimPrefix(link.Path, "/forms/"), nil).wantStatus(http.StatusNotFound)
	f.ada.send(http.MethodDelete, urlPathView(f.form.ID.String())+"/form-link", nil).wantStatus(http.StatusNoContent)
	anonymous.send(http.MethodGet, public, nil).wantStatus(http.StatusNotFound)
	anonymous.send(http.MethodPost, public+"/responses", map[string]any{"values": map[string]any{}}).wantStatus(http.StatusNotFound)
}
