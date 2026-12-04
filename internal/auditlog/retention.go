package auditlog

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/Delogon/deskdb/internal/jobs"
)

// pruneBatch bounds how many events one statement removes, so pruning a long
// log never holds a long lock or a large transaction.
const pruneBatch = 10_000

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
}

// Prune removes events older than keep and returns how many it removed. A
// keep of zero or less keeps everything.
func Prune(ctx context.Context, db DB, keep time.Duration, now time.Time) (int64, error) {
	if keep <= 0 {
		return 0, nil
	}
	cutoff := now.Add(-keep)
	var total int64
	for {
		tag, err := db.Exec(ctx, `
			DELETE FROM deskdb.audit_events
			WHERE id IN (
				SELECT id FROM deskdb.audit_events
				WHERE created_at < $1
				ORDER BY created_at
				LIMIT $2)`, cutoff, pruneBatch)
		if err != nil {
			return total, fmt.Errorf("auditlog: prune: %w", err)
		}
		total += tag.RowsAffected()
		if tag.RowsAffected() < pruneBatch {
			return total, nil
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
}

type retentionArgs struct{}

// RegisterRetention adds the daily retention job to the queue. It is
// registered even when keep is zero, so that turning retention off removes
// nothing and the schedule stays visible; the job then has nothing to do.
// Call it while the app is built, before the queue starts.
func RegisterRetention(q *jobs.Queue, db DB, log *slog.Logger, keep time.Duration) error {
	kind := jobs.Register(q, RetentionKind, jobs.KindOptions{MaxAttempts: 5},
		func(ctx context.Context, _ jobs.Job[retentionArgs]) error {
			if keep <= 0 {
				return jobs.Skip("DESKDB_AUDIT_RETENTION is 0: audit events are kept forever")
			}
			n, err := Prune(ctx, db, keep, time.Now())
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
