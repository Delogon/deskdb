package auditchain

import (
	"context"
	"fmt"
	"time"

	"github.com/Delogon/deskdb/internal/jobs"
)

// The job kinds and schedules of the chain. The retention job is in package
// auditlog (kind audit.prune).
const (
	BackfillKind     = "audit.backfill"
	BackfillSchedule = "audit-backfill"
	AnchorKind       = "audit.anchor"
	AnchorSchedule   = "audit-anchor"
	// The anchor is written at 00:10 UTC, the backfill checked every six hours
	// in case a row was left behind by an unfinished run.
	anchorSpec   = "10 0 * * *"
	backfillSpec = "23 */6 * * *"
)

type jobArgs struct{}

// RegisterJobs adds the backfill and the daily anchor to the queue, and queues
// the backfill now when rows wait for it. Call it while the app is built,
// before the queue starts.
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
