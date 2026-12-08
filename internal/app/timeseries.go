package app

// M7-D07: time series tables. The module makes the partitioned parent and the
// series indexes of a new time series (the tables' storage hook), the
// partitions a write needs (the records' time series), and lists the time
// series for the daily premake of the partitioning engine.

import (
	"github.com/Delogon/deskdb/internal/timeseries/manage"
)

// wireTimeSeries connects the module, which is built with the core data
// because tables and records take it in their Options.
func (a *App) wireTimeSeries() {
	manage.DefineSettings(a.Settings)
	a.TimeSeries.UseAdvisor(a.Advisor)
	a.Partitions.Watch(a.TimeSeries.Watched)
	// A large table is not duplicated with its records (the copy holds every
	// id in memory).
	a.Tables.SetSizer(a.TableHealth)
}
