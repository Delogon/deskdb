package auditchain

import (
	"context"
	"fmt"
	"time"

	"github.com/Delogon/deskdb/internal/jobs"
)

// The job kinds and schedules of the chain: the backfill, the daily anchor and
// the retention that prunes through the chain.
const (
	BackfillKind      = "audit.backfill"
	BackfillSchedule  = "audit-backfill"
	RetentionKind     = "audit.prune"
	RetentionSchedule = "audit-retention"
	AnchorKind        = "audit.anchor"
	AnchorSchedule    = "audit-anchor"
	// The anchor is written at 00:10 UTC, the backfill checked every six hours
	// in case a row was left behind by an unfinished run.
	anchorSpec   = "10 0 * * *"
	backfillSpec = "23 */6 * * *"
	// Retention runs daily at 03:17 UTC.
	retentionSpec = "17 3 * * *"
)

type jobArgs struct{}

// RegisterJobs adds the backfill, the daily anchor and the daily retention to
// the queue, and queues the backfill now when rows wait for it. The retention
// job is registered even when the retention is zero, so that turning retention
// off removes nothing and the schedule stays visible; the job then has
// nothing to do. It prunes on the owner connection when the server has one.
// Call it while the app is built, before the queue starts.
func (c *Chain) RegisterJobs(ctx context.Context, q *jobs.Queue) error {
	backfill := jobs.Register(q, BackfillKind, jobs.KindOptions{
		MaxAttempts: 5, Timeout: time.Hour, Priority: -5, MaxConcurrent: 1,
	}, func(ctx context.Context, _ jobs.Job[jobArgs]) error {
		n, err := c.Backfill(ctx)
		if n > 0 {
			c.log.Info("chained the existing audit events", "events", n)
		}
		return err
	})
	if err := backfill.Every(BackfillSchedule, backfillSpec, jobArgs{}); err != nil {
		return err
	}
	anchor := jobs.Register(q, AnchorKind, jobs.KindOptions{MaxAttempts: 5},
		func(ctx context.Context, _ jobs.Job[jobArgs]) error {
			a, err := c.Anchor(ctx)
			if err != nil {
				return err
			}
			if a == nil {
				return jobs.Skip("the audit log is empty")
			}
			return nil
		})
	if err := anchor.Every(AnchorSchedule, anchorSpec, jobArgs{}); err != nil {
		return err
	}

	prune := jobs.Register(q, RetentionKind, jobs.KindOptions{MaxAttempts: 5, ReadOnly: jobs.ReadOnlyKeep},
		func(ctx context.Context, _ jobs.Job[jobArgs]) error {
			if c.keep <= 0 {
				return jobs.Skip("DESKDB_AUDIT_RETENTION is 0: audit events are kept forever")
			}
			n, err := c.PruneBefore(ctx, c.now().Add(-c.keep))
			if err != nil {
				return err
			}
			if n > 0 {
				c.log.Info("pruned the audit log", "events", n, "olderThan", c.keep.String())
			}
			return nil
		})
	if err := prune.Every(RetentionSchedule, retentionSpec, jobArgs{}); err != nil {
		return err
	}

	var waiting bool
	if err := c.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM deskdb.audit_events WHERE seq IS NULL)
		   AND NOT EXISTS (SELECT 1 FROM deskdb.jobs WHERE kind = $1 AND state IN ('queued', 'running'))`,
		BackfillKind).Scan(&waiting); err != nil {
		return fmt.Errorf("auditchain: look for rows to chain: %w", err)
	}
	if waiting {
		if _, err := backfill.Enqueue(ctx, c.pool, jobArgs{}); err != nil {
			return err
		}
	}
	return nil
}
