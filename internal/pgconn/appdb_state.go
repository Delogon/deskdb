package pgconn

// What the owner of an app database can set on the database itself. ALTER
// DATABASE lets it make a template of it, which cannot be dropped, and close
// it to every session, also those of a backup. DeskDB takes that back.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/db"
)

// dropWait is how long the sessions of a database get to end before a drop
// gives up. PostgreSQL itself waits five seconds in each attempt.
const dropWait = 30 * time.Second

// databaseState is what decides whether sessions can be opened in a database
// and whether it can be dropped.
type databaseState struct {
	template, allows, canConnect bool
	limit                        int
}

// broken: a DROP DATABASE was interrupted. PostgreSQL accepts nothing but
// another DROP then.
func (s *databaseState) broken() bool { return s.limit == -2 }

func (s *databaseState) open() bool {
	return s.broken() || s.allows && s.canConnect && !s.template && s.limit == -1
}

// readDatabaseState returns nil when there is no such database.
func readDatabaseState(ctx context.Context, q db.Querier, database string) (*databaseState, error) {
	var s databaseState
	err := q.QueryRow(ctx, `SELECT datistemplate, datallowconn, has_database_privilege(datdba, oid, 'CONNECT'), datconnlimit
		FROM pg_database WHERE datname = $1`, database).Scan(&s.template, &s.allows, &s.canConnect, &s.limit)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("pgconn: read the state of %s: %w", database, err)
	}
	return &s, nil
}

// openDatabase lets sessions into an app database again, and makes it one
// that can be dropped: after its owner closed it, or a process died while it
// replaced it. The caller holds the login's lock.
func (m *Manager) openDatabase(ctx context.Context, database, owner string) error {
	s, err := readDatabaseState(ctx, m.pool, database)
	if err != nil || s == nil || s.open() {
		return err
	}
	return actAs(ctx, m.pool, owner, func(ctx context.Context, c *pgx.Conn) error {
		if err := execf(ctx, c, "ALTER DATABASE %s WITH IS_TEMPLATE false ALLOW_CONNECTIONS true CONNECTION LIMIT -1", database); err != nil {
			return err
		}
		if s.canConnect {
			return nil
		}
		return execf(ctx, c, "GRANT CONNECT ON DATABASE %s TO %s", database, owner)
	})
}

// dropDatabase drops a database, if it is there, on a connection that may act
// for its owner. It does without WITH (FORCE), which PostgreSQL refuses to
// anybody but a superuser while autovacuum works in the database; the plain
// form ends autovacuum itself.
func (m *Manager) dropDatabase(ctx context.Context, c *pgx.Conn, database string) error {
	deadline := time.Now().Add(dropWait)
	for {
		s, err := readDatabaseState(ctx, c, database)
		if err != nil || s == nil {
			return err
		}
		if !s.broken() && (s.template || s.allows) {
			// Nobody new comes in while the sessions end.
			if err := execf(ctx, c, "ALTER DATABASE %s WITH IS_TEMPLATE false ALLOW_CONNECTIONS false", database); err != nil {
				return err
			}
		}
		if err := m.endSessionsIn(ctx, c, c, database); err != nil {
			return err
		}
		err = execf(ctx, c, "DROP DATABASE IF EXISTS %s", database)
		if !isCode(err, "55006") || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// endVisitors ends the sessions of other logins in an app database, which its
// owner let in.
func (m *Manager) endVisitors(ctx context.Context, database string) error {
	ids, err := collect[uuid.UUID](ctx, m.pool, `
		SELECT DISTINCT l.id FROM pg_stat_activity a JOIN pg_database d ON d.oid = a.datid JOIN deskdb.pg_logins l ON l.role_name = a.usename
		WHERE d.datname = $1 AND a.usesysid <> d.datdba`, database)
	if err != nil {
		return err
	}
	for _, id := range ids {
		// Under a lock that somebody holds, it is tried again.
		_, err := m.withLogin(ctx, id, false, func(conn *pgx.Conn) error {
			l, err := readLogin(ctx, conn, id, "")
			if err != nil {
				return err
			}
			return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
				return m.asMember(ctx, tx, l.Role, func() error {
					_, err := tx.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = $1 AND datname = $2`, l.Role, database)
					return err
				})
			})
		})
		if err != nil {
			return fmt.Errorf("pgconn: end the sessions of others in %s: %w", database, err)
		}
	}
	return nil
}
