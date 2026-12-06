package integration

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
)

func TestTokenGrantsAreValidatedOnCreate(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Projects")
	other := createWorkspace(ada, "Elsewhere")
	foreign := createBase(ada, other.ID, "Foreign")
	editor := s.member(ws.ID, "editor@example.org", "Edda", authz.RoleEditor)

	post := func(c *client, g api.TokenGrant) response {
		return c.send(http.MethodPost, url("tokens"), api.APITokenCreate{Name: "x", ExpiresInDays: 7, Grants: []api.TokenGrant{g}})
	}
	read := []string{"read"}
	post(ada, api.TokenGrant{WorkspaceID: ws.ID, Capabilities: []string{"records"}}).refused(http.StatusUnprocessableEntity, "read")
	post(ada, api.TokenGrant{WorkspaceID: ws.ID, Capabilities: []string{"read", "root"}}).wantStatus(http.StatusUnprocessableEntity)
	post(ada, api.TokenGrant{WorkspaceID: ws.ID, BaseIDs: []uuid.UUID{base.ID}, Capabilities: []string{"read", "manage"}}).
		refused(http.StatusUnprocessableEntity, "manage")
	// An empty list of bases is not "every base".
	ada.send(http.MethodPost, url("tokens"), map[string]any{"name": "x", "expiresInDays": 7,
		"grants": []map[string]any{{"workspaceId": ws.ID, "baseIds": []string{}, "capabilities": read}}}).
		wantStatus(http.StatusUnprocessableEntity)
	// A base of another workspace, or one that does not exist, is not found.
	post(ada, api.TokenGrant{WorkspaceID: ws.ID, BaseIDs: []uuid.UUID{foreign.ID}, Capabilities: read}).refused(http.StatusNotFound, "base")
	post(ada, api.TokenGrant{WorkspaceID: ws.ID, BaseIDs: []uuid.UUID{uuid.New()}, Capabilities: read}).refused(http.StatusNotFound, "base")
	many := make([]uuid.UUID, 51)
	for i := range many {
		many[i] = uuid.New()
	}
	post(ada, api.TokenGrant{WorkspaceID: ws.ID, BaseIDs: many, Capabilities: read}).wantStatus(http.StatusUnprocessableEntity)
	// Personal data is for people who may see it themselves.
	post(editor, api.TokenGrant{WorkspaceID: ws.ID, Capabilities: []string{"read", "personal"}}).refused(http.StatusForbidden, "personal")
	if n := s.count(`SELECT count(*) FROM deskdb.api_tokens`); n != 0 {
		t.Fatalf("%d tokens from refused requests", n)
	}

	var made api.APITokenCreated
	r := post(ada, api.TokenGrant{WorkspaceID: ws.ID, BaseIDs: []uuid.UUID{base.ID, base.ID}, Capabilities: []string{"records", "read"}})
	r.wantStatus(http.StatusCreated)
	r.into(&made)
	g := made.Token.Grants
	if made.Token.Kind != "personal" || len(g) != 1 || len(g[0].BaseIDs) != 1 || !slices.Equal(g[0].Capabilities, []string{"read", "records"}) {
		t.Fatalf("the token is %+v, want one base and read, records", made.Token)
	}
	post(ada, api.TokenGrant{WorkspaceID: ws.ID, Capabilities: []string{"read", "personal"}}).wantStatus(http.StatusCreated)
}

func TestTokenEventsCarryTheGrants(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Projects")
	created := createGrantToken(ada, "Agent", api.TokenGrant{WorkspaceID: ws.ID, BaseIDs: []uuid.UUID{base.ID}, Capabilities: []string{"read", "records"}})
	ada.send(http.MethodDelete, url("tokens", created.Token.ID.String()), nil).wantStatus(http.StatusNoContent)
	for _, action := range []string{"api_token.create", "api_token.revoke"} {
		if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = $1 AND object_id = $2
			AND details->'grants'->0->>'workspaceId' = $3 AND details->'grants'->0->'baseIds'->>0 = $4
			AND details->'grants'->0->'capabilities' @> '["records"]'`,
			action, created.Token.ID.String(), ws.ID.String(), base.ID.String()); n != 1 {
			t.Errorf("%d %s events with the grants, want 1", n, action)
		}
	}
}

func TestTokenListShowsGrantsAndLastUse(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	created := createToken(ada, "Agent", accessRead, ws.ID)
	list := func() api.APIToken {
		var tokens []api.APIToken
		ada.ok(http.MethodGet, url("tokens"), nil, &tokens)
		return tokens[0]
	}
	if tk := list(); tk.LastUsedVia != "" || tk.Kind != "personal" || len(tk.Grants) != 1 {
		t.Fatalf("a new token: %+v", tk)
	}
	bot := s.withToken(created.Secret)
	bot.ok(http.MethodGet, url("workspaces"), nil, nil)
	if tk := list(); tk.LastUsedVia != "api" || tk.LastUsedAt == nil {
		t.Fatalf("after an API request: %+v", tk)
	}
	// The command-line client says who it is.
	bot.sendWith(http.MethodGet, url("workspaces"), nil, http.Header{"User-Agent": {"deskdb-cli/0.1.0"}}).wantStatus(http.StatusOK)
	if tk := list(); tk.LastUsedVia != "cli" {
		t.Fatalf("after a CLI request: %+v", tk)
	}
	// /mcp marks the request before it looks the token up.
	ctx := auth.WithChannel(context.Background(), auth.ChannelMCP)
	if _, _, err := s.app.Auth.LookupToken(ctx, created.Secret); err != nil {
		t.Fatal(err)
	}
	if tk := list(); tk.LastUsedVia != "mcp" {
		t.Fatalf("after an MCP request: %+v", tk)
	}
}

func TestRemovingAMemberTakesTheWorkspaceOutOfTheirTokens(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	second := createWorkspace(ada, "Second")
	editor := s.member(ws.ID, "editor@example.org", "Edda", authz.RoleEditor)
	editorID := userID(s, "editor@example.org")
	if _, err := s.pool.Exec(context.Background(), `INSERT INTO deskdb.memberships (workspace_id, user_id, role) VALUES ($1, $2, 'editor')`,
		second.ID, editorID); err != nil {
		t.Fatal(err)
	}

	both := createToken(editor, "both", accessRead, ws.ID, second.ID)
	only := createToken(editor, "only", accessRead, ws.ID)
	ada.send(http.MethodDelete, url("workspaces", ws.ID.String(), "members", editorID.String()), nil).wantStatus(http.StatusNoContent)

	s.withToken(only.Secret).send(http.MethodGet, url("workspaces"), nil).wantStatus(http.StatusUnauthorized)
	kept := s.withToken(both.Secret)
	var workspaces []api.WorkspaceInfo
	kept.ok(http.MethodGet, url("workspaces"), nil, &workspaces)
	if len(workspaces) != 1 || workspaces[0].ID != second.ID {
		t.Fatalf("workspaces %+v, want only the second", workspaces)
	}
	kept.send(http.MethodGet, url("workspaces", ws.ID.String()), nil).wantStatus(http.StatusNotFound)
}

func TestTrashingABaseLeavesTokensForOtherBasesValid(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	keep := createBase(ada, ws.ID, "Keep")
	doomed := createBase(ada, ws.ID, "Doomed")
	created := createGrantToken(ada, "Agent", api.TokenGrant{WorkspaceID: ws.ID, BaseIDs: []uuid.UUID{keep.ID, doomed.ID}, Capabilities: []string{"read"}})
	bot := s.withToken(created.Secret)

	ada.send(http.MethodDelete, url("bases", doomed.ID.String()), nil).wantStatus(http.StatusNoContent)
	var bases []api.Base
	bot.ok(http.MethodGet, url("workspaces", ws.ID.String(), "bases"), nil, &bases)
	if len(bases) != 1 || bases[0].ID != keep.ID {
		t.Fatalf("bases %+v, want Keep", bases)
	}
	bot.ok(http.MethodGet, url("bases", keep.ID.String()), nil, nil)
	bot.send(http.MethodGet, url("bases", doomed.ID.String()), nil).wantStatus(http.StatusNotFound)
}

func TestBaseLimitedTokenRealtimeAndAuditLog(t *testing.T) {
	f := newRoleFixture(t)
	other := createBase(f.ada, f.ws.ID, "Inventory")
	otherTable := createTable(f.ada, other.ID, "Stock")
	secret := createGrantToken(f.ada, "Inventory only",
		api.TokenGrant{WorkspaceID: f.ws.ID, BaseIDs: []uuid.UUID{other.ID}, Capabilities: []string{"read"}}).Secret

	// Realtime: a table of another base is not found, one of the token's is followed.
	conn := openLive(t, f.s, tokenTicket(t, f.s, secret))
	conn.expect(api.MsgReady)
	conn.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: api.ResourceTable, ID: f.table.ID.String()})
	if m := conn.expectAnswer(); m.Type != api.MsgError || m.Code != api.CodeNotFound {
		t.Fatalf("subscribing to a table of another base: %+v", m)
	}
	conn.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: api.ResourceTable, ID: otherTable.ID.String()})
	if m := conn.expectAnswer(); m.Type != api.MsgSubscribed {
		t.Fatalf("subscribing to a table of the token's base: %+v", m)
	}
	conn.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: api.ResourceBase, ID: f.base.ID.String()})
	if m := conn.expectAnswer(); m.Type != api.MsgError {
		t.Fatalf("subscribing to another base: %+v", m)
	}

	// The audit log is not for a token limited to bases, and nobody can ask
	// it for the other base.
	bot := f.s.withToken(secret)
	bot.send(http.MethodGet, url("workspaces", f.ws.ID.String(), "audit"), nil).wantStatus(http.StatusForbidden)
	for _, path := range []string{
		url("bases", f.base.ID.String(), "tables"), url("tables", f.table.ID.String()),
		url("bases", f.base.ID.String(), "overview"), url("bases", f.base.ID.String(), "snapshots"),
	} {
		if r := bot.send(http.MethodGet, path, nil); r.status != http.StatusNotFound {
			t.Errorf("GET %s: status %d, want 404: %s", path, r.status, r.body)
		}
	}
}
