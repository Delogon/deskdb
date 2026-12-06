package integration

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/mcp"
)

// M6-A08: limits and safety of the MCP endpoint, against a real server.

func TestMCPHostAndOriginAreValidated(t *testing.T) {
	f := newMCPFixture(t)
	// A foreign Host (DNS rebinding) is refused, with or without a token in hand.
	req, _ := http.NewRequest(http.MethodPost, f.s.url+"/mcp", strings.NewReader(`{}`))
	req.Host = "rebind.example.net"
	req.Header.Set("Authorization", "Bearer "+f.read.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("foreign Host: status %d, want 403", resp.StatusCode)
	}
	// An Origin of another site is refused by the endpoint itself, also when
	// the browser says nothing about where the request came from.
	f.read.rawPost("tools/list", nil, http.Header{"Origin": {"https://evil.example"}}).wantStatus(http.StatusForbidden)
	// A client that sends no Origin works.
	f.read.rawPost("tools/list", nil, nil).wantStatus(http.StatusOK)
}

func TestMCPLimitsAreSettingsWithProfileDefaults(t *testing.T) {
	f := newMCPFixture(t)
	var all struct {
		Items []struct {
			Key   string `json:"key"`
			Value any    `json:"value"`
		} `json:"items"`
	}
	f.ada.ok(http.MethodGet, url("admin", "settings"), nil, &all)
	got := map[string]any{}
	for _, v := range all.Items {
		got[v.Key] = v.Value
	}
	for _, key := range []string{mcp.KeyRequestsPerMinute, mcp.KeyMaxResponseBytes, mcp.KeyAlertRefusalsPerHr} {
		if got[key] == nil {
			t.Errorf("setting %s is not declared", key)
		}
	}
	updateAdminSettings(f.ada, map[string]any{mcp.KeyRequestsPerMinute: 0}).wantStatus(http.StatusUnprocessableEntity)
	updateAdminSettings(f.ada, map[string]any{mcp.KeyMaxResponseBytes: 100}).wantStatus(http.StatusUnprocessableEntity)
}

func TestMCPRefusesATokenOverItsRequestLimit(t *testing.T) {
	f := newMCPFixture(t)
	updateAdminSettings(f.ada, map[string]any{mcp.KeyRequestsPerMinute: 4}).wantStatus(http.StatusOK)
	var refused string
	for i := 0; i < 20 && refused == ""; i++ {
		_, refused = f.read.callRaw("deskdb_list_bases", nil)
	}
	if !strings.Contains(refused, "Wait") || !strings.Contains(refused, "seconds") {
		t.Errorf("the token was not refused with a time to wait: %q", refused)
	}
	// Another token is not affected.
	f.none.call("deskdb_list_bases", nil)
}

func TestMCPActivityIsInTheTokenListAndTheAuditLogFilters(t *testing.T) {
	f := newMCPFixture(t)
	for i := 0; i < 3; i++ {
		f.read.call("deskdb_list_bases", nil)
	}
	var tokens []api.APIToken
	f.ada.ok(http.MethodGet, url("tokens"), nil, &tokens)
	var seen bool
	for _, tk := range tokens {
		if tk.Name == "read A" {
			seen = true
			if tk.Calls24h != 3 || tk.LastTool != "deskdb_list_bases" {
				t.Errorf("token list: %d calls, last tool %q", tk.Calls24h, tk.LastTool)
			}
		}
		if tk.Name == "all" && tk.Calls24h != 0 {
			t.Errorf("an unused token shows %d calls", tk.Calls24h)
		}
	}
	if !seen {
		t.Fatal("token not listed")
	}

	// The audit log filters by token and by channel.
	writer := createToken(f.ada, "writer", accessWrite, f.wsA.ID)
	createBase(f.s.withToken(writer.Secret), f.wsA.ID, "By token")
	audit := url("workspaces", f.wsA.ID.String(), "audit")
	for _, c := range []struct {
		query string
		min   int
	}{{"?token=" + writer.Token.ID.String(), 1}, {"?via=api_token", 1}} {
		page := auditPage(f.ada, f.wsA.ID, c.query)
		if len(page.Events) < c.min {
			t.Errorf("%s%s: no events", audit, c.query)
		}
		for _, e := range page.Events {
			if e.Details["viaId"] != writer.Token.ID.String() && c.query[:6] == "?token" {
				t.Errorf("an event of another token passed the token filter: %v", e.Details)
			}
		}
	}
	if page := auditPage(f.ada, f.wsA.ID, "?via=mcp"); len(page.Events) != 0 {
		t.Errorf("%d events through MCP, none was made", len(page.Events))
	}
	if page := auditPage(f.ada, f.wsA.ID, "?token="+f.read.token[:8]); len(page.Events) != 0 {
		t.Errorf("a token that did nothing has %d events", len(page.Events))
	}
}
