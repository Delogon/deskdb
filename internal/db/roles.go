package db

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// M5-S09: least-privilege database roles. Three roles, in one database:
//
//   - RoleOwner owns the database, the deskdb schema and everything in it.
//     `deskdb migrate`, `backup`, `restore` and `kit` connect as it.
//   - RoleBases is a group role that nobody logs in as. It owns every base
//     schema (b_*) and everything in them.
//   - RoleApp is what `deskdb serve` connects as. It owns nothing; it is a
//     member of RoleBases, so it can create, alter and drop base schemas and
//     tables, and it has data privileges on the deskdb schema, but it cannot
//     change that schema's structure.
//
// Migration 0047 holds the grants (deskdb.sync_roles). The functions here
// create the roles and adopt an existing install, which needs a superuser.
const (
	RoleOwner = "deskdb_owner"
	RoleBases = "deskdb_bases"
	RoleApp   = "deskdb_app"
)

// dangerousRoles are the predefined roles that give a database role the
// server's files or programs.
var dangerousRoles = []string{"pg_read_server_files", "pg_write_server_files", "pg_execute_server_program"}

// RoleStatus describes the database role of a connection.
type RoleStatus struct {
	// User is current_user.
	User                                                 string
	Superuser, CreateRole, CreateDB, Replication, Bypass bool
	// Dangerous lists the predefined roles with access to server files or
	// programs that User has the privileges of.
	Dangerous []string
	// OwnsSchema reports whether User owns (or has the privileges of the
	// owner of) the deskdb schema: the role can change DeskDB's own tables.
	OwnsSchema bool
	// HasRoles reports whether the three roles of this design exist.
	HasRoles bool
	// InBases reports whether User may act as RoleBases.
	InBases bool
	// RoleMakers lists the roles that must not be able to create roles but
	// can: RoleApp, RoleBases and RoleSQL. Only RoleOwner may (PC01).
	RoleMakers []string
}

// InspectRole reads the attributes of the connection's role.
func InspectRole(ctx context.Context, q Querier) (RoleStatus, error) {
	var st RoleStatus
	err := q.QueryRow(ctx, `
		SELECT r.rolname, r.rolsuper, r.rolcreaterole, r.rolcreatedb, r.rolreplication, r.rolbypassrls,
		       COALESCE((SELECT array_agg(d ORDER BY d) FROM unnest($1::text[]) d
		                 WHERE to_regrole(d) IS NOT NULL AND pg_has_role(current_user, d, 'USAGE')), '{}'),
		       COALESCE((SELECT pg_has_role(current_user, n.nspowner, 'USAGE') FROM pg_namespace n WHERE n.nspname = 'deskdb'), false),
		       to_regrole($2) IS NOT NULL AND to_regrole($3) IS NOT NULL AND to_regrole($4) IS NOT NULL,
		       COALESCE(to_regrole($3) IS NOT NULL AND pg_has_role(current_user, $3, 'MEMBER'), false),
		       COALESCE((SELECT array_agg(m.rolname::text ORDER BY m.rolname) FROM pg_roles m
		                 WHERE m.rolname IN ($3, $4, $5) AND m.rolcreaterole), '{}')
		FROM pg_roles r WHERE r.rolname = current_user`,
		dangerousRoles, RoleOwner, RoleBases, RoleApp, RoleSQL).
		Scan(&st.User, &st.Superuser, &st.CreateRole, &st.CreateDB, &st.Replication, &st.Bypass,
			&st.Dangerous, &st.OwnsSchema, &st.HasRoles, &st.InBases, &st.RoleMakers)
	if err != nil {
		return st, fmt.Errorf("inspect the database role: %w", err)
	}
	return st, nil
}

// Execer runs statements: a connection, a transaction or a pool.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// ExecAsBases runs statements as RoleBases, so that the objects they create
// are owned by it. Every statement that creates an object in a base schema
// (a schema, table, index, sequence or function) goes through it; altering or
// dropping an existing one does not need it, because RoleApp inherits the
// privileges of RoleBases.
//
// The statements run in one round trip and one transaction, and the role is
// reset afterwards, so that the caller's transaction can go on with the
// deskdb schema. A setup without the roles (one role does everything, as
// before) runs the statements as they are.
func ExecAsBases(ctx context.Context, q interface {
	SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults
}, statements ...string) error {
	b := &pgx.Batch{}
	b.Queue(setBasesRoleSQL, RoleBases)
	for _, s := range statements {
		b.Queue(s)
	}
	b.Queue("RESET ROLE")
	res := q.SendBatch(ctx, b)
	var first error
	for i := 0; i < len(statements)+2; i++ {
		if _, err := res.Exec(); err != nil && first == nil {
			first = err
		}
	}
	if err := res.Close(); err != nil && first == nil {
		first = err
	}
	return first
}

// setBasesRoleSQL is SET LOCAL ROLE deskdb_bases when the role exists and the
// connection may use it, and a no-op otherwise.
const setBasesRoleSQL = `SELECT set_config('role',
	CASE WHEN to_regrole($1) IS NOT NULL AND pg_has_role(current_user, $1, 'MEMBER') THEN $1 ELSE current_user END, true)`

// SetBasesRole makes the rest of the transaction create objects as RoleBases,
// for a caller that cannot batch its statements; ResetRole ends it. Prefer
// ExecAsBases.
func SetBasesRole(ctx context.Context, q Execer) error {
	_, err := q.Exec(ctx, setBasesRoleSQL, RoleBases)
	return err
}

// ResetRole undoes SetBasesRole.
func ResetRole(ctx context.Context, q Execer) error {
	_, err := q.Exec(ctx, "RESET ROLE")
	return err
}

// SyncRoles applies the grants of the role design (deskdb.sync_roles of
// migration 0047) and moves every base schema to RoleBases. It does nothing
// without the roles, before migration 0047, and when the connection's role is
// not the owner. A migration run and a restore call it, because both can
// bring in objects with the wrong owner and a deskdb schema without the
// default privileges.
func SyncRoles(ctx context.Context, q Execer) error {
	if _, err := q.Exec(ctx, `
		DO $$ BEGIN
			IF to_regprocedure('deskdb.sync_roles()') IS NOT NULL THEN PERFORM deskdb.sync_roles(); END IF;
			-- M6-A15: the grants of the SQL role (migration 0067).
			IF to_regprocedure('deskdb.sync_sql_grants()') IS NOT NULL THEN PERFORM deskdb.sync_sql_grants(); END IF;
			-- PC03: what the views of read connections need (migration 0101).
			IF to_regprocedure('deskdb.sync_pg_read_grants()') IS NOT NULL THEN PERFORM deskdb.sync_pg_read_grants(); END IF;
		END $$`); err != nil {
		return fmt.Errorf("apply the database role grants: %w", err)
	}
	return nil
}

// Passwords are the passwords of the login roles that EnsureRoles sets; an
// empty one leaves the role's password as it is (a new role without a
// password cannot log in over the network).
type Passwords struct {
	Owner, App string
	// SQL is the password of RoleSQL (M6-A15); ConvertSuperuser uses it.
	SQL string
}

// GeneratePassword returns a random password that is safe inside a URL.
func GeneratePassword() (string, error) {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// EnsureRoles creates the three roles if they are missing and brings their
// attributes to the design: no superuser, REPLICATION or BYPASSRLS, CREATEROLE
// for RoleOwner only, no membership of the predefined roles that read or write server
// files or run programs, the pinned search_path. RoleOwner may create
// databases (the restore check uses a scratch one) and roles: `deskdb maintain`
// makes the PostgreSQL logins of people and apps with it (internal/pgconn).
// It is granted here, whether logins are used or not, because the all-in-one
// image has no superuser later. PostgreSQL lets such a role administer only
// the roles it made, and hand out no attribute it does not have. RoleApp and RoleOwner are
// members of RoleBases. It is idempotent and needs a superuser, or a role with
// CREATEROLE and the privileges it grants.
func EnsureRoles(ctx context.Context, q interface {
	Execer
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, pw Passwords) error {
	if _, err := q.Exec(ctx, `
		DO $$ BEGIN
			IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'deskdb_owner') THEN
				BEGIN
					CREATE ROLE deskdb_owner LOGIN;
				EXCEPTION WHEN duplicate_object OR unique_violation THEN NULL; -- created by a concurrent process
				END;
			END IF;
			IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'deskdb_bases') THEN
				BEGIN
					CREATE ROLE deskdb_bases NOLOGIN;
				EXCEPTION WHEN duplicate_object OR unique_violation THEN NULL; -- created by a concurrent process
				END;
			END IF;
			IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'deskdb_app') THEN
				BEGIN
					CREATE ROLE deskdb_app LOGIN;
				EXCEPTION WHEN duplicate_object OR unique_violation THEN NULL; -- created by a concurrent process
				END;
			END IF;
		END $$`); err != nil {
		return fmt.Errorf("create the database roles: %w", err)
	}
	for _, stmt := range []string{
		"ALTER ROLE deskdb_owner LOGIN CREATEDB CREATEROLE NOSUPERUSER NOREPLICATION NOBYPASSRLS INHERIT",
		"ALTER ROLE deskdb_bases NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS INHERIT",
		"ALTER ROLE deskdb_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS INHERIT",
		"GRANT deskdb_bases TO deskdb_owner",
		"GRANT deskdb_bases TO deskdb_app",
		"REVOKE pg_read_server_files, pg_write_server_files, pg_execute_server_program FROM deskdb_owner, deskdb_bases, deskdb_app",
		// M5-S12: the disk-full guard asks PostgreSQL where its data directory
		// is, to watch that volume, and point-in-time recovery pauses
		// archiving when it runs low. Reading settings is all this gives.
		"GRANT pg_read_all_settings TO deskdb_app",
		// The search path is pinned: the deskdb schema, then the catalog. Nothing
		// resolves to a schema anybody else can write to.
		"ALTER ROLE deskdb_owner SET search_path = deskdb, pg_catalog",
		"ALTER ROLE deskdb_bases SET search_path = deskdb, pg_catalog",
		"ALTER ROLE deskdb_app SET search_path = deskdb, pg_catalog",
		// PC01: a limit that a login cannot lift by itself. Only a superuser may
		// give this right away; without it logins have no such limit.
		`DO $$ BEGIN
			IF (SELECT rolsuper FROM pg_roles WHERE rolname = current_user) THEN
				GRANT SET ON PARAMETER temp_file_limit TO deskdb_owner;
				-- PC04: maintain reloads after it has written the include file of
				-- pg_hba.conf. The grant is per database: this one.
				GRANT EXECUTE ON FUNCTION pg_catalog.pg_reload_conf() TO deskdb_owner;
			END IF;
		END $$`,
		// PC03: PostgreSQL lets every role store large objects and write
		// messages to the WAL, without any right in the database. DeskDB uses
		// neither, and a login that may only read must not fill the disk with
		// them. Only a superuser may close them, in this database.
		closeWritersSQL,
	} {
		if _, err := q.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("configure the database roles (%s): %w", stmt, err)
		}
	}
	for _, p := range []struct{ role, password string }{{RoleOwner, pw.Owner}, {RoleApp, pw.App}} {
		if p.password == "" {
			continue
		}
		var stmt string
		if err := q.QueryRow(ctx, `SELECT format('ALTER ROLE %I PASSWORD %L', $1::text, $2::text)`, p.role, p.password).Scan(&stmt); err != nil {
			return fmt.Errorf("set the password of %s: %w", p.role, err)
		}
		if _, err := q.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("set the password of %s: %w", p.role, err)
		}
	}
	// M6-A15: the login role of read-only SQL.
	return EnsureSQLRole(ctx, q, pw.SQL)
}

const closeWritersSQL = `DO $$ DECLARE f text; BEGIN
	IF (SELECT rolsuper FROM pg_roles WHERE rolname = current_user) THEN
		FOR f IN SELECT p.oid::regprocedure::text FROM pg_proc p
		         WHERE p.pronamespace = 'pg_catalog'::regnamespace
		           AND p.proname IN ('lo_creat', 'lo_create', 'lo_from_bytea', 'lo_put', 'lowrite', 'pg_logical_emit_message')
		           AND has_function_privilege('public', p.oid, 'EXECUTE') LOOP
			EXECUTE format('REVOKE EXECUTE ON FUNCTION %s FROM PUBLIC', f);
		END LOOP;
	END IF;
END $$`

// adoptSQL moves an existing install to the owners of the design: the
// database and the deskdb schema with its objects to RoleOwner, every base
// schema with its objects to RoleBases. It needs a superuser. Indexes, toast
// tables and the sequences of identity columns follow their table's owner, so
// only tables, views and standalone sequences and functions are changed.
const adoptSQL = `
CREATE OR REPLACE FUNCTION pg_temp.adopt(schema_name name, new_owner name) RETURNS void LANGUAGE plpgsql AS $fn$
DECLARE
	r record;
BEGIN
	EXECUTE format('ALTER SCHEMA %I OWNER TO %I', schema_name, new_owner);
	FOR r IN SELECT c.oid::regclass::text AS name FROM pg_class c
	         WHERE c.relnamespace = schema_name::regnamespace AND c.relkind IN ('r', 'p', 'v', 'm', 'f')
	           AND c.relowner <> new_owner::regrole LOOP
		EXECUTE format('ALTER TABLE %s OWNER TO %I', r.name, new_owner);
	END LOOP;
	FOR r IN SELECT c.oid::regclass::text AS name FROM pg_class c
	         WHERE c.relnamespace = schema_name::regnamespace AND c.relkind = 'S' AND c.relowner <> new_owner::regrole
	           AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid
	                           AND d.deptype IN ('a', 'i')) LOOP
		EXECUTE format('ALTER SEQUENCE %s OWNER TO %I', r.name, new_owner);
	END LOOP;
	FOR r IN SELECT p.oid::regprocedure::text AS name FROM pg_proc p
	         WHERE p.pronamespace = schema_name::regnamespace AND p.prokind IN ('f', 'p') AND p.proowner <> new_owner::regrole LOOP
		EXECUTE format('ALTER ROUTINE %s OWNER TO %I', r.name, new_owner);
	END LOOP;
	FOR r IN SELECT t.oid::regtype::text AS name FROM pg_type t
	         WHERE t.typnamespace = schema_name::regnamespace AND t.typtype IN ('e', 'd', 'r', 'm') AND t.typowner <> new_owner::regrole LOOP
		EXECUTE format('ALTER TYPE %s OWNER TO %I', r.name, new_owner);
	END LOOP;
END $fn$;
DO $$
DECLARE
	r record;
BEGIN
	EXECUTE format('ALTER DATABASE %I OWNER TO deskdb_owner', current_database());
	IF to_regnamespace('deskdb') IS NOT NULL THEN
		PERFORM pg_temp.adopt('deskdb', 'deskdb_owner');
	END IF;
	FOR r IN SELECT nspname FROM pg_namespace WHERE nspname LIKE 'b\_%' LOOP
		PERFORM pg_temp.adopt(r.nspname, 'deskdb_bases');
	END LOOP;
END $$`

// Adopt hands an existing install to the roles: the database and the deskdb
// schema to RoleOwner, the base schemas to RoleBases. It needs a superuser and
// leaves a database that already has the right owners as it is.
func Adopt(ctx context.Context, q Execer) error {
	if _, err := q.Exec(ctx, adoptSQL); err != nil {
		return fmt.Errorf("hand the database to the owner roles: %w", err)
	}
	return nil
}

// Conversion is what ConvertSuperuser reports.
type Conversion struct {
	// OwnerURL and AppURL are the connection URLs of the two login roles. A
	// URL has no password when the role existed already and kept its own.
	OwnerURL, AppURL string
	// NewRoles is true when this call created the roles.
	NewRoles bool
	// SQLURL is the connection URL of RoleSQL (M6-A15), for
	// DESKDB_SQL_DATABASE_URL. NewSQLPassword is true when this call set its
	// password, so that the URL carries it.
	SQLURL         string
	NewSQLPassword bool
}

// ConvertSuperuser prepares a database that a superuser connection has run so
// far for the role design: it creates the roles (with generated passwords when
// it creates them), hands the database to them and returns the URLs for the
// two login roles, derived from adminURL. Migration 0047 then sets the grants.
// Passwords the operator gave are used (also for roles that exist). It is
// idempotent.
func ConvertSuperuser(ctx context.Context, adminURL string, given Passwords) (*Conversion, error) {
	conn, err := Connect(ctx, adminURL)
	if err != nil {
		return nil, fmt.Errorf("connect to the database: %w", err)
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	st, err := InspectRole(ctx, conn)
	if err != nil {
		return nil, err
	}
	if !st.Superuser {
		return nil, fmt.Errorf("role %s is not a superuser; create the roles with the statements in docs/INSTALL.md", st.User)
	}
	var existed bool
	if err := conn.QueryRow(ctx, `SELECT to_regrole($1) IS NOT NULL OR to_regrole($2) IS NOT NULL`, RoleOwner, RoleApp).Scan(&existed); err != nil {
		return nil, err
	}
	pw := given
	if !existed && given.Owner == "" && given.App == "" {
		if pw.Owner, err = GeneratePassword(); err != nil {
			return nil, err
		}
		if pw.App, err = GeneratePassword(); err != nil {
			return nil, err
		}
	}
	// M6-A15: the login role of read-only SQL. A new role gets a password of
	// its own; an existing one keeps its password unless the operator gave one.
	var sqlExisted bool
	if err := conn.QueryRow(ctx, `SELECT to_regrole($1) IS NOT NULL`, RoleSQL).Scan(&sqlExisted); err != nil {
		return nil, err
	}
	if pw.SQL == "" && !sqlExisted {
		if pw.SQL, err = GeneratePassword(); err != nil {
			return nil, err
		}
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := EnsureRoles(ctx, tx, pw); err != nil {
		return nil, err
	}
	if err := Adopt(ctx, tx); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("convert the database: %w", err)
	}
	out := &Conversion{NewRoles: !existed || pw.Owner != "" || pw.App != ""}
	if out.OwnerURL, err = RoleURL(adminURL, RoleOwner, pw.Owner); err != nil {
		return nil, err
	}
	if out.AppURL, err = RoleURL(adminURL, RoleApp, pw.App); err != nil {
		return nil, err
	}
	if out.SQLURL, err = RoleURL(adminURL, RoleSQL, pw.SQL); err != nil {
		return nil, err
	}
	out.NewSQLPassword = pw.SQL != ""
	return out, nil
}

// RoleURL returns the URL of the same database for another user. The password
// of the original is not carried over.
func RoleURL(raw, user, password string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("the database URL cannot be read")
	}
	if password != "" {
		u.User = url.UserPassword(user, password)
	} else {
		u.User = url.User(user)
	}
	q := u.Query()
	q.Del("password")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// ActAs returns the URL with the option that makes every connection switch to
// the role right after it connects, for a connection that is allowed to (a
// superuser, or a member). The commands use it to run as the owner while the
// session user is the superuser that converted the database.
func ActAs(raw, role string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("the database URL cannot be read")
	}
	q := u.Query()
	q.Del("options")
	raw = strings.ReplaceAll(url.QueryEscape("-c role="+role), "+", "%20") // a space, not a plus
	if rest := q.Encode(); rest != "" {
		u.RawQuery = rest + "&options=" + raw
	} else {
		u.RawQuery = "options=" + raw
	}
	return u.String(), nil
}

// M6-A15: read-only SQL for agents (docs/SQL.md).

// RoleSQL is the login role that agent statements run as. It is a member of
// no role and has no privilege except CONNECT on the database and SELECT on
// the views of the bases with SQL access on (granted per view by
// internal/sqlaccess). Its settings make every transaction read-only and
// bound its time, memory and temporary files.
const RoleSQL = "deskdb_sql"

// SQLRoleSettings are the role settings of RoleSQL. internal/sqlaccess checks
// them at startup.
var SQLRoleSettings = map[string]string{
	"default_transaction_read_only":       "on",
	"statement_timeout":                   "15s",
	"idle_in_transaction_session_timeout": "30s",
	"temp_file_limit":                     "64MB",
	"work_mem":                            "4MB",
}

// SQLRoleConnectionLimit is RoleSQL's connection limit: the server keeps one
// connection, and one more covers a restart that overlaps.
const SQLRoleConnectionLimit = 2

// EnsureSQLRole creates RoleSQL if it is missing and brings its attributes,
// memberships and settings to the design. An empty password leaves the
// role's password as it is. It is idempotent and needs a superuser, or a role
// with CREATEROLE. EnsureRoles calls it, so the superuser conversion creates
// the role; SQL access stays unused until DESKDB_SQL_DATABASE_URL is set.
func EnsureSQLRole(ctx context.Context, q interface {
	Execer
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, password string) error {
	if _, err := q.Exec(ctx, `
		DO $$ BEGIN
			IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'deskdb_sql') THEN
				BEGIN
					CREATE ROLE deskdb_sql LOGIN;
				EXCEPTION WHEN duplicate_object OR unique_violation THEN NULL; -- created by a concurrent process
				END;
			END IF;
		END $$`); err != nil {
		return fmt.Errorf("create the SQL role: %w", err)
	}
	stmts := []string{
		fmt.Sprintf("ALTER ROLE deskdb_sql LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOREPLICATION NOBYPASSRLS CONNECTION LIMIT %d", SQLRoleConnectionLimit),
		// A member of no role: drop every membership it has.
		`DO $$ DECLARE r record; BEGIN
			FOR r IN SELECT g.rolname FROM pg_auth_members m JOIN pg_roles g ON g.oid = m.roleid
			         WHERE m.member = 'deskdb_sql'::regrole LOOP
				EXECUTE format('REVOKE %I FROM deskdb_sql', r.rolname);
			END LOOP;
		END $$`,
		"ALTER ROLE deskdb_sql SET search_path = pg_catalog",
	}
	for _, k := range sortedKeys(SQLRoleSettings) {
		stmts = append(stmts, fmt.Sprintf("ALTER ROLE deskdb_sql SET %s = '%s'", k, SQLRoleSettings[k]))
	}
	for _, stmt := range stmts {
		if _, err := q.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("configure the SQL role (%s): %w", strings.SplitN(stmt, "\n", 2)[0], err)
		}
	}
	if password == "" {
		return nil
	}
	var stmt string
	if err := q.QueryRow(ctx, `SELECT format('ALTER ROLE %I PASSWORD %L', $1::text, $2::text)`, RoleSQL, password).Scan(&stmt); err != nil {
		return fmt.Errorf("set the password of %s: %w", RoleSQL, err)
	}
	if _, err := q.Exec(ctx, stmt); err != nil {
		return fmt.Errorf("set the password of %s: %w", RoleSQL, err)
	}
	return nil
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
