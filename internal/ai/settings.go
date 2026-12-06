package ai

import (
	"net/url"
	"strings"

	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/settings"
)

// The instance settings of the AI provider. They are changed only through
// the AI section of the admin panel (PUT /admin/ai), which checks them
// together with the API key. The key itself is not a setting: it is sealed
// in deskdb.ai_secret.
const (
	KeyEndpoint = "ai.endpoint"
	KeyModel    = "ai.model"
	KeyEmbed    = "ai.embedding_model"
	KeyBudget   = "ai.monthly_token_budget"
	KeyRedact   = "ai.redact"
	// KeyPrivateHost is the one host of a private or loopback endpoint that
	// the admin confirmed. Empty: none.
	KeyPrivateHost = "ai.private_host"
)

// DefineSettings declares the AI settings on the store. Nothing is set by
// default, so no outbound request is made until an admin configures a
// provider.
func DefineSettings(s *settings.Store) {
	define := func(d settings.Def) {
		d.Owner = "ai"
		s.Define(d)
	}
	define(settings.Def{
		Key: KeyEndpoint, Kind: settings.KindString, Default: "", Check: cleanEndpoint,
		Description: "The base address of an OpenAI-compatible endpoint, such as https://api.openai.com/v1 or http://localhost:11434/v1. Empty: AI features are off.",
	})
	define(settings.Def{
		Key: KeyModel, Kind: settings.KindString, Default: "", Check: cleanModel,
		Description: "The chat model the features use, such as gpt-4o-mini or llama3.1.",
	})
	define(settings.Def{
		Key: KeyEmbed, Kind: settings.KindString, Default: "", Check: cleanModel,
		Description: "The embedding model, such as text-embedding-3-small. Empty: no embeddings.",
	})
	define(settings.Def{
		Key: KeyBudget, Kind: settings.KindInt, Default: int64(0), Min: 0, Max: 1 << 50,
		Description: "Most tokens (input and output) one workspace may use per calendar month. 0 is unlimited. A workspace may set a lower budget of its own.",
	})
	define(settings.Def{
		Key: KeyRedact, Kind: settings.KindBool, Default: true,
		Description: "Replace e-mail addresses, phone numbers, IBAN-like strings and digit runs of nine or more with placeholders before text leaves the instance.",
	})
	define(settings.Def{
		Key: KeyPrivateHost, Kind: settings.KindString, Default: "", Check: cleanHost,
		Description: "The host of a private or loopback endpoint that an admin confirmed may be called.",
	})
}

func cleanModel(v any) (any, error) {
	m, _ := v.(string)
	m = strings.TrimSpace(m)
	if len(m) > 200 || strings.ContainsAny(m, " \t\r\n") {
		return nil, kernel.Invalid("A model name has no spaces and at most 200 characters.")
	}
	return m, nil
}

func cleanHost(v any) (any, error) {
	h, _ := v.(string)
	return strings.ToLower(strings.TrimSpace(h)), nil
}

// cleanEndpoint accepts an http or https address without credentials,
// query or fragment, and returns it without a trailing slash.
func cleanEndpoint(v any) (any, error) {
	raw, _ := v.(string)
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := ParseEndpoint(raw)
	if err != nil {
		return nil, err
	}
	return u.String(), nil
}

// ParseEndpoint validates an endpoint address and normalises it: an address
// without a path gets /v1, because that is where the dialect lives.
func ParseEndpoint(raw string) (*url.URL, error) {
	bad := kernel.Invalid("Enter the address of the endpoint, such as https://api.openai.com/v1.")
	if len(raw) > 500 || strings.ContainsAny(raw, " \t\r\n") {
		return nil, bad
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, bad
	}
	if u.User != nil {
		return nil, kernel.Invalid("Do not put a user name or key in the address; enter the API key in its own field.")
	}
	if u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return nil, bad
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if u.Path == "" {
		u.Path = "/v1"
	}
	u.RawPath = ""
	return u, nil
}
