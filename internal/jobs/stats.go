package jobs

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// Counts returns how many jobs are in each unfinished state, and in dead.
func Counts(ctx context.Context, db interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}) (map[string]int64, error) {
	rows, err := db.Query(ctx, `
		SELECT state, count(*) FROM deskdb.jobs
		WHERE state IN ('queued', 'running', 'failed', 'dead')
		GROUP BY state`)
	if err != nil {
		return nil, err
	}
	out := map[string]int64{StateQueued: 0, StateRunning: 0, StateFailed: 0, StateDead: 0}
	for rows.Next() {
		var state string
		var n int64
		if err := rows.Scan(&state, &n); err != nil {
			rows.Close()
			return nil, err
		}
		out[state] = n
	}
	return out, rows.Err()
}

// Heartbeat is when the queue's maintenance loop last ran, which it does every
// poll interval while the queue works. The zero time means the queue has not
// started. /readyz reads it (docs/OPERATIONS.md).
func (q *Queue) Heartbeat() time.Time {
	n := q.heartbeat.Load()
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n)
}

// PollInterval is how often the queue looks for work and runs maintenance.
func (q *Queue) PollInterval() time.Duration { return q.opts.PollInterval }

// Kinds lists the registered job kinds, sorted.
func (q *Queue) Kinds() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	return slices.Sorted(maps.Keys(q.kinds))
}

// KindCount is how many jobs of one kind are in one state.
type KindCount struct {
	Kind  string `json:"kind"`
	State string `json:"state"`
	Count int64  `json:"count"`
}

// CountsByKind returns how many jobs there are of each kind and state.
func CountsByKind(ctx context.Context, db interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}) ([]KindCount, error) {
	rows, err := db.Query(ctx, `
		SELECT kind, state, count(*) FROM deskdb.jobs GROUP BY kind, state ORDER BY kind, state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []KindCount
	for rows.Next() {
		var c KindCount
		if err := rows.Scan(&c.Kind, &c.State, &c.Count); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
