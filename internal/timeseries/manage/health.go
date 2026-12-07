package manage

// M7-D14: table health sources: summary.behind, retention.next_run and
// disk.timeseries_growth. Findings hold numbers and times, never a value.

import (
	"context"
	"errors"
	"time"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/tablehealth"
)

type unapplied struct{}

func (unapplied) Apply(context.Context, auth.Actor, tablehealth.Finding) error {
	return errors.New("timeseries: this finding has no action")
}

type summarySource struct {
	unapplied
	s *Summaries
}

// Source is the health source of summary tables.
func (s *Summaries) Source() tablehealth.Source { return summarySource{s: s} }

func (summarySource) Kind() string { return "summary" }

func (src summarySource) Findings(ctx context.Context, snap tablehealth.Snapshot) []tablehealth.Finding {
	if !snap.Table.IsSummary() {
		return nil
	}
	x, err := src.s.Get(ctx, snap.Table.ID)
	if err != nil || (x.State == "current" && x.Pending == 0) {
		return nil
	}
	sev := tablehealth.Info
	if x.State == "failed" {
		sev = tablehealth.Attention
	}
	ev := map[string]any{"state": x.State, "pendingRanges": x.Pending}
	if x.CurrentUpTo != nil {
		ev["currentUpTo"] = *x.CurrentUpTo
	}
	if x.Error != "" {
		ev["error"] = x.Error
	}
	var oldest *time.Time
	_ = src.s.o.Pool.QueryRow(ctx, `SELECT min(from_ts) FROM deskdb.summary_dirty WHERE summary_id = $1 AND from_ts > 'epoch'`, x.TableID).Scan(&oldest)
	if oldest != nil {
		ev["oldestPending"] = *oldest
	}
	return []tablehealth.Finding{{Kind: "summary.behind", Severity: sev, BaseID: snap.Table.BaseID, TableID: snap.Table.ID, Evidence: ev}}
}

type retentionSource struct {
	unapplied
	r *Retention
}

// Source is the health source of retention.
func (r *Retention) Source() tablehealth.Source { return retentionSource{r: r} }

func (retentionSource) Kind() string { return "retention" }

func (src retentionSource) Findings(ctx context.Context, snap tablehealth.Snapshot) []tablehealth.Finding {
	t := snap.Table
	if !t.IsTimeSeries() || t.Storage.RetentionDays == nil {
		return nil
	}
	p, err := src.r.preview(ctx, t, *t.Storage.RetentionDays)
	if err != nil || p.Partitions == 0 {
		return nil
	}
	ev := map[string]any{
		"days": p.Days, "partitions": p.Partitions, "estimatedRecords": p.EstimatedRecords, "estimatedBytes": p.EstimatedBytes,
		"from": p.From, "to": p.To, "nextRun": nextRun(src.r.now()),
	}
	return []tablehealth.Finding{{Kind: "retention.next_run", Severity: tablehealth.Info, BaseID: t.BaseID, TableID: t.ID, Evidence: ev}}
}

type growthSource struct {
	unapplied
	r *Retention
}

// GrowthSource is the health source of the size a time series settles at.
func (r *Retention) GrowthSource() tablehealth.Source { return growthSource{r: r} }

func (growthSource) Kind() string { return "disk.timeseries_growth" }

func (growthSource) Findings(_ context.Context, snap tablehealth.Snapshot) []tablehealth.Finding {
	t := snap.Table
	if !t.IsTimeSeries() || snap.Rows <= 0 || snap.GrowthPerDay <= 0 {
		return nil
	}
	perRow := float64(snap.Bytes+snap.IndexBytes) / float64(snap.Rows)
	perDay := perRow * float64(snap.GrowthPerDay)
	ev := map[string]any{"rowsPerDay": snap.GrowthPerDay, "bytesPerRow": int64(perRow), "bytesPerDay": int64(perDay)}
	f := tablehealth.Finding{Kind: "disk.timeseries_growth", BaseID: t.BaseID, TableID: t.ID, Evidence: ev}
	if t.Storage.RetentionDays == nil {
		ev["settles"] = false
		ev["bytesPerYear"] = int64(perDay * 365)
		f.Severity = tablehealth.Advice
		return []tablehealth.Finding{f}
	}
	// Records go in whole partitions: the table holds the retention plus up
	// to one partition more.
	width := map[string]int{"day": 1, "week": 7, "month": 31, "year": 366}[t.Storage.PartitionWidth]
	days := *t.Storage.RetentionDays + width
	ev["settles"] = true
	ev["retentionDays"] = *t.Storage.RetentionDays
	ev["settlesAtBytes"] = int64(perDay * float64(days))
	f.Severity = tablehealth.Info
	return []tablehealth.Finding{f}
}
