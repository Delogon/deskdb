package history

// M7-D03: deskdb.record_history is partitioned by created_at (migration
// 0082). The runtime role does not own it; its partitions come from the
// definer functions deskdb.history_partition_ensure and
// deskdb.history_partition_drop_before. A write must never depend on the
// maintenance process having made the partition of its month: the writers
// make sure it exists (Ensurer) and, should a partition still be missing,
// make it and try once more (Write).

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ensureLockTimeout bounds how long a writer waits to attach a partition.
// The attach does not wait for other writers; only a retention run that
// drops old partitions holds the parent longer.
const ensureLockTimeout = "5s"

// maxEnsureSpan is the most one call of the definer function covers.
const maxEnsureSpan = 5 * 365 * 24 * time.Hour

// Execer runs a statement: a pool, a connection or a transaction.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// EnsureRange makes the record history's partitions for [from, to) exist,
// in a transaction of its own on q (a pool), so that the partitions are
// there for any transaction that writes afterwards.
func EnsureRange(ctx context.Context, q interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}, from, to time.Time) error {
	if !to.After(from) {
		return nil
	}
	tx, err := q.Begin(ctx)
	if err != nil {
		return fmt.Errorf("history: partitions: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '"+ensureLockTimeout+"'"); err != nil {
		return fmt.Errorf("history: partitions: %w", err)
	}
	for lo := from; lo.Before(to); {
		hi := lo.Add(maxEnsureSpan)
		if hi.After(to) {
			hi = to
		}
		if _, err := tx.Exec(ctx, `SELECT deskdb.history_partition_ensure($1, $2)`, lo, hi); err != nil {
			return fmt.Errorf("history: make partitions from %s to %s: %w", lo.UTC().Format(time.DateOnly), hi.UTC().Format(time.DateOnly), err)
		}
		lo = hi
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("history: partitions: %w", err)
	}
	return nil
}

// MissingPartition reports whether err is PostgreSQL's "no partition of
// relation found for row".
func MissingPartition(err error) bool {
	var pgErr *pgconn.PgError
	// A failed check constraint names the constraint; a row without a
	// partition names none. The message may be in another language.
	return errors.As(err, &pgErr) && pgErr.Code == "23514" && pgErr.ConstraintName == ""
}

// Ensurer keeps the partitions of the current month ready for writers. It
// remembers until when partitions are known to exist, so that a write asks
// the database only when it gets near that moment.
type Ensurer struct {
	pool interface {
		Begin(ctx context.Context) (pgx.Tx, error)
	}
	now func() time.Time

	refresh sync.Mutex // held by the writer that asks the database
	mu      sync.Mutex
	until   time.Time
}

// NewEnsurer returns an Ensurer on pool.
func NewEnsurer(pool interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}) *Ensurer {
	return &Ensurer{pool: pool, now: time.Now}
}

// ensurers holds one Ensurer per pool, so that every writer of a process
// shares what is known.
var ensurers sync.Map

// For returns the Ensurer of pool.
func For(pool interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}) *Ensurer {
	if e, ok := ensurers.Load(pool); ok {
		return e.(*Ensurer)
	}
	e, _ := ensurers.LoadOrStore(pool, NewEnsurer(pool))
	return e.(*Ensurer)
}

// ensureMargin: a write's created_at is the start of its transaction, which
// may lie a little before now; the partitions are made from a day back.
const ensureMargin = 24 * time.Hour

// Now makes sure that partitions exist for the moments a write starting now
// can stamp: from a day back to a month ahead. It is cheap while they are
// known to exist.
func (e *Ensurer) Now(ctx context.Context) error {
	now := e.now()
	e.mu.Lock()
	until := e.until
	e.mu.Unlock()
	if now.Add(ensureMargin).Before(until) {
		return nil
	}
	// One writer at a time asks the database. While the partitions still
	// cover now, the others go on rather than wait for it.
	if now.Before(until) {
		if !e.refresh.TryLock() {
			return nil
		}
	} else {
		e.refresh.Lock()
	}
	defer e.refresh.Unlock()
	e.mu.Lock()
	until = e.until
	e.mu.Unlock()
	if now.Add(ensureMargin).Before(until) {
		return nil
	}
	to := now.AddDate(0, 1, 0)
	if err := EnsureRange(ctx, e.pool, now.Add(-ensureMargin), to); err != nil {
		return err
	}
	e.mu.Lock()
	e.until = to
	e.mu.Unlock()
	return nil
}

// Forget drops what the Ensurer knows, after a write found a partition
// missing (the database was restored, or a test emptied it).
func (e *Ensurer) Forget() {
	e.mu.Lock()
	e.until = time.Time{}
	e.mu.Unlock()
}

// Write runs write, which inserts into the record history inside tx, in a
// savepoint. Should it find no partition for its rows, the partitions of the
// moments around now are made outside tx and write runs once more. Writes of
// rows with other moments (a restore) call EnsureRange for their range first.
func (e *Ensurer) Write(ctx context.Context, tx pgx.Tx, write func(tx pgx.Tx) error) error {
	if err := e.Now(ctx); err != nil {
		return err
	}
	err := savepoint(ctx, tx, write)
	if err == nil || !MissingPartition(err) {
		return err
	}
	e.Forget()
	if err := e.Now(ctx); err != nil {
		return err
	}
	return savepoint(ctx, tx, write)
}

func savepoint(ctx context.Context, tx pgx.Tx, write func(tx pgx.Tx) error) error {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	if err := write(sp); err != nil {
		_ = sp.Rollback(ctx)
		return err
	}
	return sp.Commit(ctx)
}
