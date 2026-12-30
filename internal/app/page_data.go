package app

import (
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/pages"
)

// wirePageData builds the endpoint that answers the blocks of a page (M8-P02).
func (a *App) wirePageData(pool *pgxpool.Pool, log *slog.Logger) {
	a.PageData = pages.NewData(pool, a.Pages, a.Records, pages.DefaultDataLimits(a.cfg.Profile),
		pages.NewDataMetrics(a.Metrics.Registry()), log)
}
