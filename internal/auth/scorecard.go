package auth

// The scorecard rows about admin accounts and API tokens (#88): admins have a
// second factor, and tokens that may see personal data are in use (M6-A21).
// TokenUse is what the AI agent rows of internal/mcp read about tokens.

import (
	"context"
	"fmt"
	"time"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/scorecard"
)

const personalIdleAfter = 30 * 24 * time.Hour

// AdminChecks is the row "admin_2fa".
func AdminChecks() []scorecard.Check {
	return []scorecard.Check{
		{
			ID: "admin_2fa", Title: "Admins have a second factor",
			Why: "An admin account without a second factor is the most valuable target on the instance.",
			Fix: scorecard.ScorecardFix{Section: "users"}, Run: checkAdmin2FA,

			TitleDE: "Admins haben einen zweiten Faktor",
			WhyDE:   "Ein Admin-Konto ohne zweiten Faktor ist das wertvollste Angriffsziel der Instanz.",
			FindingsDE: map[string]scorecard.Finding{
				"ok":      scorecard.Plain("Jeder Admin hat einen zweiten Faktor."),
				"missing": scorecard.Format("%v von %v Admins haben weder eine Authentifizierungs-App noch einen Passkey."),
			},
		},
	}
}

// AdminCounts returns the active admins and how many of them have no second
// factor: neither a confirmed authenticator app nor a passkey.
func AdminCounts(ctx context.Context, q db.Querier) (admins, without int, err error) {
	err = q.QueryRow(ctx, `
		SELECT count(*), count(*) FILTER (WHERE NOT EXISTS (
				SELECT 1 FROM deskdb.user_totp t WHERE t.user_id = u.id AND t.confirmed_at IS NOT NULL)
			AND NOT EXISTS (SELECT 1 FROM deskdb.user_passkeys p WHERE p.user_id = u.id))
		FROM deskdb.users u WHERE u.is_admin AND u.disabled_at IS NULL`).Scan(&admins, &without)
	if err != nil {
		err = fmt.Errorf("auth: count admins: %w", err)
	}
	return admins, without, err
}

func checkAdmin2FA(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	n, without, err := AdminCounts(ctx, env.Pool)
	if err != nil {
		return scorecard.Result{}, err
	}
	if without == 0 {
		return scorecard.Pass("ok", "Every admin has a second factor.")
	}
	return scorecard.Found(scorecard.StatusWarning, "missing", fmt.Sprintf("%d of %d admins have no authenticator app or passkey.", without, n), without, n)
}

// PersonalChecks is the row "personal_idle_token".
func PersonalChecks() []scorecard.Check {
	return []scorecard.Check{
		{
			ID: "personal_idle_token", Title: "Tokens that may see personal data are in use",
			Why: "A token with the capability to see personal data that has not been used for 30 days is access nobody needs. Revoke it, and create a new one when it is needed again.",
			Fix: scorecard.ScorecardFix{Section: "agents"}, Run: checkPersonalIdleToken,

			TitleDE: "Tokens, die personenbezogene Daten sehen dürfen, werden genutzt",
			WhyDE:   "Ein Token mit der Fähigkeit, personenbezogene Daten zu sehen, das 30 Tage nicht genutzt wurde, ist Zugriff, den niemand braucht. Widerrufen Sie es und legen Sie bei Bedarf ein neues an.",
			FindingsDE: map[string]scorecard.Finding{
				"none": scorecard.Plain("Jedes Token, das personenbezogene Daten sehen darf, wurde in den letzten 30 Tagen genutzt."),
				"idle": scorecard.Format("%v Token, die personenbezogene Daten sehen dürfen, wurden 30 Tage nicht genutzt. Widerrufen Sie sie."),
			},
		},
	}
}

func checkPersonalIdleToken(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	now := env.At()
	var idle int
	err := env.Pool.QueryRow(ctx, `
		SELECT count(*) FROM deskdb.api_tokens
		WHERE revoked_at IS NULL AND expires_at > $1
		  AND coalesce(last_used_at, created_at) < $2
		  AND EXISTS (SELECT 1 FROM jsonb_array_elements(grants) g WHERE g->'capabilities' ? 'personal')`,
		now, now.Add(-personalIdleAfter)).Scan(&idle)
	if err != nil {
		return scorecard.Result{}, fmt.Errorf("auth: read idle personal tokens: %w", err)
	}
	return decidePersonalIdleToken(idle)
}

// decidePersonalIdleToken judges the number of idle tokens with personal.
func decidePersonalIdleToken(idle int) (scorecard.Result, error) {
	if idle > 0 {
		return scorecard.Found(scorecard.StatusWarning, "idle", fmt.Sprintf("%d token(s) that may see personal data have not been used for 30 days. Revoke them.", idle), idle)
	}
	return scorecard.Pass("none", "Every token that may see personal data was used within the last 30 days.")
}

// TokenUse is what the token table says about AI agents (M6-A09).
type TokenUse struct {
	// MCPUsed is true when some token was last used through /mcp since the
	// time asked about.
	MCPUsed bool
	// ManageViaMCP counts working tokens with manage whose last use was through /mcp.
	ManageViaMCP int
	// IdlePower counts working tokens with schema or delete that have not
	// been used since the time asked about.
	IdlePower int
}

// ReadTokenUse reads TokenUse: whether a token was used through /mcp after
// mcpSince, and the tokens with schema or delete not used since idleSince.
func ReadTokenUse(ctx context.Context, q db.Querier, now, mcpSince, idleSince time.Time) (TokenUse, error) {
	var f TokenUse
	err := q.QueryRow(ctx, `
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
		mcpSince, now, idleSince,
	).Scan(&f.MCPUsed, &f.ManageViaMCP, &f.IdlePower)
	if err != nil {
		return TokenUse{}, fmt.Errorf("auth: read how tokens are used: %w", err)
	}
	return f, nil
}
