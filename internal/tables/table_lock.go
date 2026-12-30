package tables

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/kernel"
)

// A change of a base table (a new column, a dropped index or trigger) needs
// the table for itself for a moment. PostgreSQL queues for that lock, and
// everything that wants to read or write the table queues behind the change.
// So one open transaction that read the table, such as one of a PostgreSQL
// login of a member, would stop the table for everybody. No change waits in
// that queue for long: it tries, steps back so that the others go on, asks
// for the sessions in the way to be ended, and tries again (WhenFree).

const (
	// lockAttempt bounds one wait, and so how long others stand behind it.
	lockAttempt = 2 * time.Second
	// lockPause lets those who waited behind an attempt go first.
	lockPause = 300 * time.Millisecond
	// lockGiveUp is when a change says that the table is in use.
	lockGiveUp = 30 * time.Second
)

// BusyHook is told that a change of a base waits for a lock. It asks for the
// sessions of outside programs that are in the way to be ended, and does not
// wait for that. It must not use the transaction of the change.
type BusyHook func(ctx context.Context, baseID uuid.UUID) error

// OnTableBusy adds a hook. Register before the server starts.
func (s *Service) OnTableBusy(h BusyHook) { s.busyHooks = append(s.busyHooks, h) }

// WhenFree runs fn, which takes locks on tables of the base, without a long
// wait in PostgreSQL's queue. fn runs in a savepoint and may run several
// times. The caller holds the base's schema lock (db.LockBaseSchema), as
// before every lock of a table, so that a change never waits here for a
// backup.
func (s *Service) WhenFree(ctx context.Context, tx pgx.Tx, baseID uuid.UUID, fn func(tx pgx.Tx) error) error {
	giveUp := time.Now().Add(lockGiveUp)
	for {
		err := db.WithLockTimeout(ctx, tx, lockAttempt, fn)
		if !db.IsLockTimeout(err) {
			return err
		}
		if time.Now().After(giveUp) {
			return kernel.Conflict("The table is in use and could not be changed. Try again in a moment.")
		}
		for _, h := range s.busyHooks {
			if err := h(ctx, baseID); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(lockPause):
		}
	}
}

// lockTable takes a table for this transaction alone, before a statement that
// needs it so. It costs one query when the transaction has the lock, as after
// it made the table.
func (s *Service) lockTable(ctx context.Context, tx pgx.Tx, baseID uuid.UUID, schemaName, physical string) error {
	name := sqlbuilder.Ident(schemaName, physical)
	var held bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM pg_locks WHERE pid = pg_backend_pid() AND locktype = 'relation' AND granted
		               AND relation = to_regclass($1) AND mode = 'AccessExclusiveLock')`, name).Scan(&held); err != nil || held {
		return err
	}
	return s.WhenFree(ctx, tx, baseID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "LOCK TABLE "+name+" IN ACCESS EXCLUSIVE MODE")
		return err
	})
}

func (s *Service) lockTableOf(ctx context.Context, tx pgx.Tx, t Table) error {
	return s.lockTable(ctx, tx, t.BaseID, t.SchemaName, t.PhysicalName)
}
