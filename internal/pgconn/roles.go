package pgconn

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Manager is the maintenance process's side: the only code that creates,
// changes and drops the PostgreSQL roles of logins. Its pool must be the owner
// role's; under any other role it does nothing (ErrNotManager).
type Manager struct {
	pool    *pgxpool.Pool
	profile kernel.Profile
	alerts  alerts.Raiser
	log     *slog.Logger
	apply   jobs.Kind[applyArgs]
	// provisioners is written while the app is wired, before any job runs.
	provisioners map[Kind]Provisioner
}

// ErrNotManager: the connection's role does not own DeskDB's schema or may
// not create roles, so it cannot manage logins.
var ErrNotManager = errors.New("pgconn: this process's database role may not manage logins")

// terminateWait is how long ended sessions get to go away.
const terminateWait = 10 * time.Second

// tagPrefix starts the comment on every role this package makes. The rest is
// the database the login belongs to: roles are shared by the whole cluster,
// and two databases on it (a second instance, a restored copy) must leave
// each other's logins alone.
const tagPrefix = "DeskDB login of database "

// roleSettings are the settings of a read login's role. The person can change
// most of them for a session, so they protect the server from mistakes; what
// the login may read is decided by grants alone. An app login has none: the
// limits are on its database, where its owner may adapt them.
func (m *Manager) roleSettings(l Login) [][2]string {
	if l.Kind != KindRead {
		return nil
	}
	timeout := "15s"
	if m.profile == kernel.ProfilePi {
		timeout = "5s"
	}
	return [][2]string{
		{"default_transaction_read_only", "on"},
		{"idle_in_transaction_session_timeout", "30s"},
		{"search_path", l.Schema() + ", pg_catalog"},
		{"statement_timeout", timeout},
		{"work_mem", "4MB"},
	}
}

// The limit on temporary files is set on every login when the owner role may
// (db.EnsureRoles grants it). Unlike the settings above, the login cannot
// change it, so that of an app login has to leave room for its real work: an
// index or a sort of a big table writes files as large as what it sorts.
const (
	readTempFiles = "64MB"
	// appTempFloorGB is the least an app login gets, appTempOpenGB the least
	// without a size limit for its database, and appTempMostGB the most
	// (PostgreSQL's own limit is 2 TB).
	appTempFloorGB = 4
	appTempOpenGB  = 16
	appTempMostGB  = 1024
)

// appTempFiles is the limit of an app login: as much as its database may
// hold, or holds, if that is more than the floor. It goes in doubling steps,
// so that a growing database does not change it all the time.
func appTempFiles(sizeLimit, size int64) string {
	gb := int64(appTempFloorGB)
	if sizeLimit == 0 {
		gb = appTempOpenGB
	}
	for gb < appTempMostGB && gb<<30 < max(sizeLimit, size) {
		gb *= 2
	}
	return fmt.Sprintf("%dGB", gb)
}

// role is what the catalog says about a login's role.
type role struct {
	oid      uint32
	canLogin bool
	// foreign is the database the role belongs to when that is another one
	// that exists.
	foreign string
}

// readRole reads a role, or returns nil when it does not exist.
func readRole(ctx context.Context, q db.Querier, name string) (*role, error) {
	var r role
	err := q.QueryRow(ctx, `
		SELECT r.oid, r.rolcanlogin,
		       COALESCE((SELECT d.datname FROM pg_database d
		                 WHERE d.datname <> current_database() AND shobj_description(r.oid, 'pg_authid') = $2 || d.datname), '')
		FROM pg_roles r WHERE r.rolname = $1`, name, tagPrefix).Scan(&r.oid, &r.canLogin, &r.foreign)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("pgconn: read the role: %w", err)
	}
	return &r, nil
}

// ready returns ErrNotManager when the pool's role may not manage logins.
func (m *Manager) ready(ctx context.Context) error {
	st, err := db.InspectRole(ctx, m.pool)
	if err != nil {
		return err
	}
	if !st.Superuser && (!st.OwnsSchema || !st.CreateRole) {
		return ErrNotManager
	}
	return nil
}

// withLogin runs fn on a connection that holds the login's lock. With wait
// false it returns false at once when another job holds it.
func (m *Manager) withLogin(ctx context.Context, id uuid.UUID, wait bool, fn func(conn *pgx.Conn) error) (bool, error) {
	c, err := m.pool.Acquire(ctx)
	if err != nil {
		return false, err
	}
	defer c.Release()
	conn := c.Conn()
	const key = `hashtextextended('deskdb.pgconn:' || $1::text, 0)`
	for {
		var got bool
		if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(`+key+`)`, id).Scan(&got); err != nil {
			return false, err
		}
		if got {
			break
		}
		if !wait {
			return false, nil
		}
		// Usually another job. A read login can take the lock too, and must not
		// keep itself from being switched off with it.
		if err := m.endLockHolders(ctx); err != nil {
			m.log.Warn("pgconn: sessions that hold locks could not be ended", "err", err)
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	defer func() {
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(uctx, `SELECT pg_advisory_unlock(`+key+`)`, id); err != nil {
			_ = conn.Close(uctx) // the lock goes with the session
		}
	}()
	return true, fn(conn)
}

// Apply makes the role of a login match its row. It is safe to repeat.
func (m *Manager) Apply(ctx context.Context, id uuid.UUID) error {
	if err := m.ready(ctx); err != nil {
		return err
	}
	_, err := m.withLogin(ctx, id, true, func(conn *pgx.Conn) error {
		// A wish that arrives while one round works starts another.
		for range 10 {
			l, err := readLogin(ctx, conn, id, "")
			if kernel.AsNotFound(err) {
				return nil // dropped already
			}
			if err != nil {
				return err
			}
			if err := l.validate(); err != nil {
				return jobs.Permanent(fmt.Errorf("pgconn: refused: %w", err))
			}
			done, err := m.converge(ctx, conn, l)
			if err != nil || done {
				return err
			}
		}
		return errors.New("pgconn: the login keeps changing")
	})
	if err != nil {
		return err
	}
	// The login was refused at the door: the full check raises the alert.
	if l, err := readLogin(ctx, m.pool, id, ""); err == nil && l.State == StateDisabled && l.DisabledReason == ReasonCheck {
		_, err = m.Check(ctx)
		return err
	}
	return nil
}

// converge does one round for the row as read. It returns false when the row
// changed meanwhile.
func (m *Manager) converge(ctx context.Context, conn *pgx.Conn, l Login) (bool, error) {
	r, err := readRole(ctx, conn, l.Role)
	if err != nil {
		return false, err
	}
	if r != nil && r.foreign != "" {
		// A copy of the database on the same server: the live one owns the
		// role, and what the row names (an app database) too.
		switch l.State {
		case StateDropping:
			return m.deleteRow(ctx, conn, l)
		case StateDisabled, StateFailed:
			return true, nil
		}
		return false, jobs.Permanent(fmt.Errorf("pgconn: the role %s belongs to the database %q on the same server", l.Role, r.foreign))
	}
	switch l.State {
	case StatePending, StateActive:
		if r == nil && l.verifier == "" {
			return m.recreate(ctx, conn, l)
		}
		if l.State == StateActive && r != nil && !r.canLogin {
			_, err := m.disable(ctx, conn, l, r, []Finding{{Check: "login", Detail: "the login was switched off outside DeskDB"}})
			return true, err
		}
		return m.bringUp(ctx, conn, l, r)
	case StateDropping:
		return m.tearDown(ctx, conn, l, r)
	}
	return true, m.shut(ctx, conn, l.Role, r)
}

// bringUp makes the role if needed, lets the provisioner build, checks the
// result and only then lets the login in.
func (m *Manager) bringUp(ctx context.Context, conn *pgx.Conn, l Login, r *role) (bool, error) {
	p := m.provisioners[l.Kind]
	if p == nil {
		return false, jobs.Permanent(fmt.Errorf("pgconn: nothing provides logins of the kind %q", l.Kind))
	}
	err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if r == nil {
			if err := m.createRole(ctx, tx, l); err != nil {
				return err
			}
		} else if err := m.repairSettings(ctx, tx, l); err != nil {
			return err
		}
		if err := closeDatabase(ctx, tx); err != nil {
			return err
		}
		if l.Kind == KindRead {
			return execf(ctx, tx, "GRANT CONNECT ON DATABASE %s TO %s", conn.Config().Database, l.Role)
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	if err := p.Provision(ctx, m.pool, l.public()); err != nil {
		return false, fmt.Errorf("pgconn: provision: %w", err)
	}

	var findings []Finding
	current, newPassword, endSessions := false, false, false
	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if current, err = lockVersion(ctx, tx, l); err != nil || !current {
			return err
		}
		if r, err = readRole(ctx, tx, l.Role); err != nil {
			return err
		}
		if r == nil {
			return errors.New("pgconn: the role is gone")
		}
		if missing, err := m.missing(ctx, tx, l); err != nil {
			return err
		} else if missing != "" {
			return fmt.Errorf("pgconn: provision left %s", missing)
		}
		if err := m.dropSelfGrant(ctx, tx, l.Role); err != nil {
			return err
		}
		if findings, err = inspect(ctx, tx, l, r); err != nil || len(findings) > 0 {
			return err
		}
		if l.verifier != "" {
			newPassword = r.canLogin
			if _, err := tx.Exec(ctx, "ALTER ROLE "+sqlbuilder.Ident(l.Role)+" LOGIN PASSWORD "+sqlbuilder.Literal(l.verifier)); err != nil {
				return fmt.Errorf("pgconn: set the password: %w", err)
			}
		} else if !r.canLogin {
			if err := execf(ctx, tx, "ALTER ROLE %s LOGIN", l.Role); err != nil {
				return err
			}
		}
		// Written down with the password: a process that stops here leaves the
		// sessions to the next run.
		return tx.QueryRow(ctx, `
			UPDATE deskdb.pg_logins SET state = 'active', pending_verifier = NULL, password_set = true, last_error = '',
				disabled_at = NULL, disabled_reason = '', end_sessions = end_sessions OR $2, updated_at = now()
			WHERE id = $1 RETURNING end_sessions`, l.ID, newPassword).Scan(&endSessions)
	})
	if err != nil || !current {
		return false, err
	}
	if len(findings) > 0 {
		_, err := m.disable(ctx, conn, l, r, findings)
		return true, err
	}
	if endSessions {
		return true, m.endOldSessions(ctx, conn, l)
	}
	return true, nil
}

// endOldSessions ends the sessions of a login that has a new password:
// whoever used the old one signs in again. The caller holds the login's lock.
func (m *Manager) endOldSessions(ctx context.Context, conn *pgx.Conn, l Login) error {
	if err := m.terminate(ctx, conn, l.Role); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, `UPDATE deskdb.pg_logins SET end_sessions = false WHERE id = $1`, l.ID); err != nil {
		return fmt.Errorf("pgconn: record that the old sessions ended: %w", err)
	}
	return nil
}

// createRole makes the role: NOLOGIN, with every attribute spelled out.
func (m *Manager) createRole(ctx context.Context, tx pgx.Tx, l Login) error {
	if _, err := tx.Exec(ctx, fmt.Sprintf(
		"CREATE ROLE %s NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOREPLICATION NOBYPASSRLS CONNECTION LIMIT %d",
		sqlbuilder.Ident(l.Role), l.ConnLimit)); err != nil {
		return fmt.Errorf("pgconn: create the role: %w", err)
	}
	return m.repairSettings(ctx, tx, l)
}

// repairSettings brings the role's settings, connection limit and mark back to
// the design when they differ (the mark, after the database was renamed). A login may change its own settings, so a
// difference is no finding.
func (m *Manager) repairSettings(ctx context.Context, tx pgx.Tx, l Login) error {
	var limit int
	var have, elsewhere []string
	var canLimit, marked bool
	var sizeLimit, size int64
	mark := tagPrefix + tx.Conn().Config().Database
	err := tx.QueryRow(ctx, `
		SELECT r.rolconnlimit,
		       COALESCE((SELECT setconfig FROM pg_db_role_setting WHERE setrole = r.oid AND setdatabase = 0), '{}'),
		       COALESCE((SELECT array_agg(d.datname::text) FROM pg_db_role_setting s JOIN pg_database d ON d.oid = s.setdatabase
		                 WHERE s.setrole = r.oid), '{}'),
		       has_parameter_privilege(current_user, 'temp_file_limit', 'SET'),
		       COALESCE(shobj_description(r.oid, 'pg_authid') = $2, false),
		       COALESCE(a.size_limit_bytes, 0), COALESCE(a.size_bytes, 0)
		FROM pg_roles r LEFT JOIN deskdb.app_databases a ON a.login_id = $3
		WHERE r.rolname = $1`, l.Role, mark, l.ID).Scan(&limit, &have, &elsewhere, &canLimit, &marked, &sizeLimit, &size)
	if err != nil {
		return fmt.Errorf("pgconn: read the role's settings: %w", err)
	}
	if !marked {
		if _, err := tx.Exec(ctx, "COMMENT ON ROLE "+sqlbuilder.Ident(l.Role)+" IS "+sqlbuilder.Literal(mark)); err != nil {
			return fmt.Errorf("pgconn: mark the role: %w", err)
		}
	}
	if limit != l.ConnLimit {
		if err := execf(ctx, tx, fmt.Sprintf("ALTER ROLE %%s CONNECTION LIMIT %d", l.ConnLimit), l.Role); err != nil {
			return err
		}
	}
	isSet := map[string]string{}
	for _, kv := range have {
		k, v, _ := strings.Cut(kv, "=")
		isSet[k] = v
	}
	set := func(k, value, sql string) error {
		if isSet[k] == value {
			return nil
		}
		return execf(ctx, tx, "ALTER ROLE %s SET "+k+" = "+sql, l.Role)
	}
	want := m.roleSettings(l)
	if len(want) > 0 {
		known := map[string]bool{"temp_file_limit": true}
		for _, kv := range want {
			known[kv[0]] = true
		}
		extra := len(elsewhere) > 0
		for k := range isSet {
			extra = extra || !known[k]
		}
		if extra {
			if err := execf(ctx, tx, "ALTER ROLE %s RESET ALL", l.Role); err != nil {
				return err
			}
			clear(isSet)
			for _, d := range elsewhere {
				if err := execf(ctx, tx, "ALTER ROLE %s IN DATABASE %s RESET ALL", l.Role, d); err != nil {
					return err
				}
			}
		}
		for _, kv := range want {
			value := sqlbuilder.Literal(kv[1])
			if kv[0] == "search_path" {
				value = sqlbuilder.Ident(l.Schema()) + ", pg_catalog"
			}
			if err := set(kv[0], kv[1], value); err != nil {
				return err
			}
		}
	}
	if canLimit {
		files := readTempFiles
		if l.Kind == KindApp {
			files = appTempFiles(sizeLimit, size)
		}
		return set("temp_file_limit", files, sqlbuilder.Literal(files))
	}
	return nil
}

// closeDatabase takes from PUBLIC what every role would otherwise have on this
// database: an app login must not connect to it. DeskDB's own roles have
// their grants by name (migrations 0047 and 0067).
func closeDatabase(ctx context.Context, tx pgx.Tx) error {
	var open bool
	if err := tx.QueryRow(ctx, `SELECT has_database_privilege('public', current_database(), 'CONNECT, TEMPORARY, CREATE')`).Scan(&open); err != nil {
		return fmt.Errorf("pgconn: read the database's grants: %w", err)
	}
	if !open {
		return nil
	}
	return execf(ctx, tx, "REVOKE ALL ON DATABASE %s FROM PUBLIC", tx.Conn().Config().Database)
}

// recreate makes a role that is missing, as after a restore: roles are not in
// a backup of the database. It has no password, so the login stays disabled
// until Rotate.
func (m *Manager) recreate(ctx context.Context, conn *pgx.Conn, l Login) (bool, error) {
	current := false
	err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		var err error
		if current, err = lockVersion(ctx, tx, l); err != nil || !current {
			return err
		}
		if err := m.createRole(ctx, tx, l); err != nil {
			return err
		}
		reason := ReasonRestored
		if l.State == StateDisabled && l.DisabledReason != "" {
			reason = l.DisabledReason // somebody disabled it: a new password does not undo that
		}
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.pg_logins SET state = 'disabled', disabled_reason = $2, disabled_at = COALESCE(disabled_at, now()),
				password_set = false, version = version + 1, updated_at = now() WHERE id = $1`, l.ID, reason); err != nil {
			return err
		}
		return m.record(ctx, tx, audit.PgLoginRecreate, l.ID.String(), map[string]any{"role": l.Role, "kind": string(l.Kind)})
	})
	return current, err
}

// shut makes sure nobody is in and nobody gets in.
func (m *Manager) shut(ctx context.Context, conn *pgx.Conn, name string, r *role) error {
	if r == nil {
		return nil
	}
	if r.canLogin {
		if err := execf(ctx, conn, "ALTER ROLE %s NOLOGIN", name); err != nil {
			return err
		}
	}
	return m.terminate(ctx, conn, name)
}

// tearDown removes the login.
func (m *Manager) tearDown(ctx context.Context, conn *pgx.Conn, l Login, r *role) (bool, error) {
	if err := m.shut(ctx, conn, l.Role, r); err != nil {
		return false, err
	}
	p := m.provisioners[l.Kind]
	if p == nil {
		return false, jobs.Permanent(fmt.Errorf("pgconn: nothing provides logins of the kind %q", l.Kind))
	}
	err := p.Deprovision(ctx, m.pool, l.public())
	if errors.Is(err, errAwaitsBackup) {
		return true, nil // the job of the backup queues this one again
	}
	if err != nil {
		return false, fmt.Errorf("pgconn: deprovision: %w", err)
	}
	if r != nil {
		err := m.dropRole(ctx, conn, l.Role, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM deskdb.pg_logins WHERE id = $1`, l.ID)
			return err
		})
		return err == nil, err
	}
	return m.deleteRow(ctx, conn, l)
}

func (m *Manager) deleteRow(ctx context.Context, conn *pgx.Conn, l Login) (bool, error) {
	_, err := conn.Exec(ctx, `DELETE FROM deskdb.pg_logins WHERE id = $1`, l.ID)
	return err == nil, err
}

// disable switches a login off because of findings: the role first, then the
// row, in one transaction. A role that cannot be changed (a superuser made
// or raised it) leaves the row disabled and off false, for the alert.
func (m *Manager) disable(ctx context.Context, conn *pgx.Conn, l Login, r *role, findings []Finding) (off bool, err error) {
	reason := ReasonCheck
	if len(findings) == 1 && findings[0].Check == ReasonOwner {
		reason = ReasonOwner
	}
	var roleErr error
	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		cur, err := readLogin(ctx, tx, l.ID, "FOR UPDATE")
		if err != nil {
			if kernel.AsNotFound(err) {
				return nil
			}
			return err
		}
		if r != nil && r.canLogin {
			roleErr = pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error { return execf(ctx, sp, "ALTER ROLE %s NOLOGIN", l.Role) })
		}
		if cur.State == StateDropping || cur.State == StateDisabled {
			return nil
		}
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.pg_logins SET state = 'disabled', disabled_at = now(), disabled_reason = $2, last_error = $3,
				version = version + 1, updated_at = now() WHERE id = $1`, l.ID, reason, describe(findings)); err != nil {
			return err
		}
		return m.record(ctx, tx, audit.PgLoginDisable, l.ID.String(),
			map[string]any{"role": l.Role, "kind": string(l.Kind), "reason": reason, "findings": describe(findings)})
	})
	if err != nil {
		return false, err
	}
	if roleErr == nil && r != nil {
		roleErr = m.terminate(ctx, conn, l.Role)
	}
	if roleErr != nil {
		m.log.Error("pgconn: a login could not be switched off", "role", l.Role, "err", roleErr)
	}
	return roleErr == nil, nil
}

// fail records why a job did not succeed. When it was the last attempt, the
// login is closed too: a half-made or half-changed one must not stay open.
func (m *Manager) fail(ctx context.Context, id uuid.UUID, cause error, last bool) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	_, err := m.withLogin(ctx, id, true, func(conn *pgx.Conn) error {
		var name string
		var valid bool
		err := conn.QueryRow(ctx, `
			UPDATE deskdb.pg_logins SET last_error = $2, updated_at = now(),
				state = CASE WHEN $3 AND state IN ('pending', 'active') THEN 'failed' ELSE state END
			WHERE id = $1 RETURNING role_name, state = 'failed'`, id, safeText(cause.Error()), last).Scan(&name, &valid)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && !valid {
			return nil
		}
		if err != nil {
			return err
		}
		if _, ok := KindOfRole(name); !ok {
			return nil // never touch a role that is not a login
		}
		r, err := readRole(ctx, conn, name)
		if err != nil || r == nil || r.foreign != "" {
			return err
		}
		return m.shut(ctx, conn, name, r)
	})
	if err != nil {
		m.log.Error("pgconn: could not record a failed login", "login", id, "err", err)
	}
}

// terminate ends the login's sessions and waits until they are gone. The
// caller has committed NOLOGIN or a new password first.
func (m *Manager) terminate(ctx context.Context, conn *pgx.Conn, name string) error {
	deadline := time.Now().Add(terminateWait)
	for {
		var n int
		if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE usename = $1`, name).Scan(&n); err != nil {
			return fmt.Errorf("pgconn: list the sessions: %w", err)
		}
		if n == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("pgconn: %d sessions of %s did not end", n, name)
		}
		err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			return m.asMember(ctx, tx, name, func() error {
				_, err := tx.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = $1`, name)
				return err
			})
		})
		if err != nil {
			return fmt.Errorf("pgconn: end the sessions: %w", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// asMember runs fn while the manager's role has the privileges of a login,
// inside one transaction, so that no other session ever sees the grant.
func (m *Manager) asMember(ctx context.Context, tx pgx.Tx, name string, fn func() error) error {
	super, err := isSuperuser(ctx, tx)
	if err != nil {
		return err
	}
	if super {
		return fn()
	}
	if err := execf(ctx, tx, "GRANT %s TO CURRENT_USER WITH INHERIT TRUE, SET FALSE", name); err != nil {
		return err
	}
	if err := fn(); err != nil {
		return err
	}
	return execf(ctx, tx, "REVOKE %s FROM CURRENT_USER GRANTED BY CURRENT_USER", name)
}

// dropSelfGrant takes back a grant that AsLogin left behind when the process
// stopped in the middle.
func (m *Manager) dropSelfGrant(ctx context.Context, tx pgx.Tx, name string) error {
	var left bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM pg_auth_members WHERE roleid = to_regrole($1)
		               AND member = to_regrole(quote_ident(current_user)) AND grantor = member)`, name).Scan(&left); err != nil {
		return fmt.Errorf("pgconn: read the role's members: %w", err)
	}
	if !left {
		return nil
	}
	return execf(ctx, tx, "REVOKE %s FROM CURRENT_USER GRANTED BY CURRENT_USER", name)
}

// AsLogin runs fn on a connection of the owner role that may act for a login:
// it has the role's privileges and may SET ROLE to it, which CREATE DATABASE
// ... OWNER and DROP DATABASE need. The right is taken back afterwards; the
// check takes back one that a crash left. Provisioners call it, because the
// owner role by itself only administers the logins it made.
func AsLogin(ctx context.Context, owner *pgxpool.Pool, l Login, fn func(ctx context.Context, conn *pgx.Conn) error) (err error) {
	if _, ok := KindOfRole(l.Role); !ok {
		return errors.New("pgconn: not the role of a login")
	}
	return actAs(ctx, owner, l.Role, fn)
}

// actAs is AsLogin for any role that the owner role made. The caller holds
// the lock of what the role belongs to: two at once would take the right from
// each other.
func actAs(ctx context.Context, owner *pgxpool.Pool, role string, fn func(ctx context.Context, conn *pgx.Conn) error) (err error) {
	c, err := owner.Acquire(ctx)
	if err != nil {
		return err
	}
	defer c.Release()
	super, err := isSuperuser(ctx, c)
	if err != nil {
		return err
	}
	if super {
		return fn(ctx, c.Conn())
	}
	if err := execf(ctx, c, "GRANT %s TO CURRENT_USER WITH INHERIT TRUE, SET TRUE", role); err != nil {
		return err
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		err = errors.Join(err, execf(rctx, owner, "REVOKE %s FROM CURRENT_USER GRANTED BY CURRENT_USER", role))
	}()
	return fn(ctx, c.Conn())
}

func isSuperuser(ctx context.Context, q db.Querier) (bool, error) {
	var super bool
	if err := q.QueryRow(ctx, `SELECT rolsuper FROM pg_roles WHERE rolname = current_user`).Scan(&super); err != nil {
		return false, fmt.Errorf("pgconn: read the database role: %w", err)
	}
	return super, nil
}

// lockVersion locks the login's row and reports whether it is still the
// version the caller read.
func lockVersion(ctx context.Context, tx pgx.Tx, l Login) (bool, error) {
	cur, err := readLogin(ctx, tx, l.ID, "FOR UPDATE")
	if kernel.AsNotFound(err) {
		return false, nil
	}
	return err == nil && cur.version == l.version, err
}

// execf runs a statement whose %s are identifiers. The error names the
// statement's form, never its values.
func execf(ctx context.Context, q db.Execer, format string, names ...string) error {
	quoted := make([]any, len(names))
	for i, n := range names {
		quoted[i] = sqlbuilder.Ident(n)
	}
	if _, err := q.Exec(ctx, fmt.Sprintf(format, quoted...)); err != nil {
		return fmt.Errorf("pgconn: %s: %w", strings.ReplaceAll(format, "%s", "..."), err)
	}
	return nil
}

// public is the login as a provisioner sees it, without the verifier.
func (l Login) public() Login {
	l.verifier = ""
	return l
}

// safeText is a text for last_error: short, and without a verifier.
func safeText(s string) string {
	return kernel.ClipBytes(anyVerifierRE.ReplaceAllString(s, "[verifier]"), 500)
}

func (m *Manager) record(ctx context.Context, tx pgx.Tx, action audit.Action, id string, details map[string]any) error {
	return audit.Record(ctx, tx, audit.Entry{Action: action, ObjectType: "pg_login", ObjectID: id, Details: details})
}
