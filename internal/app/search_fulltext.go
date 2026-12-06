package app

// M7-D09: the full-text index of large tables. Search compares words on a
// table that has a ready index per text field; the advisor builds the indexes
// and the health service says which tables are large.

import (
	"log/slog"

	"github.com/Delogon/deskdb/internal/search"
	"github.com/Delogon/deskdb/internal/tablehealth"
)

func (a *App) wireFullText(opts Options, log *slog.Logger) error {
	ft, err := search.NewFullText(search.FullTextOptions{
		Pool: opts.Pool, Tables: a.Tables, Indexes: a.Advisor, Sizer: a.TableHealth,
		Settings: a.Settings, Queue: a.Jobs, Log: log,
	})
	if err != nil {
		return err
	}
	a.FullText = ft
	a.Search.SetFullText(ft)
	a.Records.SetWordSearch(ft)
	tablehealth.Register(ft.Source())
	return nil
}
