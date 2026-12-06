package app

// M6-A13: the OAuth 2.1 authorization server (internal/oauth, docs/OAUTH.md).
// Off until an admin turns oauth.enabled on, which needs an https public
// origin and MCP on.

import (
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/oauth"
	"github.com/Delogon/deskdb/internal/outbound"
)

// oauthServer is the type of App.OAuth; the alias keeps the import out of app.go.
type oauthServer = oauth.Server

// metadataFetchBytes is the outbound client's own cut-off for a client
// metadata document; the server reads at most 5 KiB of it.
const metadataFetchBytes = 8 << 10

func (a *App) wireOAuth(opts Options) error {
	oauth.DefineSettings(a.Settings, opts.Cfg.PublicOrigin)
	a.OAuth = oauth.New(oauth.Options{
		Pool: opts.Pool, Settings: a.Settings, PublicOrigin: opts.Cfg.PublicOrigin, Log: a.log.With("module", "oauth"),
		// Anyone on the internet chooses a client id, so its document is
		// fetched from public addresses only: the operator's allow-list of
		// private networks, meant for webhooks, does not apply here.
		Fetch: outbound.New(outbound.Config{
			Timeout: oauth.FetchTimeout, MaxResponseBytes: metadataFetchBytes, Refuse: ownHosts(opts.Cfg),
		}),
	})
	// OAuth access tokens resolve like personal tokens, through /mcp only,
	// and a 401 from /mcp points at the resource metadata while OAuth is on.
	a.Auth.SetOAuthGate(a.OAuth.Gate)
	a.MCP.SetChallenge(a.OAuth.Challenge)
	return a.OAuth.RegisterJobs(a.Jobs)
}

// routesOAuth mounts the endpoints outside the API, as /mcp is mounted, and
// the request and connection API of the consent and connected apps screens.
func (a *App) routesOAuth(s *httpx.Server) {
	a.OAuth.Register(s)
	oauth.RegisterAPI(s, a.OAuth.Handlers())
}
