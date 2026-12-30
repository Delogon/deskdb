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

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/db"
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
	// SourcePage: a write made on a page of a base (M8). The web app says so
	// with the header SourceHeader; the checks allow it from migration
	// 0119 on.
	SourcePage Source = "page"
)

// SourceHeader is the request header with which the web app says that a write
// was made on a page. Only a session is believed; a token stays api or mcp.
const SourceHeader = "DeskDB-Source"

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
// The history is partitioned by month (migration 0082): the partitions that
// lie entirely before the cutoff are dropped whole, after the audit event
// history.partitions.dropped is written in the same transaction. Inside the
// one partition the cutoff crosses, entries are deleted in steps of
// pruneBatch along the primary key (created_at, id), so pruning never holds
// a long lock or a large transaction.
func Prune(ctx context.Context, pool DB, keep time.Duration) (int64, error) {
	if keep <= 0 {
		return 0, nil
	}
	cutoff := time.Now().Add(-keep)
	total, err := dropPartitions(ctx, pool, cutoff)
	if err != nil {
		return 0, err
	}
	for {
		tag, err := pool.Exec(ctx, `
			DELETE FROM deskdb.record_history WHERE (created_at, id) IN (
				SELECT created_at, id FROM deskdb.record_history
				WHERE created_at < $1 ORDER BY created_at, id LIMIT $2)`, cutoff, pruneBatch)
		if err != nil {
			return total, fmt.Errorf("history: prune: %w", err)
		}
		total += tag.RowsAffected()
		if tag.RowsAffected() < pruneBatch {
			break
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
	return pruneChanges(ctx, pool, cutoff, total)
}

// dropPartitions drops the partitions of the history that lie entirely
// before cutoff and returns how many entries they held.
func dropPartitions(ctx context.Context, pool DB, cutoff time.Time) (int64, error) {
	type part struct {
		Name    string    `json:"name"`
		From    time.Time `json:"from"`
		To      time.Time `json:"to"`
		Entries int64     `json:"entries"`
	}
	var total int64
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		// Counting whole partitions can take longer than a request may; the
		// drops themselves wait at most lock_timeout for the parent.
		if err := db.SetLocalTimeouts(ctx, tx, 0, 30*time.Second); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			SELECT name, from_ts, to_ts FROM deskdb.partition_list('deskdb.record_history'::regclass, 'timestamptz')
			WHERE to_ts <= $1 AND isfinite(from_ts) ORDER BY from_ts`, cutoff)
		if err != nil {
			return err
		}
		parts, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (part, error) {
			var p part
			return p, r.Scan(&p.Name, &p.From, &p.To)
		})
		if err != nil || len(parts) == 0 {
			return err
		}
		var entries int64
		for i := range parts {
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM deskdb.record_history WHERE created_at >= $1 AND created_at < $2`,
				parts[i].From, parts[i].To).Scan(&parts[i].Entries); err != nil {
				return err
			}
			entries += parts[i].Entries
		}
		if err := audit.Record(ctx, tx, audit.Entry{
			Action: audit.HistoryPartitionsDropped, ObjectType: "record_history", ObjectID: "record_history",
			Details: map[string]any{"cutoff": cutoff.UTC(), "partitions": parts, "entries": entries},
		}); err != nil {
			return err
		}
		var dropped int64
		if err := tx.QueryRow(ctx, `SELECT coalesce(sum(rows), 0)::bigint FROM deskdb.history_partition_drop_before($1)`, cutoff).Scan(&dropped); err != nil {
			return err
		}
		total = dropped
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("history: drop old partitions: %w", err)
	}
	return total, nil
}

// pruneChanges removes the summary rows of changes whose history is gone
// (M6-A02), in steps. total is passed through.
func pruneChanges(ctx context.Context, pool DB, cutoff time.Time, total int64) (int64, error) {
	for {
		tag, err := pool.Exec(ctx, `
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

// DB is what Prune needs: a pool (or a connection or a transaction, whose
// Begin makes a savepoint).
type DB interface {
	jobs.DB
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Begin(ctx context.Context) (pgx.Tx, error)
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
func RegisterRetention(q *jobs.Queue, pool DB, log *slog.Logger, keep time.Duration) error {
	kind := jobs.Register(q, RetentionKind, jobs.KindOptions{MaxAttempts: 5, ReadOnly: jobs.ReadOnlyKeep},
		func(ctx context.Context, _ jobs.Job[retentionArgs]) error {
			if keep <= 0 {
				return jobs.Skip("DESKDB_HISTORY_RETENTION is 0: record history is kept forever")
			}
			n, err := Prune(ctx, pool, keep)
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
