package app

// M8-P17: relationship suggestions. A conversion into a link creates missing
// records through the records service, and table health looks for columns
// that could be links or lookups.

import (
	"github.com/Delogon/deskdb/internal/detect/health"
	"github.com/Delogon/deskdb/internal/kernel"
)

func (a *App) wireRelations(opts Options) {
	a.Tables.SetRelationCreator(a.Records.CreateTx)
	limit := int64(1_000_000)
	if opts.Cfg.Profile != kernel.ProfileStandard {
		limit = 100_000
	}
	health.RegisterRelations(health.RelationDeps{Pool: opts.Pool, Tables: a.Tables, MaxRecords: limit, Log: a.log})
}
