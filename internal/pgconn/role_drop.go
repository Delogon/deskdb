package pgconn

// Dropping a role that other databases name. The owner of an app database can
// grant rights in it to every role of the server, and DROP ROLE fails (2BP01)
// while such a grant exists. DeskDB's owner role has no business in an app
// database, so a temporary login takes the grants back: a member of the role
// that goes and of the one that owns the database.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	// dropAttempts is how often the rights are taken back before a drop gives
	// up. From the second time on the sessions of the database's owner end
	// first: one that grants again and again must not win.
	dropAttempts = 5
	// helperLife is how long the login for it lasts at most.
	helperLife = 10 * time.Minute
	// ownerLockWait is how long to wait for a job on the other database. The
	// caller may hold a lock itself, so this must end.
	ownerLockWait = 30 * time.Second
)

// dropRole drops the role of a login that nobody uses any more, with all that
// is left of it in this and in other databases. also runs in the transaction
// of the drop.
func (m *Manager) dropRole(ctx context.Context, conn *pgx.Conn, name string, also func(tx pgx.Tx) error) error {
	for attempt := 0; ; attempt++ {
		err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			// What is left in this database: CONNECT, and anything the login
			// got or made that it should not have.
			if err := m.asMember(ctx, tx, name, func() error { return execf(ctx, tx, "DROP OWNED BY %s", name) }); err != nil {
				return err
			}
			if err := execf(ctx, tx, "DROP ROLE %s", name); err != nil {
				return err
			}
			if also == nil {
				return nil
			}
			return also(tx)
		})
		if !isCode(err, "2BP01") || attempt == dropAttempts || ctx.Err() != nil {
			return err
		}
		found, cerr := m.clearElsewhere(ctx, conn, name, attempt > 0)
		if cerr != nil {
			m.log.Warn("pgconn: the rights of a role in another database could not be taken back", "role", name, "err", cerr)
			if attempt > 0 {
				return errors.Join(err, cerr)
			}
		} else if !found {
			return err
		}
	}
}

// namedIn is the condition that a row s of pg_shdepend concerns the database d:
// something in it, or the database itself.
const namedIn = `s.refclassid = 'pg_authid'::regclass
	AND (s.dbid = d.oid OR s.dbid = 0 AND s.classid = 'pg_database'::regclass AND s.objid = d.oid)`

// clearElsewhere takes what a role has in other databases from it, and says
// whether there was any.
func (m *Manager) clearElsewhere(ctx context.Context, conn *pgx.Conn, name string, force bool) (bool, error) {
	rows, err := conn.Query(ctx, `
		SELECT DISTINCT d.datname::text, pg_get_userbyid(d.datdba)::text FROM pg_shdepend s JOIN pg_database d ON `+namedIn+`
		WHERE s.refobjid = to_regrole($1) AND d.datname <> current_database() ORDER BY 1`, name)
	if err != nil {
		return false, fmt.Errorf("pgconn: look for the role in other databases: %w", err)
	}
	type place struct{ Database, Owner string }
	places, err := pgx.CollectRows(rows, pgx.RowToStructByPos[place])
	if err != nil {
		return false, fmt.Errorf("pgconn: look for the role in other databases: %w", err)
	}
	var errs []error
	for _, p := range places {
		if err := m.clearIn(ctx, conn, name, p.Database, p.Owner, force); err != nil {
			errs = append(errs, fmt.Errorf("pgconn: take back the rights of %s in the database %s: %w", name, p.Database, err))
		}
	}
	return len(places) > 0, errors.Join(errs...)
}

func (m *Manager) clearIn(ctx context.Context, conn *pgx.Conn, name, database, owner string, force bool) error {
	k, ok := KindOfRole(owner)
	if ours := ok && k == KindApp || tempRE.MatchString(owner); !ours || owner == name {
		// Never a member of a role that is not a login. What the role itself
		// owns, such as a copy of a restore, the sweep drops.
		return fmt.Errorf("it belongs to %s", owner)
	}
	if err := m.openLocked(ctx, database, owner); err != nil {
		return err
	}
	helper, ver, err := newTempLogin()
	if err != nil {
		return err
	}
	if err := m.createTemp(ctx, helper.Role, ver, helperLife, owner, name); err != nil {
		return err
	}
	defer m.dropHelper(ctx, helper.Role)
	return m.asTemp(ctx, database, helper, func(c *pgx.Conn) error {
		if _, err := c.Exec(ctx, `SET lock_timeout = '10s'`); err != nil {
			return err
		}
		if force {
			if _, err := c.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
				WHERE datname = current_database() AND usename = $1`, owner); err != nil {
				return fmt.Errorf("end the owner's sessions: %w", err)
			}
		}
		// What the role made there goes to the owner of the database. CASCADE
		// is for what could not be handed over.
		if err := execf(ctx, c, "REASSIGN OWNED BY %s TO %s", name, owner); err != nil {
			m.log.Warn("pgconn: objects of a role that goes could not be handed over", "role", name, "database", database, "err", err)
		}
		if err := execf(ctx, c, "DROP OWNED BY %s CASCADE", name); err != nil {
			return err
		}
		if err := execf(ctx, c, "DROP OWNED BY %s", helper.Role); err != nil {
			return err
		}
		return m.clearPassedOn(ctx, conn, c, name, database, owner, helper.Role)
	})
}

// clearPassedOn takes back what other logins granted to the role, with a
// right that the owner of the database had let them pass on. PostgreSQL
// revokes a grant only for its grantor, and takes a member of the owner's role
// for the owner, so the helper changes sides.
func (m *Manager) clearPassedOn(ctx context.Context, conn, c *pgx.Conn, name, database, owner, helper string) error {
	var left bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_shdepend s JOIN pg_database d ON `+namedIn+`
		WHERE s.refobjid = to_regrole($1) AND d.datname = $2)`, name, database).Scan(&left); err != nil || !left {
		return err
	}
	others, err := collect[string](ctx, conn, `
		SELECT DISTINCT r.rolname::text FROM pg_shdepend s JOIN pg_database d ON `+namedIn+` JOIN pg_roles r ON r.oid = s.refobjid
		WHERE d.datname = $1 AND (r.rolname ~ $2 OR r.rolname ~ $3) AND r.rolname <> ALL ($4)`,
		database, managedPattern, tempPattern, []string{name, owner, helper})
	if err != nil {
		return err
	}
	if err := execf(ctx, conn, "REVOKE %s FROM %s", owner, helper); err != nil {
		return err
	}
	for _, o := range others {
		if err := execf(ctx, conn, "GRANT %s TO %s WITH INHERIT TRUE, SET TRUE", o, helper); err != nil {
			return err
		}
		if err := execf(ctx, c, "DROP OWNED BY %s", name); err != nil {
			return err
		}
		if err := execf(ctx, conn, "REVOKE %s FROM %s", o, helper); err != nil {
			return err
		}
	}
	return nil
}

// dropHelper drops the login of clearIn. One that got rights itself meanwhile
// is left to the sweep.
func (m *Manager) dropHelper(ctx context.Context, name string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	err := m.withConn(ctx, func(conn *pgx.Conn) error {
		if err := execf(ctx, conn, "ALTER ROLE %s NOLOGIN", name); err != nil {
			return err
		}
		if err := m.terminate(ctx, conn, name); err != nil {
			return err
		}
		return execf(ctx, conn, "DROP ROLE %s", name)
	})
	if err != nil {
		m.log.Warn("pgconn: a temporary login could not be dropped yet", "role", name, "err", err)
	}
}

// openLocked is openDatabase for a caller that does not hold the lock of the
// login that owns the database.
func (m *Manager) openLocked(ctx context.Context, database, owner string) error {
	if s, err := readDatabaseState(ctx, m.pool, database); err != nil || s == nil || s.open() {
		return err
	}
	var id uuid.UUID
	err := m.pool.QueryRow(ctx, `SELECT id FROM deskdb.pg_logins WHERE role_name = $1`, owner).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return m.openDatabase(ctx, database, owner)
	}
	if err != nil {
		return fmt.Errorf("pgconn: look for the login of %s: %w", database, err)
	}
	ctx, cancel := context.WithTimeout(ctx, ownerLockWait)
	defer cancel()
	_, err = m.withLogin(ctx, id, true, func(*pgx.Conn) error { return m.openDatabase(ctx, database, owner) })
	return err
}
