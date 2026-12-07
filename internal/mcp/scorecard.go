package mcp

// M6-A09: the AI agent endpoint (/mcp). Four rows. The first two are skipped
// while MCP is off; the two about tokens look at the tokens whatever the
// switch says.
//
// A token stores only how it was last used (api, mcp or cli). A token that was
// used through /mcp and then through the REST API counts as not used through
// /mcp any more, so the rows err on the side of advice, never of alarm.

import (
	"context"
	"fmt"
	"net/url"
	"time"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/scorecard"
)

const (
	agentUnusedAfter = 90 * 24 * time.Hour
	agentPowerAfter  = 30 * 24 * time.Hour
)

// ScorecardChecks are the rows about the AI agent endpoint: "agents_https",
// "agents_unused", "agents_manage" and "agents_idle_power".
func ScorecardChecks() []scorecard.Check {
	fix := scorecard.ScorecardFix{Section: "agents"}
	return []scorecard.Check{
		{
			ID: "agents_https", Title: "The AI agent endpoint is reached over HTTPS",
			Why: "An AI client sends its API token with every request. Over plain HTTP anyone on the path can read it and act as its owner.",
			Fix: scorecard.ScorecardFix{Section: "agents", Setting: "DESKDB_PUBLIC_ORIGIN"}, Run: checkAgentsHTTPS,

			TitleDE: "Der Endpunkt für KI-Agenten wird über HTTPS erreicht",
			WhyDE:   "Ein KI-Client sendet seinen API-Token mit jeder Anfrage. Über unverschlüsseltes HTTP kann jeder auf dem Weg ihn lesen und als sein Besitzer handeln.",
			FindingsDE: map[string]scorecard.Finding{
				"off":   scorecard.Plain("KI-Agenten können sich nicht verbinden: Der Schalter ist aus."),
				"https": scorecard.Format("Die öffentliche Adresse %v nutzt HTTPS, die Tokens von KI-Agenten gehen also nicht im Klartext über die Leitung."),
				"http":  scorecard.Format("KI-Agenten können sich verbinden, obwohl die öffentliche Adresse %v kein HTTPS nutzt: Ihre API-Tokens gehen im Klartext über die Leitung. Setzen Sie eine https://-Adresse oder schalten Sie den Schalter aus."),
			},
		},
		{
			ID: "agents_unused", Title: "The AI agent endpoint is in use",
			Why: "An endpoint that nobody uses is attack surface for nothing. Turn it off until you need it.",
			Fix: fix, Run: checkAgentsUnused,

			TitleDE: "Der Endpunkt für KI-Agenten wird genutzt",
			WhyDE:   "Ein Endpunkt, den niemand nutzt, ist Angriffsfläche ohne Nutzen. Schalten Sie ihn aus, bis Sie ihn brauchen.",
			FindingsDE: map[string]scorecard.Finding{
				"off":     scorecard.Plain("KI-Agenten können sich nicht verbinden: Der Schalter ist aus."),
				"used":    scorecard.Plain("Ein KI-Agent hat den Endpunkt in den letzten 90 Tagen genutzt."),
				"unknown": scorecard.Plain("Wann der Schalter eingeschaltet wurde, ist nicht bekannt, deshalb lässt sich nicht sagen, wie lange der Endpunkt ungenutzt blieb."),
				"recent":  scorecard.Plain("Der Endpunkt wurde vor weniger als 90 Tagen eingeschaltet."),
				"unused":  scorecard.Plain("Der Endpunkt für KI-Agenten ist an und seit 90 Tagen hat ihn kein Agent genutzt. Schalten Sie ihn aus, bis Sie ihn brauchen."),
			},
		},
		{
			ID: "agents_manage", Title: "No token with manage is used through the AI agent endpoint",
			Why: "Manage (members, sharing, webhooks, automations) is for scripts over REST and is ignored through /mcp. A token that has it and still connects an agent holds more than the agent needs.",
			Fix: fix, Run: checkAgentsManage,

			TitleDE: "Kein Token mit „Verwalten“ wird über den Endpunkt für KI-Agenten genutzt",
			WhyDE:   "„Verwalten“ (Mitglieder, Freigaben, Webhooks, Automatisierungen) ist für Skripte über REST gedacht und wird über /mcp ignoriert. Ein Token, das es hat und trotzdem einen Agenten anbindet, kann mehr als der Agent braucht.",
			FindingsDE: map[string]scorecard.Finding{
				"none":   scorecard.Plain("Kein Token mit „Verwalten“ wurde über den Endpunkt für KI-Agenten genutzt."),
				"manage": scorecard.Format("%v Token mit „Verwalten“ wurden zuletzt über den Endpunkt für KI-Agenten genutzt. „Verwalten“ wird dort ignoriert, aber ein Agent sollte einen Token bekommen, der im Dialog „KI-Agent verbinden“ für ihn angelegt wurde."),
			},
		},
		{
			ID: "agents_idle_power", Title: "Tokens that change tables or delete are in use",
			Why: "A token that can change tables and fields or delete and has not been used for 30 days is power nobody needs. Revoke it, and create a new one when it is needed again.",
			Fix: fix, Run: checkAgentsIdlePower,

			TitleDE: "Tokens, die Tabellen ändern oder löschen, werden genutzt",
			WhyDE:   "Ein Token, das Tabellen und Felder ändern oder löschen darf und 30 Tage nicht genutzt wurde, ist Macht, die niemand braucht. Widerrufen Sie es und legen Sie bei Bedarf ein neues an.",
			FindingsDE: map[string]scorecard.Finding{
				"none": scorecard.Plain("Jeder Token, der Tabellen ändern oder löschen darf, wurde in den letzten 30 Tagen genutzt."),
				"idle": scorecard.Format("%v Token, die Tabellen ändern oder löschen dürfen, wurden 30 Tage nicht genutzt. Widerrufen Sie sie."),
			},
		},
	}
}

// agentsOn reads the switch. The second result is false when the settings
// cannot be read, which a check treats as "not on".
func agentsOn(ctx context.Context, env *scorecard.CheckEnv) (bool, error) {
	if env.Settings == nil {
		return false, nil
	}
	return env.Settings.Bool(ctx, KeyEnabled)
}

func checkAgentsHTTPS(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	on, err := agentsOn(ctx, env)
	if err != nil {
		return scorecard.Result{}, err
	}
	if !on {
		return scorecard.Found(scorecard.StatusSkipped, "off", "AI agents cannot connect: the switch is off.")
	}
	return decideAgentsHTTPS(env.Cfg.PublicOrigin)
}

func decideAgentsHTTPS(origin string) (scorecard.Result, error) {
	u, err := url.Parse(origin)
	if err == nil && u.Scheme == "https" && u.Host != "" {
		return scorecard.Pass("https", "The public address "+origin+" is HTTPS, so tokens of AI agents are not sent in the clear.", origin)
	}
	return scorecard.Found(scorecard.StatusFailing, "http", "AI agents can connect while the public address "+origin+" is not HTTPS: their API tokens travel in the clear. Set an https:// public address or turn the switch off.", origin)
}

func checkAgentsUnused(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	on, err := agentsOn(ctx, env)
	if err != nil {
		return scorecard.Result{}, err
	}
	if !on {
		return scorecard.Found(scorecard.StatusSkipped, "off", "AI agents cannot connect: the switch is off.")
	}
	now := env.At()
	f, err := tokenUse(ctx, env, now)
	if err != nil {
		return scorecard.Result{}, err
	}
	since, known, err := env.Settings.ChangedAt(ctx, KeyEnabled)
	if err != nil {
		return scorecard.Result{}, err
	}
	return decideAgentsUnused(f, since, known, now)
}

func decideAgentsUnused(f auth.TokenUse, since time.Time, known bool, now time.Time) (scorecard.Result, error) {
	if f.MCPUsed {
		return scorecard.Pass("used", "An AI agent used the endpoint within the last 90 days.")
	}
	// Without a date the switch may be younger than 90 days (the environment
	// sets it, or it was never stored): say nothing rather than guess.
	if !known {
		return scorecard.Found(scorecard.StatusSkipped, "unknown", "When the switch was turned on is not known, so the row cannot say how long the endpoint went unused.")
	}
	if now.Sub(since) < agentUnusedAfter {
		return scorecard.Pass("recent", "The endpoint was turned on less than 90 days ago.")
	}
	return scorecard.Found(scorecard.StatusWarning, "unused", "The AI agent endpoint is on and no agent has used it for 90 days. Turn it off until you need it.")
}

func checkAgentsManage(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	f, err := tokenUse(ctx, env, env.At())
	if err != nil {
		return scorecard.Result{}, err
	}
	return decideAgentsManage(f)
}

func decideAgentsManage(f auth.TokenUse) (scorecard.Result, error) {
	if f.ManageViaMCP > 0 {
		return scorecard.Found(scorecard.StatusWarning, "manage", fmt.Sprintf("%d token(s) with manage were last used through the AI agent endpoint. Manage is ignored there, but an agent should get a token made for it in the Connect an AI agent dialog.", f.ManageViaMCP), f.ManageViaMCP)
	}
	return scorecard.Pass("none", "No token with manage was used through the AI agent endpoint.")
}

func checkAgentsIdlePower(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	f, err := tokenUse(ctx, env, env.At())
	if err != nil {
		return scorecard.Result{}, err
	}
	return decideAgentsIdlePower(f)
}

func decideAgentsIdlePower(f auth.TokenUse) (scorecard.Result, error) {
	if f.IdlePower > 0 {
		return scorecard.Found(scorecard.StatusWarning, "idle", fmt.Sprintf("%d token(s) that can change tables or delete have not been used for 30 days. Revoke them.", f.IdlePower), f.IdlePower)
	}
	return scorecard.Pass("none", "Every token that can change tables or delete was used within the last 30 days.")
}

// tokenUse reads how tokens were used, for the rows' time spans.
func tokenUse(ctx context.Context, env *scorecard.CheckEnv, now time.Time) (auth.TokenUse, error) {
	return auth.ReadTokenUse(ctx, env.Pool, now, now.Add(-agentUnusedAfter), now.Add(-agentPowerAfter))
}
