package pgconn

// PC05: how backups and restores reach app databases (docs/BACKUP.md "App
// databases"). It implements backup.Apps.
//
// The owner of an app database is another program and can put code into it:
// functions, defaults, checks, triggers. pg_dump and pg_restore therefore
// never sign in as DeskDB's owner role, not even with SET ROLE, which such
// code could undo. Each run gets a login of its own, deskdb_t_<random>: a
// member of the app's role with no other right, valid for some hours, and
// dropped when the run ends.
//
// A dump is restored into a new database that takes the old one's name at the
// very end, in one transaction. Whatever fails before leaves the app database
// as it was.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
)

const (
	tempPrefix  = "deskdb_t_"
	tempPattern = `^deskdb_t_[a-z2-7]{12}$`
	// tempTag starts the comment on such a login, as tagPrefix does for the
	// others.
	tempTag = "DeskDB temporary login of database "
	// tempLife is longer than the longest backup or restore job. The check
	// accepts a member of an app's role up to 14 hours.
	tempLife = 13 * time.Hour
	// copyPattern matches the databases a restore works with, copyTag tells
	// which DeskDB database on the server they belong to.
	copyPattern = `^deskdb_app(new|old|drill)_[0-9a-f]{8}_[0-9a-f]{8}$`

	// KindDumpLogin makes and drops the login of a pg_dump that the server
	// runs. Only maintain claims it.
	KindDumpLogin = "pgconn.dump_login"
	// dumpLoginWait is how long the server waits for it.
	dumpLoginWait = 2 * time.Minute
	// swapWait is how long the sessions of a database get to end before it is
	// replaced.
	swapWait = 30 * time.Second
)

var tempRE = regexp.MustCompile(tempPattern)

// dumpLoginArgs asks for a login, or with Drop for its end. The server makes
// the password and hands over the verifier alone, as for the other logins.
type dumpLoginArgs struct {
	Role     string    `json:"role"`
	Database string    `json:"database,omitempty"`
	Verifier string    `json:"verifier,omitempty"`
	Until    time.Time `json:"until,omitzero"`
	Drop     bool      `json:"drop,omitempty"`
}

// Apps gives the backup engine access to the app databases.
type Apps struct {
	m *Manager
	// login is how a process whose role cannot make logins gets one from
	// maintain; nil outside the app.
	login *jobs.Kind[dumpLoginArgs]
}

var _ backup.Apps = (*Apps)(nil)

// NewApps is for a command that connects as the owner role, without jobs.
func NewApps(owner *pgxpool.Pool, log *slog.Logger) *Apps {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Apps{m: &Manager{pool: owner, log: log, provisioners: map[Kind]Provisioner{}}}
}

func (a *Apps) runDumpLogin(ctx context.Context, job jobs.Job[dumpLoginArgs]) error {
	if err := a.m.ready(ctx); err != nil {
		return err
	}
	if job.Args.Role == "" {
		return jobs.Skip("no login is asked for")
	}
	if !tempRE.MatchString(job.Args.Role) {
		return jobs.Permanent(errors.New("pgconn: not the name of a temporary login"))
	}
	if job.Args.Drop {
		return a.m.dropTemp(ctx, job.Args.Role)
	}
	if time.Now().After(job.Args.Until) {
		return jobs.Skip("the backup no longer waits for the login")
	}
	if !verifierRE.MatchString(job.Args.Verifier) {
		return jobs.Permanent(errors.New("pgconn: the login has a password verifier that cannot be read"))
	}
	l, err := appLogin(ctx, a.m.pool, job.Args.Database)
	if err != nil {
		return jobs.Permanent(err)
	}
	return a.m.createDumpLogin(ctx, l, job.Args.Role, job.Args.Verifier)
}

// AppDatabases implements backup.Apps: every app database that is on the
// server and not about to be dropped.
func (a *Apps) AppDatabases(ctx context.Context) ([]backup.AppDatabase, error) {
	var known bool
	if err := a.m.pool.QueryRow(ctx, `SELECT to_regclass('deskdb.app_databases') IS NOT NULL`).Scan(&known); err != nil || !known {
		return nil, err // the database of an older DeskDB
	}
	// The size as measured last where this role may not ask for it.
	rows, err := a.m.pool.Query(ctx, `
		SELECT d.datname::text, CASE WHEN has_database_privilege(d.oid, 'CONNECT') OR pg_has_role('pg_read_all_stats', 'USAGE')
		                             THEN pg_database_size(d.oid) ELSE COALESCE(a.size_bytes, 0) END
		FROM deskdb.app_databases a JOIN deskdb.pg_logins l ON l.id = a.login_id
		JOIN pg_database d ON d.datname = l.database_name JOIN pg_roles r ON r.oid = d.datdba AND r.rolname = l.role_name
		WHERE a.state <> 'dropping' AND l.state <> 'dropping' AND l.kind = 'app' ORDER BY 1`)
	if err != nil {
		return nil, fmt.Errorf("pgconn: list the app databases: %w", err)
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[backup.AppDatabase])
	if err != nil {
		return nil, fmt.Errorf("pgconn: list the app databases: %w", err)
	}
	out := all[:0]
	for _, d := range all {
		if ValidDatabase(d.Database) {
			out = append(out, d)
		}
	}
	return out, nil
}

// appLogin reads the login of an app database.
func appLogin(ctx context.Context, q db.Querier, database string) (Login, error) {
	var id uuid.UUID
	err := q.QueryRow(ctx, `SELECT id FROM deskdb.pg_logins WHERE kind = 'app' AND database_name = $1`, database).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Login{}, fmt.Errorf("this DeskDB has no app database %s; make one with that name first", database)
	}
	if err != nil {
		return Login{}, fmt.Errorf("pgconn: look for the login of %s: %w", database, err)
	}
	l, err := readLogin(ctx, q, id, "")
	if err != nil {
		return Login{}, err
	}
	return l, l.validate()
}

func newTempLogin() (login backup.AppLogin, ver string, err error) {
	suffix, err := newSuffix()
	if err != nil {
		return login, "", err
	}
	login.Role = tempPrefix + suffix
	login.Password, ver, err = newCredentials()
	return login, ver, err
}

// DumpLogin implements backup.Apps.
func (a *Apps) DumpLogin(ctx context.Context, database string) (backup.AppLogin, func(), error) {
	l, err := appLogin(ctx, a.m.pool, database)
	if err != nil {
		return backup.AppLogin{}, nil, err
	}
	login, ver, err := newTempLogin()
	if err != nil {
		return backup.AppLogin{}, nil, err
	}
	err = a.m.ready(ctx)
	switch {
	case errors.Is(err, ErrNotManager) && a.login != nil:
		return a.askMaintain(ctx, database, login, ver)
	case errors.Is(err, ErrNotManager):
		return backup.AppLogin{}, nil, fmt.Errorf("%w: %w", backup.ErrAppsUnavailable, err)
	case err != nil:
		return backup.AppLogin{}, nil, err
	}
	if err := a.m.createDumpLogin(ctx, l, login.Role, ver); err != nil {
		return backup.AppLogin{}, nil, err
	}
	return login, func() { a.m.endTemp(ctx, login.Role) }, nil
}

// askMaintain has the maintenance process make the login.
func (a *Apps) askMaintain(ctx context.Context, database string, login backup.AppLogin, ver string) (backup.AppLogin, func(), error) {
	until := time.Now().Add(dumpLoginWait)
	job, err := a.login.Enqueue(ctx, a.m.pool, dumpLoginArgs{Role: login.Role, Database: database, Verifier: ver, Until: until})
	if err != nil {
		return backup.AppLogin{}, nil, err
	}
	release := func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if _, err := a.login.Enqueue(rctx, a.m.pool, dumpLoginArgs{Role: login.Role, Drop: true}); err != nil {
			a.m.log.Warn("pgconn: a temporary login could not be handed back; it ends by itself", "role", login.Role, "err", err)
		}
	}
	for {
		var made bool
		var state string
		if err := a.m.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1),
			COALESCE((SELECT state FROM deskdb.jobs WHERE id = $2), '')`, login.Role, job).Scan(&made, &state); err != nil {
			release()
			return backup.AppLogin{}, nil, fmt.Errorf("pgconn: wait for the login: %w", err)
		}
		if made {
			return login, release, nil
		}
		late := time.Now().After(until)
		switch {
		case late && state == "queued":
			release()
			return backup.AppLogin{}, nil, fmt.Errorf("%w: `deskdb maintain`, which makes the login for it, does not answer", backup.ErrAppsUnavailable)
		case late, state != "queued" && state != "running" && state != "failed":
			release()
			return backup.AppLogin{}, nil, fmt.Errorf("the login to read %s could not be made; see the job %s", database, KindDumpLogin)
		}
		select {
		case <-ctx.Done():
			release()
			return backup.AppLogin{}, nil, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func (m *Manager) createDumpLogin(ctx context.Context, l Login, name, ver string) error {
	r, err := readRole(ctx, m.pool, l.Role)
	if err != nil {
		return err
	}
	if have, err := databaseOwner(ctx, m.pool, l.Database); err != nil {
		return err
	} else if r == nil || r.foreign != "" || have != l.Role {
		return jobs.Permanent(fmt.Errorf("%s is not on the server, or not of this DeskDB", l.Database))
	}
	// Its owner may have closed it.
	if err := m.openLocked(ctx, l.Database, l.Role); err != nil {
		return err
	}
	return m.createTemp(ctx, name, ver, tempLife, l.Role)
}

// tempSettings are the settings of a temporary login. They win over those that
// the owner of an app database gave the database, which could keep the login
// out (a library that is not there) or end its work.
var tempSettings = [][2]string{
	{"default_transaction_read_only", "off"},
	{"idle_in_transaction_session_timeout", "0"},
	{"idle_session_timeout", "0"},
	{"lock_timeout", "0"},
	{"role", "none"},
	{"statement_timeout", "0"},
	{"tcp_user_timeout", "0"},
}

// createTemp makes a temporary login that may do what the given roles may.
func (m *Manager) createTemp(ctx context.Context, name, ver string, life time.Duration, of ...string) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, fmt.Sprintf(`CREATE ROLE %s LOGIN INHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS
			CONNECTION LIMIT 5 PASSWORD %s VALID UNTIL %s`, sqlbuilder.Ident(name), sqlbuilder.Literal(ver),
			sqlbuilder.Literal(time.Now().Add(life).UTC().Format(time.RFC3339)))); err != nil {
			return fmt.Errorf("pgconn: make a temporary login: %w", err)
		}
		if _, err := tx.Exec(ctx, "COMMENT ON ROLE "+sqlbuilder.Ident(name)+" IS "+
			sqlbuilder.Literal(tempTag+tx.Conn().Config().Database)); err != nil {
			return fmt.Errorf("pgconn: mark a temporary login: %w", err)
		}
		if err := closeDatabase(ctx, tx); err != nil {
			return err
		}
		settings := tempSettings
		var version int
		if err := tx.QueryRow(ctx, `SELECT current_setting('server_version_num')::int`).Scan(&version); err != nil {
			return fmt.Errorf("pgconn: read the server's version: %w", err)
		}
		if version >= 170000 {
			settings = append(slices.Clone(settings), [2]string{"transaction_timeout", "0"})
		}
		// A quoted '' would be the name of a library here.
		if err := execf(ctx, tx, "ALTER ROLE %s SET local_preload_libraries FROM CURRENT", name); err != nil {
			return err
		}
		for _, kv := range settings {
			if err := execf(ctx, tx, "ALTER ROLE %s SET "+kv[0]+" = "+sqlbuilder.Literal(kv[1]), name); err != nil {
				return err
			}
		}
		for _, r := range of {
			if err := execf(ctx, tx, "GRANT %s TO %s WITH INHERIT TRUE, SET TRUE", r, name); err != nil {
				return err
			}
		}
		return nil
	})
}

// endTemp is dropTemp for a deferred call: one that fails is left to the
// sweep.
func (m *Manager) endTemp(ctx context.Context, name string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if err := m.dropTemp(ctx, name); err != nil {
		m.log.Warn("pgconn: a temporary login could not be dropped yet", "role", name, "err", err)
	}
}

// dropTemp ends the sessions of a temporary login of this database and drops
// it. One that is gone, or not ours, is left alone.
func (m *Manager) dropTemp(ctx context.Context, name string) error {
	if !tempRE.MatchString(name) {
		return errors.New("pgconn: not the name of a temporary login")
	}
	c, err := m.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer c.Release()
	conn := c.Conn()
	var ours bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1
		AND shobj_description(oid, 'pg_authid') = $2 || current_database())`, name, tempTag).Scan(&ours); err != nil || !ours {
		return err
	}
	if err := execf(ctx, conn, "ALTER ROLE %s NOLOGIN", name); err != nil {
		return err
	}
	if err := m.terminate(ctx, conn, name); err != nil {
		return err
	}
	// Code in the database can have made something as this login, and an owner
	// can have granted it something.
	return m.dropRole(ctx, conn, name, nil)
}

// asTemp runs fn on a connection of a temporary login to a database.
func (m *Manager) asTemp(ctx context.Context, database string, login backup.AppLogin, fn func(c *pgx.Conn) error) error {
	cfg := m.pool.Config().ConnConfig.Copy()
	cfg.Database, cfg.User, cfg.Password = database, login.Role, login.Password
	// Settings of DeskDB's own sessions do not belong here. What the owner of
	// the database set must not end the work either.
	cfg.RuntimeParams = map[string]string{"application_name": "deskdb-backup", "statement_timeout": "0",
		"idle_in_transaction_session_timeout": "0", "default_transaction_read_only": "off"}
	c, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return fmt.Errorf("pgconn: open %s: %w", database, err)
	}
	defer func() { _ = c.Close(context.WithoutCancel(ctx)) }()
	return fn(c)
}

func isCode(err error, code string) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == code
}

// appCopy implements backup.AppCopy.
type appCopy struct {
	m     *Manager
	login backup.AppLogin
	name  string
	// l is the login of the app database it is for; without one it is the
	// scratch database of a drill, owned by the temporary login.
	l *Login
	// job is the restore job it is for, if any (withRestoreJob).
	job   *uuid.UUID
	lock  *pgxpool.Conn // holds the lock that keeps the sweep away
	ended bool
}

func (c *appCopy) Database() string       { return c.name }
func (c *appCopy) Login() backup.AppLogin { return c.login }

func (c *appCopy) Owner() string {
	if c.l == nil {
		return ""
	}
	return c.l.Role
}

func (c *appCopy) databaseOwner() string {
	if c.l == nil {
		return c.login.Role
	}
	return c.l.Role
}

// copyTag is in the name of every working database of this DeskDB.
func copyTag(database string) string {
	sum := sha256.Sum256([]byte(database))
	return hex.EncodeToString(sum[:4])
}

func newCopyName(kind, database string) (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "deskdb_app" + kind + "_" + copyTag(database) + "_" + hex.EncodeToString(b[:]), nil
}

const copyLock = `hashtextextended('deskdb.pgconn.copy:' || $1::text, 0)`

// Scratch implements backup.Apps.
func (a *Apps) Scratch(ctx context.Context) (backup.AppCopy, error) {
	if err := a.m.ready(ctx); err != nil {
		return nil, err
	}
	return a.m.newCopy(ctx, "drill", nil)
}

// Copy implements backup.Apps. The database may be missing, and so may its
// login's role, as after a restore of DeskDB on another server: the role is
// then made, without a password.
func (a *Apps) Copy(ctx context.Context, database string) (backup.AppCopy, error) {
	m := a.m
	if err := m.ready(ctx); err != nil {
		if errors.Is(err, ErrNotManager) {
			err = fmt.Errorf("%w: %w", backup.ErrAppsUnavailable, err)
		}
		return nil, err
	}
	found, err := appLogin(ctx, m.pool, database)
	if err != nil {
		return nil, err
	}
	var l Login
	_, err = m.withLogin(ctx, found.ID, true, func(conn *pgx.Conn) error {
		var err error
		if l, err = readLogin(ctx, conn, found.ID, ""); err != nil {
			return err
		}
		if err := l.validate(); err != nil {
			return err
		}
		if l.State == StateDropping {
			return fmt.Errorf("%s is being dropped", database)
		}
		r, err := readRole(ctx, conn, l.Role)
		if err != nil {
			return err
		}
		if r != nil && r.foreign != "" {
			return fmt.Errorf("the role of %s belongs to the DeskDB database %q on the same server", database, r.foreign)
		}
		if r == nil {
			if l.verifier != "" {
				err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error { return m.createRole(ctx, tx, l) })
			} else {
				_, err = m.recreate(ctx, conn, l)
			}
			if err != nil {
				return err
			}
		}
		have, err := databaseOwner(ctx, m.pool, database)
		if err == nil && have != "" && have != l.Role {
			err = fmt.Errorf("there is a database %s that its login does not own", database)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return m.newCopy(ctx, "new", &l)
}

type restoreJobKey struct{}

// withRestoreJob tells the copy that is made under ctx which job it is for.
// The backup engine is between the two and has no use for it.
func withRestoreJob(ctx context.Context, job uuid.UUID) context.Context {
	return context.WithValue(ctx, restoreJobKey{}, job)
}

func (m *Manager) newCopy(ctx context.Context, kind string, l *Login) (_ *appCopy, err error) {
	name, err := newCopyName(kind, m.pool.Config().ConnConfig.Database)
	if err != nil {
		return nil, err
	}
	login, ver, err := newTempLogin()
	if err != nil {
		return nil, err
	}
	c := &appCopy{m: m, login: login, name: name, l: l}
	if job, ok := ctx.Value(restoreJobKey{}).(uuid.UUID); ok {
		c.job = &job
	}
	if c.lock, err = m.pool.Acquire(ctx); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			c.Discard()
		}
	}()
	if _, err = c.lock.Exec(ctx, `SELECT pg_advisory_lock(`+copyLock+`)`, name); err != nil {
		return nil, err
	}
	var of []string
	if l != nil {
		of = []string{l.Role}
	}
	if err = m.createTemp(ctx, login.Role, ver, tempLife, of...); err != nil {
		return nil, err
	}
	err = c.locked(ctx, func(ctx context.Context, conn *pgx.Conn) error {
		if err := execf(ctx, conn, "CREATE DATABASE %s OWNER %s TEMPLATE template0", name, c.databaseOwner()); err != nil {
			return err
		}
		return execf(ctx, conn, "REVOKE ALL ON DATABASE %s FROM PUBLIC", name)
	})
	return c, err
}

// locked runs fn on a connection that may act for the owner of the copy,
// holding the login's lock when there is one.
func (c *appCopy) locked(ctx context.Context, fn func(ctx context.Context, conn *pgx.Conn) error) error {
	if c.l == nil {
		return actAs(ctx, c.m.pool, c.login.Role, fn)
	}
	_, err := c.m.withLogin(ctx, c.l.ID, true, func(*pgx.Conn) error { return AsLogin(ctx, c.m.pool, *c.l, fn) })
	return err
}

// Discard implements backup.AppCopy.
func (c *appCopy) Discard() {
	if c.ended {
		return
	}
	c.ended = true
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	m := c.m
	warn := func(err error) {
		if err != nil {
			m.log.Warn("pgconn: a working copy could not be cleared away yet", "database", c.name, "err", err)
		}
	}
	// Its sessions first: nobody else may end them.
	var made bool
	if err := m.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, c.name).Scan(&made); err != nil {
		warn(err)
	}
	if made {
		warn(m.withConn(ctx, func(conn *pgx.Conn) error { return m.terminate(ctx, conn, c.login.Role) }))
		warn(c.locked(ctx, func(ctx context.Context, conn *pgx.Conn) error {
			return m.dropDatabase(ctx, conn, c.name)
		}))
	}
	m.endTemp(ctx, c.login.Role)
	c.unlock(ctx)
}

func (c *appCopy) unlock(ctx context.Context) {
	if _, err := c.lock.Exec(ctx, `SELECT pg_advisory_unlock_all()`); err != nil {
		_ = c.lock.Conn().Close(ctx)
	}
	c.lock.Release()
}

func (m *Manager) withConn(ctx context.Context, fn func(conn *pgx.Conn) error) error {
	return m.pool.AcquireFunc(ctx, func(c *pgxpool.Conn) error { return fn(c.Conn()) })
}

// Commit implements backup.AppCopy.
func (c *appCopy) Commit(ctx context.Context) error {
	if c.l == nil || c.ended {
		return errors.New("pgconn: this copy cannot take the place of an app database")
	}
	m, l := c.m, *c.l
	err := m.asTemp(ctx, c.name, c.login, func(conn *pgx.Conn) error {
		if err := execf(ctx, conn, "REASSIGN OWNED BY %s TO %s", c.login.Role, l.Role); err != nil {
			return err
		}
		return c.copySettings(ctx, conn)
	})
	if err != nil {
		return err
	}
	if err := m.dropTemp(ctx, c.login.Role); err != nil {
		return err
	}
	old, err := newCopyName("old", m.pool.Config().ConnConfig.Database)
	if err != nil {
		return err
	}
	_, err = m.withLogin(ctx, l.ID, true, func(conn *pgx.Conn) error {
		cur, err := readLogin(ctx, conn, l.ID, "")
		if err != nil {
			return err
		}
		if cur.State == StateDropping {
			return fmt.Errorf("%s is being dropped", l.Database)
		}
		return m.swap(ctx, conn, l, c.name, old, c.job)
	})
	if err != nil {
		return err
	}
	c.ended = true
	c.unlock(context.WithoutCancel(ctx))
	return nil
}

// copySettings gives the copy the settings that the app database has: those
// of the database and those of its login in it. A dump does not hold them.
// conn is the temporary login's, on the copy.
func (c *appCopy) copySettings(ctx context.Context, conn *pgx.Conn) error {
	rows, err := c.m.pool.Query(ctx, `
		SELECT s.setrole <> 0, split_part(x, '=', 1), substr(x, strpos(x, '=') + 1)
		FROM pg_db_role_setting s JOIN pg_database d ON d.oid = s.setdatabase, unnest(s.setconfig) x
		WHERE d.datname = $1 AND (s.setrole = 0 OR s.setrole = to_regrole($2))`, c.l.Database, c.l.Role)
	if err != nil {
		return fmt.Errorf("pgconn: read the database's settings: %w", err)
	}
	type setting struct {
		OfRole     bool
		Key, Value string
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[setting])
	if err != nil {
		return fmt.Errorf("pgconn: read the database's settings: %w", err)
	}
	if have, err := databaseOwner(ctx, c.m.pool, c.l.Database); err != nil {
		return err
	} else if have == "" {
		for _, kv := range appTimeouts {
			all = append(all, setting{Key: kv[0], Value: kv[1]})
		}
	}
	for _, s := range all {
		if s.Key == "role" || s.Key == "session_authorization" {
			continue
		}
		// FROM CURRENT keeps a list, such as search_path, as it is.
		err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if err := execf(ctx, tx, "SET LOCAL ROLE %s", c.l.Role); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `SELECT pg_catalog.set_config($1, $2, true)`, s.Key, s.Value); err != nil {
				return err
			}
			if s.OfRole {
				return execf(ctx, tx, "ALTER ROLE %s IN DATABASE %s SET "+settingName(s.Key)+" FROM CURRENT", c.l.Role, c.name)
			}
			return execf(ctx, tx, "ALTER DATABASE %s SET "+settingName(s.Key)+" FROM CURRENT", c.name)
		})
		if conn.IsClosed() {
			return err
		}
		if err != nil {
			c.m.log.Warn("pgconn: a setting of an app database was not carried over", "database", c.l.Database, "setting", s.Key, "err", err)
		}
	}
	return nil
}

var settingRE = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_$]*(\.[a-zA-Z_][a-zA-Z0-9_$]*)*$`)

// settingName is a setting's name for a statement built by execf.
func settingName(key string) string {
	if !settingRE.MatchString(key) {
		return `"?"` // PostgreSQL refuses it
	}
	return key
}

// swap puts the database copyName in the place of the login's, which gets the
// name old and is then dropped. The restore job it is for, if any, is recorded
// in the same transaction. The caller holds the login's lock.
func (m *Manager) swap(ctx context.Context, conn *pgx.Conn, l Login, copyName, old string, job *uuid.UUID) error {
	have, err := databaseOwner(ctx, m.pool, l.Database)
	if err != nil {
		return err
	}
	if have != "" && have != l.Role {
		return fmt.Errorf("there is a database %s that its login does not own", l.Database)
	}
	return AsLogin(ctx, m.pool, l, func(ctx context.Context, c *pgx.Conn) error {
		if have != "" {
			// Nobody new comes in while the sessions end.
			if err := execf(ctx, c, "ALTER DATABASE %s ALLOW_CONNECTIONS false", l.Database); err != nil {
				return err
			}
		}
		deadline := time.Now().Add(swapWait)
		for {
			err := m.endSessionsIn(ctx, conn, c, l.Database)
			if err == nil {
				err = pgx.BeginFunc(ctx, c, func(tx pgx.Tx) error {
					if have != "" {
						if err := execf(ctx, tx, "ALTER DATABASE %s RENAME TO %s", l.Database, old); err != nil {
							return err
						}
					}
					if err := execf(ctx, tx, "ALTER DATABASE %s RENAME TO %s", copyName, l.Database); err != nil {
						return err
					}
					_, err := tx.Exec(ctx, `UPDATE deskdb.app_databases SET provisioned_at = now(), restored_job = COALESCE($2, restored_job)
						WHERE login_id = $1`, l.ID, job)
					return err
				})
			}
			if err == nil {
				break
			}
			if isCode(err, "55006") && time.Now().Before(deadline) && ctx.Err() == nil {
				time.Sleep(200 * time.Millisecond) // a session is still there
				continue
			}
			if have != "" {
				rctx := context.WithoutCancel(ctx)
				if rerr := execf(rctx, m.pool, "ALTER DATABASE %s ALLOW_CONNECTIONS true", l.Database); rerr != nil {
					err = errors.Join(err, rerr) // the sweep opens it
				}
			}
			return err
		}
		if have != "" {
			if err := m.dropDatabase(ctx, c, old); err != nil {
				m.log.Warn("pgconn: the replaced app database could not be dropped yet", "database", old, "err", err)
			}
		}
		return nil
	})
}

// endSessionsIn ends the sessions in an app database: those of its login, on
// asApp, those of temporary logins, such as a backup's, and those of other
// logins that the owner let in.
func (m *Manager) endSessionsIn(ctx context.Context, conn, asApp *pgx.Conn, database string) error {
	if _, err := asApp.Exec(ctx, `SELECT pg_terminate_backend(a.pid) FROM pg_stat_activity a
		JOIN pg_database d ON d.oid = a.datid WHERE d.datname = $1 AND a.usesysid = d.datdba`, database); err != nil {
		return fmt.Errorf("pgconn: end the sessions of %s: %w", database, err)
	}
	if err := m.endTempSessions(ctx, conn, database); err != nil {
		return err
	}
	return m.endVisitors(ctx, database)
}

// endTempSessions leaves out the owner of the database, which is a temporary
// login in a drill: the caller acts for it, and terminate would take that right.
func (m *Manager) endTempSessions(ctx context.Context, conn *pgx.Conn, database string) error {
	temps, err := collect[string](ctx, conn, `SELECT DISTINCT a.usename::text FROM pg_stat_activity a
		JOIN pg_database d ON d.oid = a.datid WHERE d.datname = $1 AND a.usename ~ $2 AND a.usesysid <> d.datdba`, database, tempPattern)
	if err != nil {
		return err
	}
	for _, t := range temps {
		if err := m.terminate(ctx, conn, t); err != nil {
			return err
		}
	}
	return nil
}

// sweepCopies clears away what a process that died in a backup or restore
// left: temporary logins that are over, and working databases nobody uses.
func (m *Manager) sweepCopies(ctx context.Context) error {
	var errs []error
	names, err := collect[string](ctx, m.pool, `SELECT datname::text FROM pg_database WHERE datname ~ $1 AND split_part(datname, '_', 3) = $2`,
		copyPattern, copyTag(m.pool.Config().ConnConfig.Database))
	errs = append(errs, err)
	for _, name := range names {
		if err := m.sweepCopy(ctx, name); err != nil {
			errs = append(errs, fmt.Errorf("pgconn: drop the leftover database %s: %w", name, err))
		}
	}
	over, err := collect[string](ctx, m.pool, `SELECT rolname::text FROM pg_roles WHERE rolname ~ $1 AND rolvaliduntil < now()
		AND shobj_description(oid, 'pg_authid') = $2 || current_database()`, tempPattern, tempTag)
	errs = append(errs, err)
	for _, name := range over {
		errs = append(errs, m.dropTemp(ctx, name))
	}
	return errors.Join(errs...)
}

func (m *Manager) sweepCopy(ctx context.Context, name string) error {
	return m.withConn(ctx, func(conn *pgx.Conn) error {
		var got bool
		if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(`+copyLock+`)`, name).Scan(&got); err != nil || !got {
			return err // somebody works with it
		}
		defer func() {
			if _, err := conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(`+copyLock+`)`, name); err != nil {
				_ = conn.Close(ctx)
			}
		}()
		role, err := databaseOwner(ctx, m.pool, name)
		if err != nil || role == "" {
			return err
		}
		drop := func(ctx context.Context, c *pgx.Conn) error {
			return m.dropDatabase(ctx, c, name)
		}
		if tempRE.MatchString(role) {
			if err := actAs(ctx, m.pool, role, drop); err != nil {
				return err
			}
			return m.dropTemp(ctx, role)
		}
		if k, ok := KindOfRole(role); !ok || k != KindApp {
			return fmt.Errorf("it belongs to %s", role)
		}
		var id uuid.UUID
		err = conn.QueryRow(ctx, `SELECT id FROM deskdb.pg_logins WHERE role_name = $1`, role).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return actAs(ctx, m.pool, role, drop)
		}
		if err != nil {
			return err
		}
		_, err = m.withLogin(ctx, id, false, func(*pgx.Conn) error { return actAs(ctx, m.pool, role, drop) })
		return err
	})
}

// missingDatabase says whether an app database was made once and is not on
// the server now.
func missingDatabase(ctx context.Context, q db.Querier, login uuid.UUID) (bool, error) {
	var missing bool
	err := q.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM deskdb.app_databases a JOIN deskdb.pg_logins l ON l.id = a.login_id
		               WHERE l.id = $1 AND a.provisioned_at IS NOT NULL
		                 AND NOT EXISTS (SELECT 1 FROM pg_database d WHERE d.datname = l.database_name))`, login).Scan(&missing)
	if err != nil {
		return false, fmt.Errorf("pgconn: look for the database: %w", err)
	}
	return missing, nil
}

// refuseMissing keeps a missing database from being made again empty.
func refuseMissing(ctx context.Context, q db.Querier, login uuid.UUID) error {
	missing, err := missingDatabase(ctx, q, login)
	if err != nil || !missing {
		return err
	}
	return kernel.Conflict("The database is not on the server, as after a restore of DeskDB on another one. Restore it from a backup, or start with an empty one.")
}
