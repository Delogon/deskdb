package app

// M6-A05: the AI provider layer (internal/ai, docs/AI.md). Nothing is
// configured by default, so this makes no outbound request.

import (
	"github.com/Delogon/deskdb/internal/ai"
	"github.com/Delogon/deskdb/internal/outbound"
)

// aiService is the type of App.AI; the alias keeps the import out of app.go.
type aiService = ai.Service

func (a *App) wireAI(opts Options) {
	ai.DefineSettings(a.Settings)
	pub, priv := ai.NewClients(outbound.Config{
		Allow:  opts.Cfg.Outbound.AllowedNetworks,
		Refuse: ownHosts(opts.Cfg),
	})
	a.AI = ai.New(ai.Options{
		Pool: opts.Pool, Settings: a.Settings, Secrets: a.Secrets, Authz: a.Authz, Alerts: a.Alerts,
		Public: pub, Private: priv,
	})
}
