package app

// M7-D08: large-table mode (internal/largetable): counts and groups of large
// tables, the list timeout, edits and deletes over a filter, a table's own
// history retention.

import (
	"github.com/Delogon/deskdb/internal/largetable"
)

// largeTableService is the type of App.LargeTable; the alias keeps the import out of app.go.
type largeTableService = largetable.Service

func (a *App) wireLargeTable(opts Options) error {
	largetable.DefineSettings(a.Settings)
	svc, err := largetable.New(largetable.Options{
		Pool: opts.Pool, Tables: a.Tables, Authz: a.Authz, Health: a.TableHealth, Settings: a.Settings,
		Queue: a.Jobs, Log: a.log.With("module", "largetable"), GlobalKeep: opts.Cfg.HistoryRetention,
	})
	if err != nil {
		return err
	}
	a.LargeTable = svc
	a.Records.SetLargeMode(svc)
	a.Records.SetTableHistoryKeep(svc.KeepDays)
	a.Records.RegisterBulkJob(a.Jobs)
	return nil
}
