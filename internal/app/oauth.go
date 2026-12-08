package app

// The OAuth 2.1 authorization server (internal/oauth, docs/OAUTH.md).
// Off until an admin turns oauth.enabled on, which needs an https public
// origin and MCP on.

import (
	"log/slog"

	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/oauth"
	"github.com/Delogon/deskdb/internal/outbound"
)

// metadataFetchBytes is the outbound client's own cut-off for a client
// metadata document; the server reads at most 5 KiB of it.
const metadataFetchBytes = 8 << 10

// newOAuth builds the server. It is built with accounts, because auth admits
// OAuth access tokens through its gate.
func (a *App) newOAuth(opts Options, log *slog.Logger) {
	oauth.DefineSettings(a.Settings, opts.Cfg.PublicOrigin)
	fetch := outbound.New(outbound.Config{
		Timeout: oauth.FetchTimeout, MaxResponseBytes: metadataFetchBytes, Refuse: ownHosts(opts.Cfg),
	})
	a.closers = append(a.closers, fetch.Close)
	a.OAuth = oauth.New(oauth.Options{
		Pool: opts.Pool, Settings: a.Settings, PublicOrigin: opts.Cfg.PublicOrigin, Log: log,
		// Anyone on the internet chooses a client id, so its document is
		// fetched from public addresses only: the operator's allow-list of
		// private networks, meant for webhooks, does not apply here.
		Fetch: fetch,
	})
}

// wireOAuth connects the server to the MCP endpoint: a 401 from /mcp points
// at the resource metadata while OAuth is on. It runs after wireMCP.
func (a *App) wireOAuth() error {
	a.MCP.SetChallenge(a.OAuth.Challenge)
	return a.OAuth.RegisterJobs(a.Jobs)
}

// routesOAuth mounts the endpoints outside the API, as /mcp is mounted, and
// the request and connection API of the consent and connected apps screens.
func (a *App) routesOAuth(s *httpx.Server) {
	a.OAuth.Register(s)
	oauth.RegisterAPI(s, a.OAuth.Handlers())
}
