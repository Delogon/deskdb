package jobs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/kernel"
)

// Problem is a job that needs a person: one waiting to retry after a failed
// attempt, or a dead one. The payload is never shown, because it can hold
// personal data such as an e-mail address.
type Problem struct {
	ID          uuid.UUID  `json:"id"`
	Kind        string     `json:"kind"`
	State       string     `json:"state" enum:"failed,dead"`
	Attempts    int        `json:"attempts"`
	MaxAttempts int        `json:"maxAttempts"`
	LastError   string     `json:"lastError"`
	RunAt       time.Time  `json:"runAt"`
	CreatedAt   time.Time  `json:"createdAt"`
	FinishedAt  *time.Time `json:"finishedAt,omitempty"`
}

// ProblemPage is one page of Problems.
type ProblemPage struct {
	Items []Problem `json:"items"`
	Total int       `json:"total"`
}

// Admin lists, retries and discards the jobs that went wrong, for the admin
// panel (docs/OPERATIONS.md). Writing the audit event is the caller's job, in
// the transaction passed to Retry and Discard.
type Admin struct{ pool *pgxpool.Pool }

// NewAdmin creates the admin view of the job table.
func NewAdmin(pool *pgxpool.Pool) *Admin { return &Admin{pool: pool} }

// Problems lists failed and dead jobs, newest first. state is "failed",
// "dead" or "" for both.
func (a *Admin) Problems(ctx context.Context, state string, limit, offset int) (ProblemPage, error) {
	if state != "" && state != StateFailed && state != StateDead {
		return ProblemPage{}, kernel.Invalid("state must be failed or dead")
	}
	page := ProblemPage{Items: []Problem{}}
	if err := a.pool.QueryRow(ctx, `
		SELECT count(*) FROM deskdb.jobs
		WHERE state IN ('failed', 'dead') AND ($1 = '' OR state = $1)`, state).Scan(&page.Total); err != nil {
		return page, fmt.Errorf("jobs: count problems: %w", err)
	}
	rows, err := a.pool.Query(ctx, `
		SELECT id, kind, state, attempts, max_attempts, COALESCE(last_error, ''), run_at, created_at, finished_at
		FROM deskdb.jobs
		WHERE state IN ('failed', 'dead') AND ($1 = '' OR state = $1)
		ORDER BY COALESCE(finished_at, run_at) DESC, id DESC
		LIMIT $2 OFFSET $3`, state, limit, offset)
	if err != nil {
		return page, fmt.Errorf("jobs: list problems: %w", err)
	}
	page.Items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Problem, error) {
		var p Problem
		err := row.Scan(&p.ID, &p.Kind, &p.State, &p.Attempts, &p.MaxAttempts, &p.LastError, &p.RunAt, &p.CreatedAt, &p.FinishedAt)
		return p, err
	})
	if err != nil {
		return page, fmt.Errorf("jobs: list problems: %w", err)
	}
	if page.Items == nil {
		page.Items = []Problem{}
	}
	return page, nil
}

// queryer is a pool or a transaction.
type queryer interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Retry puts a failed or dead job back in the queue with its attempts reset,
// to run at once. It returns the job's kind.
func (a *Admin) Retry(ctx context.Context, tx queryer, id uuid.UUID) (string, error) {
	var kind string
	err := tx.QueryRow(ctx, `
		UPDATE deskdb.jobs SET state = 'queued', attempts = 0, run_at = now(), finished_at = NULL,
			claim_token = NULL, lease_until = NULL
		WHERE id = $1 AND state IN ('failed', 'dead')
		RETURNING kind`, id).Scan(&kind)
	return kind, a.notFound(ctx, tx, id, err)
}

// Discard deletes a failed or dead job. It returns the job's kind.
func (a *Admin) Discard(ctx context.Context, tx queryer, id uuid.UUID) (string, error) {
	var kind string
	err := tx.QueryRow(ctx, `
		DELETE FROM deskdb.jobs WHERE id = $1 AND state IN ('failed', 'dead') RETURNING kind`, id).Scan(&kind)
	return kind, a.notFound(ctx, tx, id, err)
}

// notFound tells a job that does not exist from one that is not in a state
// these actions apply to.
func (a *Admin) notFound(ctx context.Context, tx queryer, id uuid.UUID, err error) error {
	if err == nil {
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("jobs: change job: %w", err)
	}
	var state string
	if tx.QueryRow(ctx, `SELECT state FROM deskdb.jobs WHERE id = $1`, id).Scan(&state) != nil {
		return kernel.NotFound("job")
	}
	return kernel.Conflict("Only a failed or dead job can be retried or discarded; this one is " + state + ".")
}
