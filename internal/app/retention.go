package app

// M7-D14: retention of time-series tables and summary tables
// (internal/timeseries/manage). The daily retention job and the summary
// refresh run in the heavy lane; an outbox consumer marks the time ranges of
// a summary dirty. docs/guide/retention-and-summaries.md describes both.

import (
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/timeseries/manage"
)

// retentionService and summaryService are the types of App.Retention and
// App.Summaries.
type (
	retentionService = manage.Retention
	summaryService   = manage.Summaries
)

func (a *App) wireRetention(opts Options) error {
	o := manage.Options{
		Pool: opts.Pool, Tables: a.Tables, Engine: a.Partitions, Heavy: a.Heavy, Queue: a.Jobs,
		Log: a.log.With("module", "retention"),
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
	a.unsubscribe = append(a.unsubscribe, a.Relay.SubscribeDurable(a.Summaries.Collect))
}

func (a *App) registerRetention(s *httpx.Server) {
	a.Retention.Register(s)
	a.Summaries.Register(s)
}
