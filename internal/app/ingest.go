package app

// M7-D13: batch ingest for time-series tables (internal/timeseries/ingest).

import (
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/timeseries/ingest"
)

// ingestService is the type of App.Ingest; the alias keeps the import out of app.go.
type ingestService = ingest.Service

func (a *App) wireIngest(opts Options) {
	ingest.DefineSettings(a.Settings)
	a.Ingest = ingest.New(ingest.Options{
		Pool: opts.Pool, Tables: a.Tables, Records: a.Records, Series: a.TimeSeries, Settings: a.Settings,
		Rates: kernel.IngestRateLimits(opts.Cfg.Profile),
	})
}
