package db

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
)

// LayoutVersion is the data layout this build reads and writes. It is stored
// in the database (deskdb.instance_meta) and is independent of the migration
// number: a migration changes the schema, a layout step converts data that
// stays in place, for example a file layout or a serialised format. Raise it
// only together with a step in layoutSteps.
const LayoutVersion = 1

// LayoutMigration is the migration that introduced the stored layout version.
// Data from before it has no record, which counts as layout 0.
const LayoutMigration = 34

// layoutStep converts data from layout N-1 (its index + 1 is N) to N. It runs
// in a transaction together with the update of the stored version.
type layoutStep func(ctx context.Context, tx pgx.Tx) error

// layoutSteps[i] upgrades layout i to layout i+1. Layout 1 is the baseline,
// so the first step will be the one that produces layout 2.
var layoutSteps = []layoutStep{}

// ErrLayoutNewer means the database holds data of a newer layout than this
// build understands.
var ErrLayoutNewer = errors.New("the database has a newer data layout than this build understands; upgrade DeskDB")

// StoredLayout returns the layout version recorded in the database. A database
// without the record (migration 0034 not applied) has layout 0, which is the
// same data as layout 1.
func StoredLayout(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}) (int, error) {
	var present bool
	if err := q.QueryRow(ctx, `SELECT to_regclass('deskdb.instance_meta') IS NOT NULL`).Scan(&present); err != nil {
		return 0, fmt.Errorf("read the data layout: %w", err)
	}
	if !present {
		return 0, nil
	}
	var raw string
	err := q.QueryRow(ctx, `SELECT value FROM deskdb.instance_meta WHERE key = 'layout_version'`).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read the data layout: %w", err)
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("the stored data layout %q is not a number", raw)
	}
	return n, nil
}

// UpgradeLayout brings the data layout of the database up to LayoutVersion and
// returns the versions it started and ended at. It needs migration 0034. A
// newer stored layout is an error. Each step runs in its own transaction.
func UpgradeLayout(ctx context.Context, pool interface {
	Begin(ctx context.Context) (pgx.Tx, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}) (from, to int, err error) {
	return upgradeLayout(ctx, pool, layoutSteps, LayoutVersion)
}

func upgradeLayout(ctx context.Context, pool interface {
	Begin(ctx context.Context) (pgx.Tx, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, steps []layoutStep, target int) (from, to int, err error) {
	from, err = StoredLayout(ctx, pool)
	if err != nil {
		return 0, 0, err
	}
	if from > target {
		return from, from, fmt.Errorf("%w (data layout %d, build %d)", ErrLayoutNewer, from, target)
	}
	cur := max(from, 1)
	for cur < target {
		if err := runLayoutStep(ctx, pool, steps[cur-1], cur+1); err != nil {
			return from, cur, fmt.Errorf("upgrade the data layout to %d: %w", cur+1, err)
		}
		cur++
	}
	if from < 1 { // no record yet: write the baseline
		if err := runLayoutStep(ctx, pool, nil, cur); err != nil {
			return from, cur, err
		}
	}
	return from, cur, nil
}

// runLayoutStep runs step (if any) and records version in one transaction.
func runLayoutStep(ctx context.Context, pool interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}, step layoutStep, version int) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if step != nil {
		if err := step(ctx, tx); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO deskdb.instance_meta (key, value) VALUES ('layout_version', $1)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, strconv.Itoa(version)); err != nil {
		return fmt.Errorf("record the data layout: %w", err)
	}
	return tx.Commit(ctx)
}
