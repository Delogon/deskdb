package pgconn

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/sqlaccess"
)

// lockWait is how long a build waits for running statements and for a change
// of the base's tables. Statements that still run then are ended.
const lockWait = 5 * time.Second

var (
	// errReaders: sessions of the login itself are in the way.
	errReaders = errors.New("pgconn: open transactions of the connection keep its views")
	// errBaseBusy: the base's tables are being changed.
	errBaseBusy = errors.New("pgconn: the base's tables are being changed")
)

// condition is the condition of every view of a connection. It is true, or
// raises an error that says why not: an empty answer would look like an empty
// table. It reads the rows of the connection and its login at each statement,
// so what is committed there counts at once.
func condition(loginID uuid.UUID) string {
	const prefix = "DeskDB: "
	text := func(s string) string { return sqlbuilder.Literal(prefix + s) }
	return "COALESCE((SELECT CASE" +
		" WHEN l.state NOT IN ('active', 'pending') THEN " + text("this read connection is switched off") +
		" WHEN c.expires_at <= pg_catalog.clock_timestamp() THEN " + text("this read connection has expired") +
		" WHEN EXISTS (SELECT 1 FROM deskdb.pg_read_changes m WHERE m.connection_id = c.id AND m.kind <> 'grow') THEN " +
		text("the base or your access to it has changed, and the views are being built again. Try again in a few seconds") +
		" ELSE 'true' END FROM deskdb.pg_read_connections c JOIN deskdb.pg_logins l ON l.id = c.login_id WHERE c.login_id = " +
		sqlbuilder.Literal(loginID.String()) + "::uuid), " + text("this read connection was revoked") + ")::boolean"
}

// baseLockKey keeps a build away from a change that drops or retypes what the
// views read (BeforeStorageChange).
func baseLockKey(baseID uuid.UUID) string { return "pgconn.read:" + baseID.String() }

func lockBase(ctx context.Context, tx pgx.Tx, baseID uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, baseLockKey(baseID))
	return err
}

// Provision builds the views of a read connection, or disables its login when
// the member has no access any more.
func (r *Reads) Provision(ctx context.Context, owner *pgxpool.Pool, l Login) error {
	c, err := oneConnection(ctx, owner, `c.login_id = $1`, l.ID)
	if err != nil {
		return err
	}
	tag, err := owner.Exec(ctx, `DELETE FROM deskdb.pg_read_changes WHERE connection_id = $1 AND kind = 'evict'`, c.ID)
	if err != nil {
		return fmt.Errorf("pgconn: read the changes: %w", err)
	}
	if tag.RowsAffected() > 0 {
		if err := r.manager.endTransactions(ctx, owner, l.Role); err != nil {
			return err
		}
	}
	for range 3 {
		err = pgx.BeginFunc(ctx, owner, func(tx pgx.Tx) error { return r.build(ctx, tx, l) })
		if !errors.Is(err, errReaders) {
			break
		}
		if err := r.manager.endTransactions(ctx, owner, l.Role); err != nil {
			return err
		}
	}
	if errors.Is(err, errBaseBusy) && c.fingerprint != "" {
		// The marks stay, so nothing opens too early. The change that is under
		// way queues a build when it commits, and the sweep asks again.
		r.log.Info("pgconn: the views of a read connection wait for a change of the base", "role", l.Role)
		return nil
	}
	return err
}

func (r *Reads) build(ctx context.Context, tx pgx.Tx, l Login) error {
	if err := db.SetLocalTimeouts(ctx, tx, db.KeepTimeout, lockWait); err != nil {
		return fmt.Errorf("pgconn: limit the wait: %w", err)
	}
	c, err := oneConnection(ctx, tx, `c.login_id = $1`, l.ID)
	if err != nil {
		return err
	}
	if err := lockBase(ctx, tx, c.BaseID); err != nil {
		return waited(err, errBaseBusy)
	}
	// The order matters: what a mark stands for was committed before the mark
	// could be read, so everything read from here on includes it.
	marks, err := collect[int64](ctx, tx, `SELECT id FROM deskdb.pg_read_changes WHERE connection_id = $1`, c.ID)
	if err != nil {
		return err
	}
	if c, err = oneConnection(ctx, tx, `c.login_id = $1`, l.ID); err != nil {
		return err
	}
	layout, reason, err := r.layout(ctx, tx, c)
	if err != nil {
		return err
	}
	if reason != "" {
		tag, err := tx.Exec(ctx, `
			UPDATE deskdb.pg_logins SET state = 'disabled', disabled_at = now(), disabled_reason = $2,
				version = version + 1, updated_at = now()
			WHERE id = $1 AND state IN ('active', 'pending')`, l.ID, reason)
		if err != nil {
			return fmt.Errorf("pgconn: disable the login: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		return recordDisable(ctx, tx, c, reason)
	}
	ddl := layout.DDL(condition(l.ID), l.Role)
	fp := sqlaccess.Fingerprint(ddl)
	have := -1
	if err := tx.QueryRow(ctx, `
		SELECT CASE WHEN to_regnamespace($1) IS NULL THEN -1
		            ELSE (SELECT count(*) FROM pg_class c WHERE c.relnamespace = to_regnamespace($1) AND c.relkind = 'v') END`,
		layout.Schema).Scan(&have); err != nil {
		return fmt.Errorf("pgconn: count the views: %w", err)
	}
	if fp != c.fingerprint || have != len(layout.Views) {
		// By itself first, to tell the connection's own sessions, which hold
		// the views, from a change that holds the tables.
		if _, err := tx.Exec(ctx, "DROP SCHEMA IF EXISTS "+sqlbuilder.Ident(layout.Schema)+" CASCADE"); err != nil {
			return waited(err, errReaders)
		}
		if err := db.ExecAsBases(ctx, tx, ddl...); err != nil {
			return waited(err, errBaseBusy)
		}
	}
	// PostgreSQL refuses the password from then on, whatever else runs.
	until := "infinity"
	if c.ExpiresAt != nil {
		until = c.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	var differs bool
	if err := tx.QueryRow(ctx, `SELECT COALESCE(rolvaliduntil, 'infinity') <> $2::timestamptz FROM pg_roles WHERE rolname = $1`, l.Role, until).Scan(&differs); err != nil {
		return fmt.Errorf("pgconn: read the role: %w", err)
	}
	if differs {
		if _, err := tx.Exec(ctx, "ALTER ROLE "+sqlbuilder.Ident(l.Role)+" VALID UNTIL "+sqlbuilder.Literal(until)); err != nil {
			return fmt.Errorf("pgconn: set the expiry: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM deskdb.pg_read_changes WHERE id = ANY($1)`, marks); err != nil {
		return fmt.Errorf("pgconn: note the changes: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE deskdb.pg_read_connections SET fingerprint = $2, built_at = now() WHERE id = $1`, c.ID, fp); err != nil {
		return fmt.Errorf("pgconn: note the views: %w", err)
	}
	return nil
}

// waited turns a lock timeout into the error that says whose lock it was.
func waited(err, who error) error {
	if db.IsLockTimeout(err) {
		return who
	}
	return fmt.Errorf("pgconn: build the views: %w", err)
}

// layout is what the member may read now, or the reason why nothing at all.
// ctx carries no session or token: the connection is the member's own.
func (r *Reads) layout(ctx context.Context, q db.Querier, c connection) (*sqlaccess.Layout, string, error) {
	switch {
	case !c.userActive:
		return nil, ReasonOwner, nil
	case c.expired:
		return nil, ReasonExpired, nil
	case c.wantsTwoFactor:
		return nil, ReasonTwoFactor, nil
	}
	// Membership first; what narrows it is read again after the fields.
	member := func() (authz.Membership, error) {
		return authz.New(q).MembershipIn(ctx, c.UserID, c.WorkspaceID, c.BaseID)
	}
	m, err := member()
	if kernel.AsNotFound(err) || err == nil && !m.Can(authz.ActionPgConnect) {
		return nil, ReasonNoAccess, nil
	}
	if err != nil {
		return nil, "", err
	}
	l, err := sqlaccess.LoadLayout(ctx, q, sqlaccess.Spec{
		BaseID: c.BaseID, Schema: c.Schema, Personal: c.PersonalData,
		Shown: func(ctx context.Context, _ []uuid.UUID) (sqlaccess.Shown, error) {
			m, err := member()
			if err != nil {
				return nil, err
			}
			return r.access.AccessForMember(ctx, q, c.BaseID, m)
		},
	})
	if err != nil {
		return nil, "", err
	}
	if l.Deleted {
		// Nobody reads a base in the trash. The connection stays, without
		// views, and gets them back with the base.
		l.Views, l.LeftOut, l.PersonalLeftOut = nil, nil, 0
	}
	return l, "", nil
}

// Deprovision drops the views.
func (r *Reads) Deprovision(ctx context.Context, owner *pgxpool.Pool, l Login) error {
	if l.Schema() == "" {
		return errors.New("pgconn: not a read login")
	}
	return pgx.BeginFunc(ctx, owner, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DROP SCHEMA IF EXISTS "+sqlbuilder.Ident(l.Schema())+" CASCADE"); err != nil {
			return fmt.Errorf("pgconn: drop the views: %w", err)
		}
		return nil
	})
}

// BeforeStorageChange drops the views of a base's connections before a column
// or table they read is dropped or retyped (tables.Service.OnStorageChange),
// and before the base is purged (bases.Service.OnPurge). They are built again
// after the commit.
//
// A connection can hold a view for as long as its transaction is open, and it
// can lift its own time limits. So when the views are not free soon, the
// maintenance process, which may, is asked to end those transactions.
func (r *Reads) BeforeStorageChange(ctx context.Context, tx pgx.Tx, baseID uuid.UUID) error {
	if err := lockBase(ctx, tx, baseID); err != nil {
		return fmt.Errorf("pgconn: wait for the views: %w", err)
	}
	list, err := queryConnections(ctx, tx, `c.base_id = $1 AND to_regnamespace('c_' || right(l.role_name, 12)) IS NOT NULL ORDER BY c.id`, baseID)
	if err != nil || len(list) == 0 {
		return err
	}
	drop := func(tx pgx.Tx) error {
		for _, c := range list {
			if _, err := tx.Exec(ctx, "DROP SCHEMA IF EXISTS "+sqlbuilder.Ident(c.Schema)+" CASCADE"); err != nil {
				return fmt.Errorf("pgconn: drop the views: %w", err)
			}
		}
		return nil
	}
	err = db.WithLockTimeout(ctx, tx, 2*time.Second, drop)
	if db.IsLockTimeout(err) {
		if err := r.askToEvict(ctx, list); err != nil {
			return err
		}
		err = drop(tx)
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT deskdb.pg_read_changed(NULL, $1, NULL, 'shrink')`, baseID); err != nil {
		return fmt.Errorf("pgconn: mark the views: %w", err)
	}
	return nil
}

// EndReaders asks for the transactions of a base's connections that hold one
// of its tables to be ended, for a change of a table that waits
// (tables.Service.OnTableBusy). The views stay.
func (r *Reads) EndReaders(ctx context.Context, baseID uuid.UUID) error {
	list, err := queryConnections(ctx, r.pool, `c.base_id = $1 AND EXISTS (
		SELECT 1 FROM pg_stat_activity a JOIN pg_locks k ON k.pid = a.pid JOIN pg_class t ON t.oid = k.relation
		WHERE a.usename = l.role_name AND k.locktype = 'relation' AND k.granted AND a.datname = current_database()
		  AND t.relnamespace = to_regnamespace(quote_ident(b.schema_name))) ORDER BY c.id`, baseID)
	if err != nil || len(list) == 0 {
		return err
	}
	return r.askToEvict(ctx, list)
}

// askToEvict commits on a connection of its own, so that the maintenance
// process sees it while the change waits.
func (r *Reads) askToEvict(ctx context.Context, list []connection) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		for _, c := range list {
			if _, err := tx.Exec(ctx, `INSERT INTO deskdb.pg_read_changes (connection_id, kind) VALUES ($1, 'evict')`, c.ID); err != nil {
				return fmt.Errorf("pgconn: ask for the views: %w", err)
			}
			if err := r.logins.Refresh(ctx, tx, c.LoginID); err != nil && !kernel.AsNotFound(err) {
				return err
			}
		}
		return nil
	})
}
