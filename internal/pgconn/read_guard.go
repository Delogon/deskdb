package pgconn

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/db"
)

// A read login shares DeskDB's database, so it can be in the way without
// reading anything: PostgreSQL lets every role take advisory locks, which
// DeskDB uses too, and an open transaction keeps the tables it read from
// being changed. A login can lift its own time limits, so the maintenance
// process enforces these two.

// maxReadTransaction is how long a transaction of a read login may be open.
// The role's own settings end one much earlier.
const maxReadTransaction = 5 * time.Minute

// readSessions are the sessions of read logins in this database.
const readSessions = `FROM pg_stat_activity a WHERE a.datname = current_database() AND a.usename ~ '^deskdb_c_[a-z2-7]{12}$' `

// holdsLock: the session holds, or waits for, an advisory lock.
const holdsLock = ` AND EXISTS (SELECT 1 FROM pg_locks k WHERE k.pid = a.pid AND k.locktype = 'advisory')`

// inTransaction: the session is in a transaction. Every role may see the locks
// of a session, but not since when its transaction runs.
const inTransaction = ` AND EXISTS (SELECT 1 FROM pg_locks k WHERE k.pid = a.pid AND k.locktype = 'virtualxid' AND k.granted)`

// endSessions ends those sessions of one login that where selects, if some
// may be. Only where can use what PostgreSQL shows a member of the role.
func (m *Manager) endSessions(ctx context.Context, q interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}, role, may, where string, args ...any) error {
	args = append([]any{role}, args...)
	from := readSessions + " AND a.usename = $1" + may
	return pgx.BeginFunc(ctx, q, func(tx pgx.Tx) error {
		var some bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 `+from+`)`, role).Scan(&some); err != nil {
			return fmt.Errorf("pgconn: list the sessions: %w", err)
		}
		if !some {
			return nil
		}
		return m.asMember(ctx, tx, role, func() error {
			if _, err := tx.Exec(ctx, `SELECT pg_terminate_backend(a.pid) `+from+where, args...); err != nil {
				return fmt.Errorf("pgconn: end the sessions: %w", err)
			}
			return nil
		})
	})
}

// endTransactions ends the sessions of a login that are in a transaction.
func (m *Manager) endTransactions(ctx context.Context, q interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}, role string) error {
	return m.endSessions(ctx, q, role, inTransaction, "")
}

// endLockHolders ends the sessions of read logins that have an advisory lock,
// so that none keeps DeskDB from its own work, such as switching it off.
func (m *Manager) endLockHolders(ctx context.Context) error {
	roles, err := collect[string](ctx, m.pool, `SELECT DISTINCT a.usename::text `+readSessions+holdsLock)
	if err != nil {
		return err
	}
	for _, role := range roles {
		if err := m.endSessions(ctx, m.pool, role, holdsLock, ""); err != nil {
			return err
		}
	}
	return nil
}

// checkSessions ends transactions that are open for too long, and disables a
// login that takes advisory locks: a reader has no use for them.
func (m *Manager) checkSessions(ctx context.Context, conn *pgx.Conn, l Login) ([]Finding, error) {
	if err := m.endSessions(ctx, conn, l.Role, inTransaction, ` AND a.xact_start < now() - $2 * interval '1 second'`,
		maxReadTransaction.Seconds()); err != nil {
		return nil, err
	}
	held, err := hasLock(ctx, conn, l.Role)
	if err != nil || !held {
		return nil, err
	}
	return []Finding{{Role: l.Role, LoginID: l.ID, Check: "locks", Detail: l.Role + " takes advisory locks, which can stop DeskDB's own work"}}, nil
}

func hasLock(ctx context.Context, q db.Querier, role string) (bool, error) {
	var held bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 `+readSessions+` AND a.usename = $1`+holdsLock+`)`, role).Scan(&held); err != nil {
		return false, fmt.Errorf("pgconn: read the locks: %w", err)
	}
	return held, nil
}

// closeLockHolders disables the read logins that have an advisory lock. The
// check calls it first and without the login's own lock, because that may be
// the one the login holds.
func (m *Manager) closeLockHolders(ctx context.Context, ids []uuid.UUID, rep *Report) error {
	c, err := m.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer c.Release()
	for _, id := range ids {
		l, err := readLogin(ctx, c, id, "")
		if err != nil || l.Kind != KindRead || l.State != StateActive || l.validate() != nil {
			continue
		}
		findings, err := m.checkSessions(ctx, c.Conn(), l)
		if err != nil {
			return err
		}
		if len(findings) == 0 {
			continue
		}
		r, err := readRole(ctx, c, l.Role)
		if err != nil {
			return err
		}
		if r == nil || r.foreign != "" {
			continue
		}
		off, err := m.disable(ctx, c.Conn(), l, r, findings)
		if err != nil {
			return err
		}
		findings[0].Off = off
		rep.Findings = append(rep.Findings, findings...)
	}
	return nil
}
