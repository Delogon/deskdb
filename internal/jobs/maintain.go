package jobs

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// syncSchedules writes this process's schedules. A schedule whose spec did not
// change keeps its next run, which is what lets it survive restarts. Schedules
// no longer defined anywhere in the code are removed. A process with a claim
// filter (SetClaimable) writes and removes only the schedules of the kinds it
// claims: the other process owns the rest, with its own configuration.
func (q *Queue) syncSchedules(ctx context.Context) error {
	now := time.Now()
	names := make([]string, 0, len(q.schedules))
	return pgx.BeginFunc(ctx, q.pool, func(tx pgx.Tx) error {
		for _, s := range q.schedules {
			if !q.owns(s.kind) {
				continue
			}
			names = append(names, s.name)
			if _, err := tx.Exec(ctx, `
				INSERT INTO deskdb.job_schedules (name, kind, spec, payload, next_run_at)
				VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (name) DO UPDATE SET
					kind = EXCLUDED.kind,
					payload = EXCLUDED.payload,
					spec = EXCLUDED.spec,
					next_run_at = CASE WHEN deskdb.job_schedules.spec = EXCLUDED.spec
						THEN deskdb.job_schedules.next_run_at ELSE EXCLUDED.next_run_at END,
					updated_at = now()`,
				s.name, s.kind, s.spec, s.payload, s.schedule.Next(now)); err != nil {
				return fmt.Errorf("jobs: register schedule %s: %w", s.name, err)
			}
		}
		rows, err := tx.Query(ctx, `SELECT name, kind FROM deskdb.job_schedules WHERE NOT (name = ANY($1))`, names)
		if err != nil {
			return fmt.Errorf("jobs: list old schedules: %w", err)
		}
		var stale []string
		for rows.Next() {
			var name, kind string
			if err := rows.Scan(&name, &kind); err != nil {
				rows.Close()
				return err
			}
			if q.owns(kind) {
				stale = append(stale, name)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.job_schedules WHERE name = ANY($1)`, stale); err != nil {
			return fmt.Errorf("jobs: remove old schedules: %w", err)
		}
		return nil
	})
}

// has them: jobs that ended without a worker, such as those whose lease
// expired too often, and those whose scrub failed.
func (q *Queue) scrubEnded(ctx context.Context) error {
	q.mu.Lock()
	kinds := make(map[string][]string)
	for name, entry := range q.kinds {
		if len(entry.opts.ScrubOnEnd) > 0 {
			kinds[name] = entry.opts.ScrubOnEnd
		}
	}
	q.mu.Unlock()
	for name, keys := range kinds {
		if _, err := q.pool.Exec(ctx, `
			UPDATE deskdb.jobs SET payload = payload - $2::text[]
			WHERE kind = $1 AND state IN ('done', 'skipped', 'dead') AND payload ?| $2::text[]`, name, keys); err != nil {
			return err
		}
	}
	return nil
}

// finished jobs.
func (q *Queue) maintain(ctx context.Context) {
	t := time.NewTicker(q.opts.PollInterval)
	defer t.Stop()
	for {
		if err := q.Tick(ctx); err != nil && ctx.Err() == nil {
			q.log.Warn("jobs: maintenance failed", "err", err)
		}
		q.heartbeat.Store(time.Now().UnixNano())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick runs one round of maintenance at once. The queue does this every poll
// interval; tests call it to avoid waiting.
func (q *Queue) Tick(ctx context.Context) error {
	if err := q.reclaim(ctx); err != nil {
		return fmt.Errorf("reclaim expired leases: %w", err)
	}
	if err := q.scrubEnded(ctx); err != nil {
		return fmt.Errorf("scrub finished jobs: %w", err)
	}
	if err := q.enqueueDue(ctx); err != nil {
		return fmt.Errorf("enqueue scheduled jobs: %w", err)
	}
	if time.Since(q.lastPruneAt) > time.Hour {
		if err := q.prune(ctx); err != nil {
			return fmt.Errorf("remove old jobs: %w", err)
		}
		q.lastPruneAt = time.Now()
	}
	return nil
}

// reclaim hands back jobs whose worker stopped renewing the lease, as after a
// crash. The lost attempt counts, so a job that crashes its worker every time
// ends up dead instead of looping forever.
func (q *Queue) reclaim(ctx context.Context) error {
	tag, err := q.pool.Exec(ctx, `
		UPDATE deskdb.jobs SET
			state = CASE WHEN attempts >= max_attempts THEN 'dead' ELSE 'failed' END,
			finished_at = CASE WHEN attempts >= max_attempts THEN now() END,
			last_error = 'the worker stopped before finishing (lease expired)',
			claim_token = NULL, lease_until = NULL, run_at = now()
		WHERE state = 'running' AND lease_until < now()`)
	if err == nil && tag.RowsAffected() > 0 {
		q.log.Warn("jobs: reclaimed jobs whose worker stopped", "count", tag.RowsAffected())
	}
	return err
}

// enqueueDue enqueues one run of each due schedule and moves it to its next
// time, in one transaction. A run missed while the server was down is made up
// once, not once per missed time. While an earlier run has not finished, the
// next one is not added, so a slow job never piles up.
func (q *Queue) enqueueDue(ctx context.Context) error {
	names := make([]string, 0, len(q.schedules))
	for name, s := range q.schedules {
		if q.owns(s.kind) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	return pgx.BeginFunc(ctx, q.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT name, next_run_at FROM deskdb.job_schedules
			WHERE next_run_at <= now() AND name = ANY($1)
			FOR UPDATE SKIP LOCKED`, names)
		if err != nil {
			return err
		}
		type due struct {
			name string
			at   time.Time
		}
		dues, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (due, error) {
			var d due
			return d, row.Scan(&d.name, &d.at)
		})
		if err != nil {
			return err
		}
		now := time.Now()
		for _, d := range dues {
			s := q.schedules[d.name]
			entry := q.kinds[s.kind]
			id, err := uuid.NewV7()
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO deskdb.jobs (id, kind, payload, max_attempts, schedule, priority)
				SELECT $1, $2, $3, $4, $5, $6
				WHERE NOT EXISTS (
					SELECT 1 FROM deskdb.jobs
					WHERE schedule = $5 AND state IN ('queued', 'running', 'failed'))`,
				id, s.kind, s.payload, entry.opts.MaxAttempts, s.name, entry.opts.Priority); err != nil {
				return err
			}
			next := s.schedule.Next(now)
			if _, err := tx.Exec(ctx, `
				UPDATE deskdb.job_schedules SET next_run_at = $2, last_run_at = now()
				WHERE name = $1`, s.name, next); err != nil {
				return err
			}
		}
		return nil
	})
}

func (q *Queue) prune(ctx context.Context) error {
	_, err := q.pool.Exec(ctx, `
		DELETE FROM deskdb.jobs
		WHERE (state IN ('done', 'skipped') AND finished_at < now() - $1 * interval '1 millisecond')
		   OR (state = 'dead' AND finished_at < now() - $2 * interval '1 millisecond')`,
		q.opts.KeepFinished.Milliseconds(), q.opts.KeepDead.Milliseconds())
	return err
}
