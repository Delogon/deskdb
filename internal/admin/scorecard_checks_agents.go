package admin

// M6-A09: the AI agent endpoint (/mcp). Four rows. The first two are skipped
// while MCP is off; the two about tokens look at the tokens whatever the
// switch says. Registered in builtinChecks() by agentChecks().
//
// A token stores only how it was last used (api, mcp or cli). A token that was
// used through /mcp and then through the REST API counts as not used through
// /mcp any more, so the rows err on the side of advice, never of alarm.

import (
	"context"
	"fmt"
	"net/url"
	"time"
)

// agentKeyEnabled is the instance setting that opens /mcp (internal/mcp
// declares it; this package cannot import that one).
const agentKeyEnabled = "mcp.enabled"

const (
	agentUnusedAfter = 90 * 24 * time.Hour
	agentPowerAfter  = 30 * 24 * time.Hour
)

func agentChecks() []Check {
	fix := ScorecardFix{Section: "agents"}
	return []Check{
		{
			ID: "agents_https", Title: "The AI agent endpoint is reached over HTTPS",
			Why: "An AI client sends its API token with every request. Over plain HTTP anyone on the path can read it and act as its owner.",
			Fix: ScorecardFix{Section: "agents", Setting: "DESKDB_PUBLIC_ORIGIN"}, Run: checkAgentsHTTPS,
		},
		{
			ID: "agents_unused", Title: "The AI agent endpoint is in use",
			Why: "An endpoint that nobody uses is attack surface for nothing. Turn it off until you need it.",
			Fix: fix, Run: checkAgentsUnused,
		},
		{
			ID: "agents_manage", Title: "No token with manage is used through the AI agent endpoint",
			Why: "Manage (members, sharing, webhooks, automations) is for scripts over REST and is ignored through /mcp. A token that has it and still connects an agent holds more than the agent needs.",
			Fix: fix, Run: checkAgentsManage,
		},
		{
			ID: "agents_idle_power", Title: "Tokens that change tables or delete are in use",
			Why: "A token that can change tables and fields or delete and has not been used for 30 days is power nobody needs. Revoke it, and create a new one when it is needed again.",
			Fix: fix, Run: checkAgentsIdlePower,
		},
	}
}

// agentsOn reads the switch. The second result is false when the settings
// cannot be read, which a check treats as "not on".
func agentsOn(ctx context.Context, env *CheckEnv) (bool, error) {
	if env.Settings == nil {
		return false, nil
	}
	return env.Settings.Bool(ctx, agentKeyEnabled)
}

func checkAgentsHTTPS(ctx context.Context, env *CheckEnv) (Result, error) {
	on, err := agentsOn(ctx, env)
	if err != nil {
		return Result{}, err
	}
	if !on {
		return res(StatusSkipped, "off", "AI agents cannot connect: the switch is off.")
	}
	return decideAgentsHTTPS(env.Cfg.PublicOrigin)
}

func decideAgentsHTTPS(origin string) (Result, error) {
	u, err := url.Parse(origin)
	if err == nil && u.Scheme == "https" && u.Host != "" {
		return pass("https", "The public address "+origin+" is HTTPS, so tokens of AI agents are not sent in the clear.", origin)
	}
	return res(StatusFailing, "http", "AI agents can connect while the public address "+origin+" is not HTTPS: their API tokens travel in the clear. Set an https:// public address or turn the switch off.", origin)
}

// agentFacts are what the token table says.
type agentFacts struct {
	// MCPUsed is true when some token was last used through /mcp within 90 days.
	MCPUsed bool
	// ManageViaMCP counts working tokens with manage whose last use was through /mcp.
	ManageViaMCP int
	// IdlePower counts working tokens with schema or delete that have not been used for 30 days.
	IdlePower int
}

func (e *CheckEnv) agentFacts(ctx context.Context, now time.Time) (agentFacts, error) {
	var f agentFacts
	err := e.Pool.QueryRow(ctx, `
		SELECT
		  EXISTS (SELECT 1 FROM deskdb.api_tokens
		          WHERE last_used_via = 'mcp' AND last_used_at > $1),
		  (SELECT count(*) FROM deskdb.api_tokens
		   WHERE last_used_via = 'mcp' AND revoked_at IS NULL AND expires_at > $2
		     AND EXISTS (SELECT 1 FROM jsonb_array_elements(grants) g WHERE g->'capabilities' ? 'manage')),
		  (SELECT count(*) FROM deskdb.api_tokens
		   WHERE revoked_at IS NULL AND expires_at > $2
		     AND coalesce(last_used_at, created_at) < $3
		     AND EXISTS (SELECT 1 FROM jsonb_array_elements(grants) g
		                 WHERE g->'capabilities' ?| ARRAY['schema', 'delete']))`,
		now.Add(-agentUnusedAfter), now, now.Add(-agentPowerAfter),
	).Scan(&f.MCPUsed, &f.ManageViaMCP, &f.IdlePower)
	if err != nil {
		return agentFacts{}, fmt.Errorf("admin: read agent token facts: %w", err)
	}
	return f, nil
}

// agentsEnabledSince is when the switch was last changed to its stored value.
// ok is false when nothing is stored (the default, or the environment sets it).
func (e *CheckEnv) agentsEnabledSince(ctx context.Context) (since time.Time, ok bool, err error) {
	rows, err := e.Pool.Query(ctx, `SELECT updated_at FROM deskdb.instance_settings WHERE key = $1`, agentKeyEnabled)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("admin: read when MCP was enabled: %w", err)
	}
	defer rows.Close()
	if rows.Next() {
		if err := rows.Scan(&since); err != nil {
			return time.Time{}, false, fmt.Errorf("admin: read when MCP was enabled: %w", err)
		}
		ok = true
	}
	return since, ok, rows.Err()
}

func checkAgentsUnused(ctx context.Context, env *CheckEnv) (Result, error) {
	on, err := agentsOn(ctx, env)
	if err != nil {
		return Result{}, err
	}
	if !on {
		return res(StatusSkipped, "off", "AI agents cannot connect: the switch is off.")
	}
	now := env.now()
	f, err := env.agentFacts(ctx, now)
	if err != nil {
		return Result{}, err
	}
	since, known, err := env.agentsEnabledSince(ctx)
	if err != nil {
		return Result{}, err
	}
	return decideAgentsUnused(f, since, known, now)
}

func decideAgentsUnused(f agentFacts, since time.Time, known bool, now time.Time) (Result, error) {
	if f.MCPUsed {
		return pass("used", "An AI agent used the endpoint within the last 90 days.")
	}
	// Without a date the switch may be younger than 90 days (the environment
	// sets it, or it was never stored): say nothing rather than guess.
	if !known {
		return res(StatusSkipped, "unknown", "When the switch was turned on is not known, so the row cannot say how long the endpoint went unused.")
	}
	if now.Sub(since) < agentUnusedAfter {
		return pass("recent", "The endpoint was turned on less than 90 days ago.")
	}
	return res(StatusWarning, "unused", "The AI agent endpoint is on and no agent has used it for 90 days. Turn it off until you need it.")
}

func checkAgentsManage(ctx context.Context, env *CheckEnv) (Result, error) {
	f, err := env.agentFacts(ctx, env.now())
	if err != nil {
		return Result{}, err
	}
	return decideAgentsManage(f)
}

func decideAgentsManage(f agentFacts) (Result, error) {
	if f.ManageViaMCP > 0 {
		return res(StatusWarning, "manage", fmt.Sprintf("%d token(s) with manage were last used through the AI agent endpoint. Manage is ignored there, but an agent should get a token made for it in the Connect an AI agent dialog.", f.ManageViaMCP), f.ManageViaMCP)
	}
	return pass("none", "No token with manage was used through the AI agent endpoint.")
}

func checkAgentsIdlePower(ctx context.Context, env *CheckEnv) (Result, error) {
	f, err := env.agentFacts(ctx, env.now())
	if err != nil {
		return Result{}, err
	}
	return decideAgentsIdlePower(f)
}

func decideAgentsIdlePower(f agentFacts) (Result, error) {
	if f.IdlePower > 0 {
		return res(StatusWarning, "idle", fmt.Sprintf("%d token(s) that can change tables or delete have not been used for 30 days. Revoke them.", f.IdlePower), f.IdlePower)
	}
	return pass("none", "Every token that can change tables or delete was used within the last 30 days.")
}
