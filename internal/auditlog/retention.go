package auditlog

import (
	"context"
	"log/slog"
	"time"

	"github.com/Delogon/deskdb/internal/auditchain"
	"github.com/Delogon/deskdb/internal/jobs"
)

// RetentionKind is the job kind that prunes the audit log, and
// RetentionSchedule the name and spec of its daily schedule (03:17 UTC).
const (
	RetentionKind     = "audit.prune"
	RetentionSchedule = "audit-retention"
	retentionSpec     = "17 3 * * *"
)

// DB is what Prune needs: a pool or a transaction.
type DB interface {
	jobs.DB
	auditchain.Querier
}

// Prune removes events older than keep and returns how many it removed. A
// keep of zero or less keeps everything. It removes the oldest events through
// deskdb.audit_prune (migration 0051), which leaves the pruning marker that
// keeps the chain verifiable; the runtime role has no DELETE on the table.
func Prune(ctx context.Context, db DB, keep time.Duration, now time.Time) (int64, error) {
	if keep <= 0 {
		return 0, nil
	}
	return auditchain.PruneBatches(ctx, db, now.Add(-keep))
}

type retentionArgs struct{}

// RegisterRetention adds the daily retention job to the queue. It is
// registered even when keep is zero, so that turning retention off removes
// nothing and the schedule stays visible; the job then has nothing to do.
// The job prunes through the chain, on the owner connection when the server
// has one. Call it while the app is built, before the queue starts.
func RegisterRetention(q *jobs.Queue, chain *auditchain.Chain, log *slog.Logger, keep time.Duration) error {
	kind := jobs.Register(q, RetentionKind, jobs.KindOptions{MaxAttempts: 5, ReadOnly: jobs.ReadOnlyKeep},
		func(ctx context.Context, _ jobs.Job[retentionArgs]) error {
			if keep <= 0 {
				return jobs.Skip("DESKDB_AUDIT_RETENTION is 0: audit events are kept forever")
			}
			n, err := chain.PruneBefore(ctx, time.Now().Add(-keep))
			if err != nil {
				return err
			}
			if n > 0 {
				log.Info("pruned the audit log", "events", n, "olderThan", keep.String())
			}
			return nil
		})
	return kind.Every(RetentionSchedule, retentionSpec, retentionArgs{})
}
