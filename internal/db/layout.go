package db

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// LayoutVersion is the data layout this build reads and writes. It is stored
// in the database (deskdb.instance_meta) and is independent of the migration
// number: a migration changes the schema, a layout step converts data that
// stays in place, for example a file layout or a serialised format. Raise it
// only together with a step in layoutSteps.
const LayoutVersion = 3

// LayoutMigration is the migration that introduced the stored layout version.
// Data from before it has no record, which counts as layout 0.
const LayoutMigration = 34

// LayoutScope says what a layout step converts. The zero value is the whole
// database. A base restore or fork from a base archive (a snapshot) of an
// older layout runs the steps on the rows of that one base only, inside the
// restore transaction, because the rest of the database is already at the
// build's layout.
type LayoutScope struct {
	// Base is the base whose rows a step converts; uuid.Nil means every base
	// and the instance's own data.
	Base uuid.UUID
	// Schema is the PostgreSQL schema of Base.
	Schema string
}

// layoutStep converts data from layout N-1 (its index + 1 is N) to N. For the
// whole database it runs in a transaction together with the update of the
// stored version; for one base, in the restore transaction. Every step must
// handle both scopes.
type layoutStep func(ctx context.Context, tx pgx.Tx, scope LayoutScope) error

// layoutSteps[i] upgrades layout i to layout i+1. Layout 1 is the baseline.
// Layout 2 stores base tables and columns under random ids (layout_step2.go).
// Layout 3 gives the sequences, constraints, indexes and triggers of base
// tables names derived from those ids (layout_step3.go).
var layoutSteps = []layoutStep{layoutStorageNames, layoutNeutralNames}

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

// UpgradeBaseLayout converts the rows of one base, just loaded from a base
// archive written at layout from, to LayoutVersion, in tx. The stored layout
// of the database is not touched. An archive of a newer layout is an error.
// An archive without a recorded layout (from before it was recorded) is
// layout 1, like a database without the record.
func UpgradeBaseLayout(ctx context.Context, tx pgx.Tx, from int, scope LayoutScope) error {
	return upgradeBaseLayout(ctx, tx, layoutSteps, LayoutVersion, from, scope)
}

func upgradeBaseLayout(ctx context.Context, tx pgx.Tx, steps []layoutStep, target, from int, scope LayoutScope) error {
	if from > target {
		return fmt.Errorf("%w (archive layout %d, build %d)", ErrLayoutNewer, from, target)
	}
	for cur := max(from, 1); cur < target; cur++ {
		if err := steps[cur-1](ctx, tx, scope); err != nil {
			return fmt.Errorf("upgrade the base's data layout to %d: %w", cur+1, err)
		}
	}
	return nil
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
		if err := step(ctx, tx, LayoutScope{}); err != nil {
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
