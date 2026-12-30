package db

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// WithinTimeout runs fn in a savepoint of tx under a statement timeout of d
// and the extra settings (each "name = value", set with SET LOCAL, such as
// "enable_seqscan = off"). It is the one place that bounds a part of a
// transaction in time.
//
// When the statement timeout cuts fn, the savepoint is rolled back (the
// transaction goes on, the settings are as they were) and timedOut is true
// with a nil error. When fn fails otherwise, the savepoint is rolled back and
// the error returned. When fn succeeds, the savepoint is released and the
// timeout and the extra settings are put back to their previous values.
//
// A shorter statement timeout that the caller already set is kept: fn then
// runs under it, and a timeout it causes is the caller's to report, so it
// comes back as an error, not as timedOut. A cancelled ctx is an error too.
func WithinTimeout(ctx context.Context, tx pgx.Tx, d time.Duration, fn func(pgx.Tx) error, settings ...string) (timedOut bool, err error) {
	var outerMs int64
	if err := tx.QueryRow(ctx, `SELECT setting::bigint FROM pg_settings WHERE name = 'statement_timeout'`).Scan(&outerMs); err != nil {
		return false, fmt.Errorf("db: read statement timeout: %w", err)
	}
	tighter := outerMs > 0 && outerMs < d.Milliseconds()
	names := make([]string, 0, len(settings)+1)
	if !tighter {
		names = append(names, "statement_timeout")
	}
	for _, s := range settings {
		names = append(names, strings.TrimSpace(strings.SplitN(s, "=", 2)[0]))
	}
	sub, err := tx.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("db: begin savepoint: %w", err)
	}
	prev := make(map[string]string, len(names))
	for _, name := range names {
		var v string
		if err := sub.QueryRow(ctx, `SELECT current_setting($1)`, name).Scan(&v); err != nil {
			_ = sub.Rollback(ctx)
			return false, fmt.Errorf("db: read %s: %w", name, err)
		}
		prev[name] = v
	}
	if !tighter {
		if _, err := sub.Exec(ctx, `SELECT set_config('statement_timeout', $1, true)`, fmt.Sprintf("%dms", max(d.Milliseconds(), 1))); err != nil {
			_ = sub.Rollback(ctx)
			return false, fmt.Errorf("db: set statement timeout: %w", err)
		}
	}
	for _, s := range settings {
		if _, err := sub.Exec(ctx, "SET LOCAL "+s); err != nil {
			_ = sub.Rollback(ctx)
			return false, fmt.Errorf("db: set %s: %w", s, err)
		}
	}
	if err := fn(sub); err != nil {
		_ = sub.Rollback(ctx)
		if !tighter && ctx.Err() == nil && IsStatementTimeout(err) {
			return true, nil
		}
		return false, err
	}
	for _, name := range names {
		if _, err := sub.Exec(ctx, `SELECT set_config($1, $2, true)`, name, prev[name]); err != nil {
			_ = sub.Rollback(ctx)
			return false, fmt.Errorf("db: restore %s: %w", name, err)
		}
	}
	if err := sub.Commit(ctx); err != nil {
		return false, fmt.Errorf("db: release savepoint: %w", err)
	}
	return false, nil
}

// KeepTimeout, passed to SetLocalTimeouts or LocalTimeoutsSQL, leaves that
// limit as it is. A duration of 0 switches the limit off.
const KeepTimeout time.Duration = -1

// LocalTimeoutsSQL returns the SET LOCAL statements that set the statement
// and lock timeouts of the current transaction, joined with "; " (one text for
// callers that send each script as it is). KeepTimeout skips a limit and 0
// switches it off. A positive duration is rounded up to whole milliseconds.
func LocalTimeoutsSQL(statement, lock time.Duration) string {
	var parts []string
	for _, l := range []struct {
		name string
		d    time.Duration
	}{{"statement_timeout", statement}, {"lock_timeout", lock}} {
		if l.d < 0 {
			continue
		}
		ms := (l.d + time.Millisecond - 1) / time.Millisecond
		parts = append(parts, fmt.Sprintf("SET LOCAL %s = %d", l.name, int64(ms)))
	}
	return strings.Join(parts, "; ")
}

// SetLocalTimeouts sets the statement and lock timeouts for the rest of the
// transaction. It is the one spelling of that: 0 means off, KeepTimeout leaves
// the limit alone.
func SetLocalTimeouts(ctx context.Context, tx pgx.Tx, statement, lock time.Duration) error {
	sql := LocalTimeoutsSQL(statement, lock)
	if sql == "" {
		return nil
	}
	_, err := tx.Exec(ctx, sql)
	return err
}

// WithLockTimeout runs fn in a savepoint of tx in which no statement waits
// longer than d for a lock. When one does, the savepoint is rolled back, which
// also gives back the locks fn took, and the error satisfies IsLockTimeout.
// When fn succeeds, its locks stay and the lock timeout is as it was.
func WithLockTimeout(ctx context.Context, tx pgx.Tx, d time.Duration, fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
		var before string
		if err := sp.QueryRow(ctx, `SELECT current_setting('lock_timeout')`).Scan(&before); err != nil {
			return err
		}
		if err := SetLocalTimeouts(ctx, sp, KeepTimeout, d); err != nil {
			return err
		}
		if err := fn(sp); err != nil {
			return err
		}
		_, err := sp.Exec(ctx, `SELECT set_config('lock_timeout', $1, true)`, before)
		return err
	})
}
