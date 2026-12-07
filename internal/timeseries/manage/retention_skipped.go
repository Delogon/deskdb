package manage

// M7 review C13: a retention that is skipped run after run (a summary that
// never catches up, a conversion that never ends) keeps every reading, and
// the disk fills. Each run records why it skipped a table on its heavy job
// (deskdb.heavy_jobs.phase), and the retention.skipped finding says so on
// the table once the skips have lasted more than a day.

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/tablehealth"
)

// skippedPhase starts the phase of a retention heavy job that skipped its
// table; the reason code follows.
const skippedPhase = "skipped:"

// Reason codes of a skip, as the finding's evidence names them.
const (
	SkipConverting     = "converting"
	SkipBusy           = "converting_or_backfilling"
	SkipSummaryPending = "summary_pending"
)

// skippedFor is how long skips last before they are a finding.
const skippedFor = 24 * time.Hour

// skipCode is the stable code of a skip reason.
func skipCode(reason string) string {
	switch {
	case strings.Contains(reason, "summary"):
		return SkipSummaryPending
	case strings.Contains(reason, "backfilled"):
		return SkipBusy
	default:
		return SkipConverting
	}
}

// noteSkip records on the run's heavy job that the table was skipped.
func noteSkip(p jobs.Progress, reason string) {
	if p != nil {
		p.Set(0, 0, skippedPhase+skipCode(reason))
	}
}

type skippedSource struct {
	unapplied
	r *Retention
}

// SkippedSource is the health source of retentions that were skipped for
// more than a day.
func (r *Retention) SkippedSource() tablehealth.Source { return skippedSource{r: r} }

func (skippedSource) Kind() string { return "retention.skipped" }

func (src skippedSource) Findings(ctx context.Context, snap tablehealth.Snapshot) []tablehealth.Finding {
	t := snap.Table
	if !t.IsTimeSeries() || t.Storage.RetentionDays == nil {
		return nil
	}
	// The table's latest retention runs, newest first: a month of daily runs.
	rows, err := src.r.o.Pool.Query(ctx, `
		SELECT created_at, phase FROM deskdb.heavy_jobs
		WHERE table_id = $1 AND kind = $2 AND state = 'done'
		ORDER BY id DESC LIMIT 40`, t.ID, HeavyRetention)
	if err != nil {
		return nil
	}
	type run struct {
		at    time.Time
		phase string
	}
	runs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (run, error) {
		var x run
		return x, row.Scan(&x.at, &x.phase)
	})
	if err != nil || len(runs) == 0 || !strings.HasPrefix(runs[0].phase, skippedPhase) {
		return nil
	}
	since, n := runs[0].at, 0
	for _, x := range runs {
		if !strings.HasPrefix(x.phase, skippedPhase) {
			break
		}
		since, n = x.at, n+1
	}
	if src.r.now().Sub(since) <= skippedFor {
		return nil
	}
	return []tablehealth.Finding{{
		Kind: "retention.skipped", Severity: tablehealth.Attention, BaseID: t.BaseID, TableID: t.ID,
		Evidence: map[string]any{
			"reason": strings.TrimPrefix(runs[0].phase, skippedPhase), "since": since, "runs": n,
			"days": *t.Storage.RetentionDays,
		},
	}}
}
