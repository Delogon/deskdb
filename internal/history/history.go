// Package history names where a record write came from and keeps the record
// history within its retention.
//
// The entries themselves are written by the records package, in the
// transaction of the write they describe; see records/history.go.
package history

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/jobs"
)

// Source is what a write came through.
type Source string

// The sources a history entry can name.
const (
	SourceWeb        Source = "web"
	SourceAPI        Source = "api"
	SourceImport     Source = "import"
	SourceAutomation Source = "automation"
	SourceForm       Source = "form"
	// SourceMCP: a write made by an AI agent through /mcp (M6). The
	// record_history check allows it from migration 0061 on.
	SourceMCP Source = "mcp"
)

type sourceKey struct{}

// WithSource marks the writes made with ctx as coming from source. An import,
// an automation or an API token sets it before writing; a write that nobody
// marked came from the web app.
func WithSource(ctx context.Context, source Source) context.Context {
	return context.WithValue(ctx, sourceKey{}, source)
}

// SourceFrom returns the source ctx was marked with, or SourceWeb.
func SourceFrom(ctx context.Context) Source {
	if source, ok := ctx.Value(sourceKey{}).(Source); ok && source != "" {
		return source
	}
	return SourceWeb
}

// pruneBatch bounds how many rows one statement removes, so pruning a long
// history never holds a long lock or a large transaction.
const pruneBatch = 10_000

// Prune removes history entries older than keep and returns how many it
// removed. A keep of zero or less keeps everything.
//
// The id follows time, so the work goes along the primary key in steps of
// pruneBatch ids: the newest expired id is found once (the BRIN index on
// created_at serves that), then each step deletes a slice of the key range.
// Each step reads only its own slice, so a long backlog costs a time
// proportional to its size.
func Prune(ctx context.Context, db DB, keep time.Duration) (int64, error) {
	if keep <= 0 {
		return 0, nil
	}
	cutoff := time.Now().Add(-keep)
	var hi *int64
	if err := db.QueryRow(ctx, `SELECT max(id) FROM deskdb.record_history WHERE created_at < $1`, cutoff).Scan(&hi); err != nil {
		return 0, fmt.Errorf("history: prune: %w", err)
	}
	if hi == nil {
		return pruneChanges(ctx, db, cutoff, 0)
	}
	var total, lo int64
	for lo < *hi {
		var step *int64
		if err := db.QueryRow(ctx, `
			SELECT max(id) FROM (
				SELECT id FROM deskdb.record_history
				WHERE id > $1 AND id <= $2 ORDER BY id LIMIT $3) s`, lo, *hi, pruneBatch).Scan(&step); err != nil {
			return total, fmt.Errorf("history: prune: %w", err)
		}
		if step == nil {
			return total, nil
		}
		// created_at is checked as well: an entry inside the range that is
		// newer than the cutoff stays.
		tag, err := db.Exec(ctx, `
			DELETE FROM deskdb.record_history
			WHERE id > $1 AND id <= $2 AND created_at < $3`, lo, *step, cutoff)
		if err != nil {
			return total, fmt.Errorf("history: prune: %w", err)
		}
		total += tag.RowsAffected()
		lo = *step
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
	return pruneChanges(ctx, db, cutoff, total)
}

// pruneChanges removes the summary rows of changes whose history is gone
// (M6-A02), in steps. total is passed through.
func pruneChanges(ctx context.Context, db DB, cutoff time.Time, total int64) (int64, error) {
	for {
		tag, err := db.Exec(ctx, `
			DELETE FROM deskdb.changes WHERE id IN (
				SELECT c.id FROM deskdb.changes c
				WHERE c.created_at < $1 AND c.state <> 'running'
				  AND NOT EXISTS (SELECT 1 FROM deskdb.record_history h WHERE h.change_id = c.id)
				LIMIT $2)`, cutoff, pruneBatch)
		if err != nil {
			return total, fmt.Errorf("history: prune changes: %w", err)
		}
		if tag.RowsAffected() < pruneBatch {
			return total, nil
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
}

// DB is what Prune needs: a pool or a transaction.
type DB interface {
	jobs.DB
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// RetentionKind is the job kind that prunes the record history, and
// RetentionSchedule the name and spec of its daily schedule (03:43 UTC). A
// queue job runs in one process only, however many replicas there are.
const (
	RetentionKind     = "history.prune"
	RetentionSchedule = "history-retention"
	retentionSpec     = "43 3 * * *"
)

type retentionArgs struct{}

// RegisterRetention adds the daily retention job to the queue. It is
// registered even when keep is zero, so the schedule stays visible; the job
// then has nothing to do. Call it while the app is built, before the queue
// starts.
func RegisterRetention(q *jobs.Queue, db DB, log *slog.Logger, keep time.Duration) error {
	kind := jobs.Register(q, RetentionKind, jobs.KindOptions{MaxAttempts: 5},
		func(ctx context.Context, _ jobs.Job[retentionArgs]) error {
			if keep <= 0 {
				return jobs.Skip("DESKDB_HISTORY_RETENTION is 0: record history is kept forever")
			}
			n, err := Prune(ctx, db, keep)
			if err != nil {
				return err
			}
			if n > 0 {
				log.Info("pruned record history", "entries", n, "olderThan", keep.String())
			}
			return nil
		})
	return kind.Every(RetentionSchedule, retentionSpec, retentionArgs{})
}
