package integration

import (
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
)

// recordingTransport is bearerTransport that remembers the paths it sent.
type recordingTransport struct {
	token string
	mu    sync.Mutex
	paths []string
}

func (r *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	r.paths = append(r.paths, req.Method+" "+req.URL.Path)
	r.mu.Unlock()
	return bearerTransport{r.token}.RoundTrip(req)
}

func (r *recordingTransport) reset() {
	r.mu.Lock()
	r.paths = nil
	r.mu.Unlock()
}

// reach says what a request is about, for a token limited to some bases.
type reach int

const (
	// reachBase names something inside a base: a base, table, view, field,
	// record, comment, snapshot, webhook, automation or a trash entry.
	reachBase reach = iota
	// reachShell reads the workspace's name or lists its bases.
	reachShell
	// reachWorkspace is every other action on the workspace itself.
	reachWorkspace
)

// reachOf classifies what the requests of one case did.
func reachOf(paths []string) reach {
	out := reachWorkspace
	for _, p := range paths {
		method, path, _ := strings.Cut(p, " ")
		segs := strings.Split(strings.TrimPrefix(path, "/api/v1/"), "/")
		switch {
		case segs[0] != "workspaces":
			return reachBase
		case method == http.MethodGet && (len(segs) == 2 || (len(segs) == 3 && segs[2] == "bases")):
			out = reachShell
		}
	}
	return out
}

func (f *roleFixture) tokenClient(c *client, name string, grant api.TokenGrant) (*client, *recordingTransport) {
	created := createGrantToken(c, name, grant)
	rec := &recordingTransport{token: created.Secret}
	tc := &client{t: f.s.t, base: f.s.url, http: &http.Client{Transport: rec, Timeout: c.http.Timeout}}
	return tc, rec
}

// alsoNeeds lists, by operation, the actions a case needs besides its own
// (a table conversion: schema, delete and manage, all of them).
var alsoNeeds = map[string][]authz.Action{}

// wantFor says what a case must answer for a token that holds the
// capabilities: what the role allows and the token's groups allow, nothing
// else. Security settings are for a session only.
func wantAllowed(role authz.Role, rc roleCase, caps map[string]bool) bool {
	if rc.action == authz.ActionSecurityManage {
		return false
	}
	// Sharing a view also changes the view, which takes schema.
	needs := []authz.Action{rc.action}
	if rc.action == authz.ActionShareManage {
		needs = append(needs, authz.ActionViewEdit)
	}
	needs = append(needs, alsoNeeds[rc.op]...)
	for _, a := range needs {
		if !authz.Can(role, a) || !caps[string(authz.GroupOf(a))] {
			return false
		}
	}
	return true
}

func capMap(list []string) map[string]bool {
	out := map[string]bool{}
	for _, c := range list {
		out[c] = true
	}
	return out
}

// TestTokenCapabilitiesIntersectTheRoleMatrix runs every case of the role
// matrix with tokens: a case is allowed exactly when the owner's role and the
// token's capabilities both allow it, with a token for the whole workspace and
// with one limited to the base the cases act in.
func TestTokenCapabilitiesIntersectTheRoleMatrix(t *testing.T) {
	f := newRoleFixture(t)
	sets := [][]string{
		{"read"},
		{"read", "records"},
		{"read", "schema", "delete"},
		{"read", "manage"},
		{"read", "records", "schema", "delete", "manage"},
	}
	for _, role := range authz.Roles {
		member := f.members[role]
		for _, set := range sets {
			caps := capMap(set)
			bot, _ := f.tokenClient(member, "all bases", api.TokenGrant{WorkspaceID: f.ws.ID, Capabilities: set})
			for _, rc := range roleCases {
				r := rc.do(f, bot)
				if wantAllowed(role, rc, caps) {
					if r.status < 200 || r.status > 299 {
						t.Errorf("%s as %s with %v: status %d: %s", rc.op, role, set, r.status, r.body)
					}
				} else if r.status != http.StatusForbidden {
					t.Errorf("%s as %s with %v: status %d, want 403: %s", rc.op, role, set, r.status, r.body)
				}
			}
		}

		// Limited to the base the cases act in: the same for what is in the
		// base, and nothing of the workspace itself beyond its shell.
		for _, set := range [][]string{{"read"}, {"read", "records", "schema", "delete"}} {
			caps := capMap(set)
			bot, rec := f.tokenClient(member, "this base", api.TokenGrant{
				WorkspaceID: f.ws.ID, BaseIDs: []uuid.UUID{f.base.ID}, Capabilities: set})
			for _, rc := range roleCases {
				rec.reset()
				r := rc.do(f, bot)
				switch reachOf(rec.paths) {
				case reachShell:
					if r.status != http.StatusOK {
						t.Errorf("%s as %s, base-limited: the shell read answered %d: %s", rc.op, role, r.status, r.body)
					}
				case reachWorkspace:
					if r.status != http.StatusForbidden {
						t.Errorf("%s as %s, base-limited: status %d, want 403: %s", rc.op, role, r.status, r.body)
					}
				default:
					if rc.op == "trashBase" {
						// It trashes a base made for the case, which the
						// token does not reach.
						if r.status != http.StatusNotFound {
							t.Errorf("trashBase as %s, base-limited: status %d, want 404: %s", role, r.status, r.body)
						}
					} else if wantAllowed(role, rc, caps) {
						if r.status < 200 || r.status > 299 {
							t.Errorf("%s as %s with %v, base-limited: status %d: %s", rc.op, role, set, r.status, r.body)
						}
					} else if r.status != http.StatusForbidden {
						t.Errorf("%s as %s with %v, base-limited: status %d, want 403: %s", rc.op, role, set, r.status, r.body)
					}
				}
			}
		}
	}
}

// TestBaseLimitedTokenSeesOnlyItsBases calls every case of the role matrix
// with a token that reaches only another base of the workspace. What names
// something in the first base answers 404, as if it did not exist; the
// workspace itself is refused but for its name and the bases the token
// reaches.
func TestBaseLimitedTokenSeesOnlyItsBases(t *testing.T) {
	f := newRoleFixture(t)
	other := createBase(f.ada, f.ws.ID, "Inventory")
	for _, role := range authz.Roles {
		bot, rec := f.tokenClient(f.members[role], "inventory only", api.TokenGrant{
			WorkspaceID: f.ws.ID, BaseIDs: []uuid.UUID{other.ID}, Capabilities: []string{"read", "records", "schema", "delete"}})
		for _, rc := range roleCases {
			rec.reset()
			r := rc.do(f, bot)
			switch reachOf(rec.paths) {
			case reachBase:
				if r.status != http.StatusNotFound {
					t.Errorf("%s as %s: status %d, want 404 for a base outside the token: %s", rc.op, role, r.status, r.body)
				}
			case reachShell:
				if r.status != http.StatusOK {
					t.Errorf("%s as %s: the shell read answered %d: %s", rc.op, role, r.status, r.body)
				}
			default:
				if r.status != http.StatusForbidden {
					t.Errorf("%s as %s: status %d, want 403 for a workspace-level action: %s", rc.op, role, r.status, r.body)
				}
			}
		}
	}

	// The shell shows only what the token reaches.
	bot, _ := f.tokenClient(f.ada, "inventory", api.TokenGrant{
		WorkspaceID: f.ws.ID, BaseIDs: []uuid.UUID{other.ID}, Capabilities: []string{"read"}})
	var bases []api.Base
	bot.ok(http.MethodGet, url("workspaces", f.ws.ID.String(), "bases"), nil, &bases)
	if len(bases) != 1 || bases[0].ID != other.ID {
		t.Fatalf("bases %+v, want only Inventory", bases)
	}
	var info api.WorkspaceInfo
	bot.ok(http.MethodGet, url("workspaces", f.ws.ID.String()), nil, &info)
	if len(info.Capabilities) != 1 || info.Capabilities[0] != "workspace.read" {
		t.Errorf("a base-limited token is offered %v", info.Capabilities)
	}
	// A search or export of the other base is not found either.
	bot.send(http.MethodGet, url("bases", f.base.ID.String(), "search")+"?q=First", nil).wantStatus(http.StatusNotFound)
	bot.send(http.MethodGet, url("bases", f.base.ID.String()), nil).wantStatus(http.StatusNotFound)
	bot.ok(http.MethodGet, url("bases", other.ID.String()), nil, nil)
}
