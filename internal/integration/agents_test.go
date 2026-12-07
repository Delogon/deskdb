package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/scorecard"
)

// M6-A09: the "Connect an AI agent" flow, the admin list of tokens used through
// MCP and the scorecard rows about the endpoint.

func init() {
	notInTheMatrix["getAgentStatus"] = "tells every signed-in session whether MCP is on; TestConnectAnAgentEndToEnd"
}

func agentStatus(c *client) admin.AgentStatus {
	c.t.Helper()
	var out admin.AgentStatus
	c.ok(http.MethodGet, url("agents", "status"), nil, &out)
	return out
}

func agentTokens(c *client) []admin.AgentToken {
	c.t.Helper()
	var out struct {
		Items []admin.AgentToken `json:"items"`
	}
	c.ok(http.MethodGet, adminURL("agent-tokens"), nil, &out)
	return out.Items
}

// The flow as the dialog makes it: the status says MCP is off, an admin turns it
// on, the dialog's defaults (this base, read only) make a token, the token works
// at /mcp and only for that base, and an admin sees and revokes it.
func TestConnectAnAgentEndToEnd(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Projects")
	other := createBase(ada, ws.ID, "Private")
	member := s.member(ws.ID, "agent-member@example.org", "Mia", authz.RoleEditor)

	// Everyone signed in can ask; nobody is told more than on or off.
	if st := agentStatus(member); st.Enabled {
		t.Fatal("MCP is on by default")
	}
	enableMCP(ada)
	if st := agentStatus(member); !st.Enabled {
		t.Fatal("the status does not follow the switch")
	}
	s.browser().send(http.MethodGet, url("agents", "status"), nil).wantStatus(http.StatusUnauthorized)

	// The dialog's defaults: this base, read only.
	created := createGrantToken(member, "Claude Code · Projects",
		api.TokenGrant{WorkspaceID: ws.ID, BaseIDs: []uuid.UUID{base.ID}, Capabilities: []string{"read"}})
	agent := mcpClient{t: t, s: s, token: created.Secret}
	var seen []string
	for _, row := range agent.call("deskdb_list_bases", nil)["data"].([]any) {
		seen = append(seen, row.(map[string]any)["base"].(string))
	}
	if strings.Join(seen, ",") != "Projects" {
		t.Errorf("the token sees %v, want only Projects (not %s)", seen, other.Name)
	}

	// An admin sees it with its owner and reach, and nobody else may.
	listed := agentTokens(ada)
	if len(listed) != 1 || listed[0].ID != created.Token.ID || listed[0].OwnerEmail != "agent-member@example.org" {
		t.Fatalf("admin list: %+v", listed)
	}
	g := listed[0].Grants[0]
	if g.WorkspaceName != ws.Name || g.AllBases || strings.Join(g.Bases, ",") != "Projects" || strings.Join(g.Capabilities, ",") != "read" {
		t.Errorf("grant in words: %+v", g)
	}
	member.send(http.MethodGet, adminURL("agent-tokens"), nil).refused(http.StatusNotFound, "not found")
	member.send(http.MethodDelete, adminURL("agent-tokens", created.Token.ID.String()), nil).refused(http.StatusNotFound, "not found")

	// A token that never went through /mcp is not on the list, so it cannot be revoked there.
	rest := createToken(member, "rest only", accessRead, ws.ID)
	ada.send(http.MethodDelete, adminURL("agent-tokens", rest.Token.ID.String()), nil).wantStatus(http.StatusNotFound)

	ada.send(http.MethodDelete, adminURL("agent-tokens", created.Token.ID.String()), nil).wantStatus(http.StatusNoContent)
	agent.rawPost("tools/list", nil, nil).wantStatus(http.StatusUnauthorized)
	if len(agentTokens(ada)) != 0 {
		t.Error("a revoked token is still listed")
	}
	ada.send(http.MethodDelete, adminURL("agent-tokens", created.Token.ID.String()), nil).wantStatus(http.StatusNotFound)
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = $1 AND object_id = $2 AND details->>'byAdmin' = 'true'`,
		string(audit.APITokenRevoke), created.Token.ID.String()); n != 1 {
		t.Errorf("%d admin revoke events, want 1", n)
	}
}

func agentRow(t *testing.T, c *client, id string) scorecard.ScorecardRow {
	t.Helper()
	var r admin.ScorecardReport
	c.ok(http.MethodGet, adminURL("scorecard"), nil, &r)
	row := scorecardRow(r, id)
	if row.ID == "" {
		t.Fatalf("no scorecard row %s", id)
	}
	return row
}

func TestAgentScorecardRows(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	ctx := context.Background()

	// Off: the rows about the endpoint have nothing to say; the token rows pass.
	for _, id := range []string{"agents_https", "agents_unused"} {
		if r := agentRow(t, ada, id); r.Status != scorecard.StatusSkipped {
			t.Errorf("%s with MCP off: %s", id, r.Status)
		}
	}
	for _, id := range []string{"agents_manage", "agents_idle_power"} {
		if r := agentRow(t, ada, id); r.Status != scorecard.StatusPass {
			t.Errorf("%s with no token: %s", id, r.Status)
		}
	}

	// On, over plain HTTP (the test server): a failure. Just switched on: no advice yet.
	enableMCP(ada)
	if r := agentRow(t, ada, "agents_https"); r.Status != scorecard.StatusFailing || r.Code != "http" {
		t.Errorf("agents_https: %+v", r)
	}
	if r := agentRow(t, ada, "agents_unused"); r.Status != scorecard.StatusPass || r.Code != "recent" {
		t.Errorf("agents_unused when new: %+v", r)
	}

	// On for 100 days and never used: advice to turn it off. A use clears it.
	if _, err := s.owner().Exec(ctx, `UPDATE deskdb.instance_settings SET updated_at = now() - interval '100 days' WHERE key = 'mcp.enabled'`); err != nil {
		t.Fatal(err)
	}
	if r := agentRow(t, ada, "agents_unused"); r.Status != scorecard.StatusWarning || r.Code != "unused" {
		t.Errorf("agents_unused after 100 days: %+v", r)
	}
	// The same token through the API does not count as MCP use.
	plain := createToken(ada, "plain", accessRead, ws.ID)
	s.withToken(plain.Secret).send(http.MethodGet, url("workspaces"), nil).wantStatus(http.StatusOK)
	if r := agentRow(t, ada, "agents_unused"); r.Status != scorecard.StatusWarning {
		t.Errorf("agents_unused after an API use: %+v", r)
	}
	agent := mcpClient{t: t, s: s, token: createToken(ada, "agent", accessRead, ws.ID).Secret}
	agent.call("deskdb_list_bases", nil)
	if r := agentRow(t, ada, "agents_unused"); r.Status != scorecard.StatusPass || r.Code != "used" {
		t.Errorf("agents_unused after an MCP use: %+v", r)
	}
	if r := agentRow(t, ada, "agents_manage"); r.Status != scorecard.StatusPass {
		t.Errorf("agents_manage with a read token: %+v", r)
	}

	// A token with manage that reaches /mcp (manage is ignored there) is flagged.
	manage := createGrantToken(ada, "manage", api.TokenGrant{WorkspaceID: ws.ID, Capabilities: []string{"read", "manage"}})
	mcpClient{t: t, s: s, token: manage.Secret}.call("deskdb_list_bases", nil)
	if r := agentRow(t, ada, "agents_manage"); r.Status != scorecard.StatusWarning || r.Code != "manage" {
		t.Errorf("agents_manage with a manage token used through MCP: %+v", r)
	}

	// Tokens that change tables or delete and sit unused for 30 days: advice. Use clears it.
	idle := createGrantToken(ada, "idle schema", api.TokenGrant{WorkspaceID: ws.ID, Capabilities: []string{"read", "schema"}})
	if r := agentRow(t, ada, "agents_idle_power"); r.Status != scorecard.StatusPass {
		t.Errorf("agents_idle_power for a new token: %+v", r)
	}
	if _, err := s.owner().Exec(ctx, `UPDATE deskdb.api_tokens SET created_at = now() - interval '40 days' WHERE id = $1`, idle.Token.ID); err != nil {
		t.Fatal(err)
	}
	if r := agentRow(t, ada, "agents_idle_power"); r.Status != scorecard.StatusWarning || r.Code != "idle" {
		t.Errorf("agents_idle_power for an old unused token: %+v", r)
	}
	s.withToken(idle.Secret).send(http.MethodGet, url("workspaces"), nil).wantStatus(http.StatusOK)
	if r := agentRow(t, ada, "agents_idle_power"); r.Status != scorecard.StatusPass {
		t.Errorf("agents_idle_power after a use: %+v", r)
	}
	// A German reader gets German sentences.
	var de admin.ScorecardReport
	ada.sendWith(http.MethodGet, adminURL("scorecard"), nil, http.Header{"Accept-Language": {"de"}}).into(&de)
	if row := scorecardRow(de, "agents_https"); !strings.Contains(row.Detail, "öffentliche Adresse") {
		t.Errorf("German finding: %q", row.Detail)
	}
}
