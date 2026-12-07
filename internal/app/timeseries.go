package app

// M7-D07: time series tables. The module makes the partitioned parent and the
// series indexes of a new time series (the tables' storage hook), the
// partitions a write needs (the records' time series), and lists the time
// series for the daily premake of the partitioning engine.

import (
	"context"

	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/timeseries/manage"
)

// timeSeriesService is the type of App.TimeSeries; the alias keeps the import
// in this file.
type timeSeriesService = manage.Service

func (a *App) wireTimeSeries(opts Options) {
	manage.DefineSettings(a.Settings)
	ts := manage.New(opts.Pool, a.Partitions, a.Settings)
	ts.UseAdvisor(a.Advisor)
	a.Tables.SetStorageHook(ts)
	a.Records.SetTimeSeries(ts)
	a.Partitions.Watch(ts.Watched)
	// A large table is not duplicated with its records (the copy holds every
	// id in memory).
	a.Tables.SetLargeCheck(func(ctx context.Context, t tables.Table) bool {
		return a.TableHealth.SizeClass(ctx, t) == tablehealth.Large
	})
	a.TimeSeries = ts
}
