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

	"github.com/jackc/pgx/v5/pgxpool"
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
func Prune(ctx context.Context, pool *pgxpool.Pool, keep time.Duration) (int64, error) {
	if keep <= 0 {
		return 0, nil
	}
	cutoff := time.Now().Add(-keep)
	var total int64
	for {
		tag, err := pool.Exec(ctx, `
			DELETE FROM deskdb.record_history
			WHERE id IN (
				SELECT id FROM deskdb.record_history
				WHERE created_at < $1
				ORDER BY created_at
				LIMIT $2)`, cutoff, pruneBatch)
		if err != nil {
			return total, fmt.Errorf("history: prune: %w", err)
		}
		total += tag.RowsAffected()
		if tag.RowsAffected() < pruneBatch {
			return total, nil
		}
	}
}

// RunRetention prunes the history once now and then every interval until ctx
// ends. It does nothing when keep is zero, which keeps history forever.
func RunRetention(ctx context.Context, pool *pgxpool.Pool, log *slog.Logger, keep, interval time.Duration) {
	if keep <= 0 {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if n, err := Prune(ctx, pool, keep); err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Warn("record history was not pruned", "err", err)
		} else if n > 0 {
			log.Info("pruned record history", "entries", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
