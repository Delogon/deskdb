package app

// M7-D17: shape detection. The import preview and the table health sources
// that suggest a hierarchy, search by meaning and the personal data flag
// (internal/detect, docs/guide/data-shape-suggestions.md).

import (
	"context"
	"log/slog"

	"github.com/Delogon/deskdb/internal/detect/health"
)

func (a *App) wireDetect(opts Options) error {
	health.Register(health.Deps{
		Pool: opts.Pool, Tables: a.Tables,
		VectorReady: func() bool { return a.PgExt != nil && a.PgExt.VectorReady() },
		ProviderReady: func(ctx context.Context) bool {
			if a.AI == nil {
				return false
			}
			ok, err := a.AI.Configured(ctx)
			return err == nil && ok
		},
	})
	return nil
}

// M8-P19: suggested automations from the record history.
func (a *App) wireAutomationSuggestions(opts Options, log *slog.Logger) error {
	s, err := health.NewAutomations(health.AutomationsDeps{
		Pool: opts.Pool, Tables: a.Tables, Records: a.Records, Authz: a.Authz, Automations: a.Automations,
		Profile: a.cfg.Profile, Queue: a.Jobs, Log: log,
	})
	a.AutomationSuggestions = s
	return err
}
