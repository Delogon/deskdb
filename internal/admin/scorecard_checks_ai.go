package admin

// M6-A05: the AI provider layer (docs/AI.md). Three rows, all quiet while no
// provider is set. Registered in builtinChecks() by aiChecks(). The setting
// keys are the ones internal/ai declares (this package cannot import it).

import (
	"context"
	"net/url"
	"strings"
)

const (
	aiKeyEndpoint    = "ai.endpoint"
	aiKeyRedact      = "ai.redact"
	aiKeyPrivateHost = "ai.private_host"
)

func aiChecks() []Check {
	fix := ScorecardFix{Section: "ai"}
	return []Check{
		{
			ID: "ai_tls", Title: "The AI provider is reached over TLS",
			Why: "Prompts and the API key travel to the AI provider. Without TLS anyone on the path can read them.",
			Fix: fix, Run: checkAITLS,
		},
		{
			ID: "ai_private_endpoint", Title: "The AI provider is on the public internet",
			Why: "A model on a private network is reachable only because an admin confirmed that host. This row is information, not a failure.",
			Fix: fix, Run: checkAIPrivate,
		},
		{
			ID: "ai_redaction", Title: "Redaction is on for a hosted AI provider",
			Why: "With redaction on, e-mail addresses, phone numbers, IBAN-like strings and long digit runs are replaced before text leaves the instance. A hosted provider sees everything that is not redacted.",
			Fix: fix, Run: checkAIRedaction,
		},
	}
}

// aiSetting reads the provider's endpoint and confirmed private host. ok is
// false when no provider is set or the settings cannot be read.
func aiSetting(ctx context.Context, env *CheckEnv) (u *url.URL, privateHost string, ok bool) {
	if env.Settings == nil {
		return nil, "", false
	}
	endpoint, err := env.Settings.String(ctx, aiKeyEndpoint)
	if err != nil || endpoint == "" {
		return nil, "", false
	}
	u, err = url.Parse(endpoint)
	if err != nil || u.Hostname() == "" {
		return nil, "", false
	}
	privateHost, _ = env.Settings.String(ctx, aiKeyPrivateHost)
	return u, strings.ToLower(privateHost), true
}

func checkAITLS(ctx context.Context, env *CheckEnv) (Result, error) {
	u, _, ok := aiSetting(ctx, env)
	if !ok {
		return res(StatusSkipped, "off", "No AI provider is set.")
	}
	if u.Scheme != "https" {
		return res(StatusWarning, "plain", "The AI provider "+u.Hostname()+" is reached over plain http: prompts and the API key can be read on the way. Use an https:// address.", u.Hostname())
	}
	return pass("ok", "The AI provider "+u.Hostname()+" is reached over TLS.", u.Hostname())
}

func checkAIPrivate(ctx context.Context, env *CheckEnv) (Result, error) {
	u, private, ok := aiSetting(ctx, env)
	if !ok {
		return res(StatusSkipped, "off", "No AI provider is set.")
	}
	if private != "" && strings.EqualFold(private, u.Hostname()) {
		return pass("confirmed", "An admin confirmed that "+u.Hostname()+", a host on a private network, may be called. Prompts stay on that network.", u.Hostname())
	}
	return pass("public", "The AI provider "+u.Hostname()+" is not on a private network.", u.Hostname())
}

func checkAIRedaction(ctx context.Context, env *CheckEnv) (Result, error) {
	u, private, ok := aiSetting(ctx, env)
	if !ok {
		return res(StatusSkipped, "off", "No AI provider is set.")
	}
	redact, err := env.Settings.Bool(ctx, aiKeyRedact)
	if err != nil {
		return Result{}, err
	}
	hosted := private == "" || !strings.EqualFold(private, u.Hostname())
	if hosted && !redact {
		return res(StatusWarning, "off_hosted", "Redaction is off while "+u.Hostname()+", a hosted AI provider, is set: e-mail addresses, phone numbers and account numbers in prompts are sent as they are. Turn redaction on unless you need them in the answers.", u.Hostname())
	}
	if !hosted {
		return pass("local", "The AI provider "+u.Hostname()+" is a model on a private network that an admin confirmed.", u.Hostname())
	}
	return pass("ok", "Redaction is on for the AI provider "+u.Hostname()+".", u.Hostname())
}
