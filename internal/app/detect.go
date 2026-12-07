package app

// M7-D17: shape detection. The import preview and the table health sources
// that suggest a hierarchy, search by meaning and the personal data flag
// (internal/detect, docs/guide/data-shape-suggestions.md).

import (
	"context"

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
