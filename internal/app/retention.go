package app

// M7-D14: retention of time series tables and summary tables
// (internal/timeseries/manage). The daily retention job and the summary
// refresh run in the heavy lane; an outbox consumer marks the time ranges of
// a summary dirty. docs/guide/retention-and-summaries.md describes both.

import (
	"log/slog"

	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/timeseries/manage"
)

func (a *App) wireRetention(opts Options, log *slog.Logger) error {
	o := manage.Options{
		Pool: opts.Pool, Tables: a.Tables, Engine: a.Partitions, Heavy: a.Heavy, Queue: a.Jobs,
		Log: log,
	}
	a.Retention = manage.NewRetention(o)
	a.Summaries = manage.NewSummaries(o)
	if err := a.Retention.RegisterJobs(a.Jobs); err != nil {
		return err
	}
	if err := a.Summaries.RegisterJobs(a.Jobs); err != nil {
		return err
	}
	a.Tables.SetSummaryHook(a.Summaries)
	a.Records.SetSummaries(a.Summaries)
	tablehealth.Register(a.Summaries.Source())
	tablehealth.Register(a.Retention.Source())
	tablehealth.Register(a.Retention.GrowthSource())
	return nil
}

// startSummaries subscribes the outbox consumer that marks dirty ranges.
func (a *App) startSummaries() {
	a.closers = append(a.closers, a.Relay.SubscribeDurable(a.Summaries.Collect))
}
