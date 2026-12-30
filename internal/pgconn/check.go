package pgconn

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/db"
)

// The self-check compares every login with the design, from the catalog. It
// looks at everything a role has, not only at what this package grants:
// pg_shdepend lists each object, in any database of the server, that a role
// owns or is named in the grants of. Logins inherit nothing and are members
// of no role, so that, what PUBLIC has, and the role's own attributes are all
// there is.
//
// What a check cannot see: a login may change its own password and session
// settings, as every PostgreSQL role may.

// Finding is one thing the check found wrong.
type Finding struct {
	// Role is the PostgreSQL role, LoginID its row when there is one.
	Role    string
	LoginID uuid.UUID
	// Check is a stable name: orphan, attributes, login, member_of, members,
	// grant, privilege, owns, public, connect, shared, function, database,
	// row, manager, locks, owner_inactive.
	Check  string
	Detail string
	// Off reports whether the role cannot log in now. False: the role could
	// not be changed, and somebody has to act.
	Off bool
}

func (f Finding) String() string { return f.Check + ": " + f.Detail }

// describe joins findings into one line for a row, the audit log and the
// alert.
func describe(findings []Finding) string {
	const most = 5
	var parts []string
	for i, f := range findings {
		if i == most {
			parts = append(parts, fmt.Sprintf("and %d more", len(findings)-most))
			break
		}
		parts = append(parts, f.Detail)
	}
	return safeText(strings.Join(parts, "; "))
}

// Report is the result of a check.
type Report struct {
	Findings []Finding
	// Recreated counts the logins whose missing role was made again.
	Recreated int
}

// KeyLogins is the alert of the check.
const KeyLogins = "pgconn.logins"

func init() {
	alerts.Define(alerts.Def{
		Key: KeyLogins, Path: "/admin/scorecard",
		EN: alerts.Text{
			Title: "A PostgreSQL login does not match its design",
			Body: "The check of the PostgreSQL logins found: {findings}. A login that has more than it should is switched off. " +
				"Not switched off, because DeskDB may not change them: {open}. Find out who changed the role, take the change back, and enable or drop the login (docs/INSTALL.md).",
		},
		DE: alerts.Text{
			Title: "Ein PostgreSQL-Zugang entspricht nicht seinem Entwurf",
			Body: "Die Prüfung der PostgreSQL-Zugänge hat gefunden: {findings}. Ein Zugang, der mehr darf als vorgesehen, wird abgeschaltet. " +
				"Nicht abgeschaltet, weil DeskDB sie nicht ändern darf: {open}. Klären Sie, wer die Rolle geändert hat, machen Sie die Änderung rückgängig und schalten Sie den Zugang wieder ein oder löschen Sie ihn (docs/INSTALL.md).",
		},
	})
}

// stuckAfter is how long a login may wait for its job before the check
// queues another.
const stuckAfter = 10 * time.Minute

// Check compares every login with the design, disables what does not match,
// makes missing roles again and raises or clears the alert KeyLogins. It
// returns ErrNotManager under a role that cannot manage logins.
func (m *Manager) Check(ctx context.Context) (Report, error) {
	var rep Report
	st, err := db.InspectRole(ctx, m.pool)
	if err != nil {
		return rep, err
	}
	if !st.Superuser && !st.OwnsSchema {
		return rep, ErrNotManager
	}
	// The server reads this to say whether logins can be made.
	if _, err := m.pool.Exec(ctx, `
		INSERT INTO deskdb.pgconn_state (manager_role, checked_at) VALUES (current_user, now())
		ON CONFLICT (id) DO UPDATE SET manager_role = EXCLUDED.manager_role, checked_at = EXCLUDED.checked_at`); err != nil {
		return rep, fmt.Errorf("pgconn: record the check: %w", err)
	}
	if err := m.noteHBA(ctx); err != nil { // PC07
		// Only the scorecard reads it; the check of the logins goes on.
		m.log.Warn("pgconn: could not note the rules of pg_hba.conf", "err", err)
	}
	if !st.Superuser && !st.CreateRole {
		var n int
		if err := m.pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.pg_logins`).Scan(&n); err != nil {
			return rep, fmt.Errorf("pgconn: count the logins: %w", err)
		}
		if n > 0 {
			// Logins exist that nobody can switch off any more.
			rep.Findings = []Finding{{Role: st.User, Check: "manager",
				Detail: fmt.Sprintf("%s lost the right to create roles, so logins cannot be changed or switched off", st.User)}}
			return rep, m.alert(ctx, rep.Findings, true)
		}
		return rep, ErrNotManager
	}

	roles, err := collect[string](ctx, m.pool, `SELECT rolname::text FROM pg_roles WHERE rolname ~ $1 ORDER BY 1`, managedPattern)
	if err != nil {
		return rep, err
	}
	ids, err := collect[uuid.UUID](ctx, m.pool, `SELECT id FROM deskdb.pg_logins ORDER BY id`)
	if err != nil {
		return rep, err
	}
	var errs []error
	if len(ids) > 0 {
		if err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error { return closeDatabase(ctx, tx) }); err != nil {
			errs = append(errs, err)
		}
		if _, err := m.pool.Exec(ctx, `
			UPDATE deskdb.pg_logins SET last_seen_at = now()
			WHERE role_name IN (SELECT usename FROM pg_stat_activity WHERE usename ~ $1)`, managedPattern); err != nil {
			errs = append(errs, fmt.Errorf("pgconn: note the sessions: %w", err))
		}
	}
	if err := m.closeLockHolders(ctx, ids, &rep); err != nil {
		errs = append(errs, err)
	}
	for _, id := range ids {
		// One that a job is working on is checked by that job.
		_, err := m.withLogin(ctx, id, false, func(conn *pgx.Conn) error { return m.checkLogin(ctx, conn, id, &rep) })
		if err != nil {
			errs = append(errs, err)
		}
	}
	for _, name := range roles {
		if err := m.checkOrphan(ctx, name, &rep); err != nil {
			errs = append(errs, err)
		}
	}
	if err := m.requeueStuck(ctx); err != nil {
		errs = append(errs, err)
	}
	errs = append(errs, m.alert(ctx, rep.Findings, len(errs) == 0))
	return rep, errors.Join(errs...)
}

// checkLogin checks one login while holding its lock.
func (m *Manager) checkLogin(ctx context.Context, conn *pgx.Conn, id uuid.UUID, rep *Report) error {
	rows, err := conn.Query(ctx, `SELECT `+loginColumns+` FROM deskdb.pg_logins WHERE id = $1`, id)
	if err != nil {
		return err
	}
	l, err := pgx.CollectExactlyOneRow(rows, scanLogin)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := l.validate(); err != nil {
		// Never act on the role such a row names.
		rep.Findings = append(rep.Findings, Finding{Role: l.Role, LoginID: id, Check: "row", Detail: err.Error()})
		return nil
	}
	r, err := readRole(ctx, conn, l.Role)
	if err != nil {
		return err
	}
	if r != nil && r.foreign != "" {
		if l.State == StatePending || l.State == StateActive {
			// A restored copy next to the live database.
			_, err = conn.Exec(ctx, `
				UPDATE deskdb.pg_logins SET state = 'disabled', disabled_at = now(), disabled_reason = $2, last_error = $3,
					version = version + 1, updated_at = now() WHERE id = $1`,
				id, ReasonRestored, safeText("the role belongs to the database "+r.foreign))
		}
		return err
	}
	if r == nil {
		if l.State == StateActive || l.State == StateDisabled {
			made, err := m.recreate(ctx, conn, l)
			if made && err == nil {
				rep.Recreated++
			}
			return err
		}
		return nil // its job makes or removes it
	}

	if l.endSessions {
		// The job that changed the password did not get to it. The rest of the
		// check matters more than an error here; it is tried again next time.
		if err := m.endOldSessions(ctx, conn, l); err != nil {
			m.log.Warn("pgconn: sessions with an old password could not be ended", "role", l.Role, "err", err)
		}
	}

	var findings []Finding
	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if err := m.dropSelfGrant(ctx, tx, l.Role); err != nil {
			return err
		}
		var err error
		findings, err = inspect(ctx, tx, l, r)
		return err
	})
	if err != nil {
		return err
	}
	add := func(check, detail string) {
		findings = append(findings, Finding{Role: l.Role, LoginID: id, Check: check, Detail: detail})
	}
	switch {
	case l.State == StateActive && !r.canLogin:
		add("login", l.Role+" was switched off outside DeskDB")
	case l.State != StateActive && l.State != StatePending:
		// Between a request and its job a login that is still open is normal.
		waiting, err := m.hasJob(ctx, conn, id)
		if err != nil {
			return err
		}
		if l.State == StateDisabled && r.canLogin && !waiting {
			add("login", l.Role+" is disabled but could log in")
		} else if err := m.shut(ctx, conn, l.Role, r); err != nil {
			// A finding below says more than this error, such as SUPERUSER.
			m.log.Warn("pgconn: a login could not be closed", "role", l.Role, "err", err)
		}
	}
	if l.Kind == KindRead && l.State == StateActive {
		var active bool
		if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.users WHERE id = $1 AND disabled_at IS NULL)`, l.OwnerUserID).Scan(&active); err != nil {
			return err
		}
		if !active {
			add(ReasonOwner, "the account of "+l.Role+" is not active")
		}
	}
	if l.State == StateActive && len(findings) == 0 {
		missing, err := m.missing(ctx, conn, l)
		if err != nil {
			return err
		}
		if missing != "" && l.Kind == KindRead {
			// Its views went, as in a restore over this database: build them again.
			_, err := m.apply.Enqueue(ctx, conn, applyArgs{LoginID: id})
			return err
		}
		if missing != "" {
			add("database", "there is no "+missing)
		}
	}
	if len(findings) == 0 {
		return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error { return m.repairSettings(ctx, tx, l) })
	}
	off, err := m.disable(ctx, conn, l, r, findings)
	if err != nil {
		return err
	}
	if len(findings) == 1 && findings[0].Check == ReasonOwner && off {
		return nil // expected: an account was closed
	}
	for _, f := range findings {
		f.Off = off
		rep.Findings = append(rep.Findings, f)
	}
	return nil
}

// checkOrphan switches off a role with a login's name that no row stands for.
// Nobody but DeskDB makes such roles, so it was made by hand, or its row was
// lost in a restore. It is not dropped: what it owns may matter to somebody.
func (m *Manager) checkOrphan(ctx context.Context, name string, rep *Report) error {
	c, err := m.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer c.Release()
	conn := c.Conn()
	var f *Finding
	var r *role
	var roleErr error
	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		// Read in this order: a login that is dropped right now is gone from both.
		var known bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.pg_logins WHERE role_name = $1)`, name).Scan(&known); err != nil || known {
			return err
		}
		var err error
		if r, err = readRole(ctx, tx, name); err != nil || r == nil {
			return err
		}
		if r.foreign != "" {
			// Another DeskDB's login. It is none of ours, unless it has
			// something in this database.
			var here bool
			if err := tx.QueryRow(ctx, `
				SELECT EXISTS (SELECT 1 FROM pg_shdepend s JOIN pg_database d ON d.datname = current_database()
				               WHERE s.refclassid = 'pg_authid'::regclass AND s.refobjid = $1
				                 AND (s.dbid = d.oid OR s.classid = 'pg_database'::regclass AND s.objid = d.oid))`, r.oid).Scan(&here); err != nil || !here {
				return err
			}
			f = &Finding{Role: name, Check: "orphan", Detail: fmt.Sprintf("%s belongs to the database %s but has rights in this one", name, r.foreign)}
		} else {
			f = &Finding{Role: name, Check: "orphan", Detail: name + " is not a login of this instance"}
		}
		if r.canLogin {
			roleErr = pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error { return execf(ctx, sp, "ALTER ROLE %s NOLOGIN", name) })
		}
		return nil
	})
	if err != nil || f == nil {
		return err
	}
	if roleErr == nil {
		roleErr = m.endOrphan(ctx, conn, name, r)
	}
	if roleErr != nil {
		m.log.Error("pgconn: a role could not be switched off", "role", name, "err", roleErr)
	}
	f.Off = roleErr == nil
	rep.Findings = append(rep.Findings, *f)
	return nil
}

// endOrphan ends an orphan's sessions if it could have any.
func (m *Manager) endOrphan(ctx context.Context, conn *pgx.Conn, name string, r *role) error {
	if !r.canLogin {
		var n int
		if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE usename = $1`, name).Scan(&n); err != nil || n == 0 {
			return err
		}
	}
	return m.terminate(ctx, conn, name)
}

// inspect lists what a role has beyond its design.
func inspect(ctx context.Context, q db.Querier, l Login, r *role) ([]Finding, error) {
	var out []Finding
	run := func(check, format, sql string, args ...any) error {
		names, err := collect[string](ctx, q, sql, args...)
		if err != nil {
			return fmt.Errorf("%w (check %s)", err, check)
		}
		if len(names) == 0 {
			return nil
		}
		const most = 5
		text := strings.Join(names[:min(most, len(names))], ", ")
		if len(names) > most {
			text += fmt.Sprintf(" and %d more", len(names)-most)
		}
		out = append(out, Finding{Role: l.Role, LoginID: l.ID, Check: check, Detail: fmt.Sprintf(format, l.Role, text)})
		return nil
	}
	schema, database := l.Schema(), l.Database
	type check struct {
		check, format, sql string
		args               []any
	}
	checks := []check{
		{"attributes", "%s has %s", `
			SELECT a FROM pg_roles r, LATERAL (VALUES ('SUPERUSER', r.rolsuper), ('CREATEDB', r.rolcreatedb), ('CREATEROLE', r.rolcreaterole),
				('INHERIT', r.rolinherit), ('REPLICATION', r.rolreplication), ('BYPASSRLS', r.rolbypassrls)) v(a, is_on)
			WHERE r.oid = $1 AND is_on`, []any{r.oid}},
		{"member_of", "%s is a member of %s", `
			SELECT g.rolname::text FROM pg_auth_members m JOIN pg_roles g ON g.oid = m.roleid WHERE m.member = $1 ORDER BY 1`, []any{r.oid}},
		// PostgreSQL makes the role that creates another its administrator,
		// without its privileges and without SET ROLE. That is expected. So is
		// the short-lived login of a backup or restore (appdb_copy.go).
		{"members", "another role may act as or administer %s: %s", `
			SELECT DISTINCT u.rolname::text FROM pg_auth_members m JOIN pg_roles u ON u.oid = m.member
			WHERE m.roleid = $1 AND NOT u.rolsuper
			  AND NOT (NOT m.inherit_option AND NOT m.set_option
			           AND (u.rolname = current_user OR u.oid = (SELECT nspowner FROM pg_namespace WHERE nspname = 'deskdb')))
			  AND NOT (u.rolname ~ $2 AND u.rolvaliduntil < now() + interval '14 hours' AND NOT m.admin_option)
			ORDER BY 1`, []any{r.oid, tempPattern}},
		{"owns", "%s owns %s", dependencies + `
			SELECT what FROM deps WHERE deptype = 'o' AND NOT own_database AND NOT in_own_database ORDER BY 1`, []any{r.oid, schema, database}},
		// What the owner of an app database grants there is that login's
		// doing (see "shared"), not the fault of the role named in it.
		{"grant", "%s has rights on %s", dependencies + `
			SELECT what FROM deps WHERE deptype <> 'o' AND NOT own_database AND NOT in_own_database AND NOT in_other_app AND NOT allowed
			ORDER BY 1`, []any{r.oid, schema, database}},
	}
	switch l.Kind {
	case KindRead:
		checks = append(checks,
			check{"privilege", "%s has more than read rights: %s", `
				WITH acl AS (
					SELECT 'schema ' || nspname AS what, 'USAGE' AS fine, nspacl AS acl FROM pg_namespace WHERE nspname = $2
					UNION ALL
					SELECT 'view ' || c.relname, 'SELECT', c.relacl FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $2
					UNION ALL
					SELECT 'view ' || c.relname, 'SELECT', a.attacl FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid
						JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $2 AND a.attacl IS NOT NULL
					UNION ALL
					SELECT 'the database', 'CONNECT', datacl FROM pg_database WHERE datname = current_database())
				SELECT DISTINCT x.privilege_type || CASE WHEN x.is_grantable THEN ' WITH GRANT OPTION' ELSE '' END || ' on ' || what
				FROM acl, aclexplode(acl.acl) x WHERE x.grantee = $1 AND (x.privilege_type <> fine OR x.is_grantable) ORDER BY 1`, []any{r.oid, schema}},
			check{"function", "the schema of %s holds the function(s) %s", `
				SELECT p.proname::text FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = $1 ORDER BY 1`, []any{schema}},
			// PUBLIC is every role, so what it may do every login may do.
			check{"public", "every role, and so %s, has %s", `
				SELECT 'the use of the schema ' || nspname FROM pg_namespace
				WHERE has_schema_privilege('public', oid, 'USAGE') AND nspname NOT IN ('pg_catalog', 'information_schema') AND nspname NOT LIKE 'pg\_toast%'
				UNION ALL
				SELECT 'the right to create objects in the schema ' || nspname FROM pg_namespace WHERE has_schema_privilege('public', oid, 'CREATE')
				UNION ALL
				SELECT p || ' on the database' FROM unnest(ARRAY['CREATE', 'TEMPORARY']) p WHERE has_database_privilege('public', current_database(), p)
				UNION ALL
				SELECT 'every large object (lo_compat_privileges)' WHERE current_setting('lo_compat_privileges')::boolean
				ORDER BY 1`, nil})
	case KindApp:
		checks = append(checks,
			check{"connect", "%s may connect to %s", `
				SELECT datname::text FROM pg_database WHERE datname = current_database() AND has_database_privilege($1::oid, oid, 'CONNECT')`, []any{r.oid}},
			check{"shared", "the database of %s is open to %s", `
				SELECT DISTINCT CASE WHEN x.grantee = 0 THEN 'every role' ELSE g.rolname::text END
				FROM pg_database d, aclexplode(COALESCE(d.datacl, acldefault('d', d.datdba))) x LEFT JOIN pg_roles g ON g.oid = x.grantee
				WHERE d.datname = $2 AND x.grantee <> $1::oid AND (x.grantee = 0 OR g.rolname ~ $3) ORDER BY 1`, []any{r.oid, database, managedPattern}})
	}
	for _, c := range checks {
		if err := run(c.check, c.format, c.sql, c.args...); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// dependencies lists every object that names the role $1 as owner ('o') or in
// its grants, in every database. $2 is the schema of a read login and $3 the
// database of an app login, whose copies during a restore count as the same;
// the other one is empty.
const dependencies = `
	WITH here AS (SELECT oid FROM pg_database WHERE datname = current_database()),
	own_db AS (SELECT oid FROM pg_database WHERE (datname = $3 OR $3 <> '' AND datname ~ '` + copyPattern + `') AND datdba = $1::oid),
	other_app AS (SELECT d.oid FROM pg_database d JOIN pg_roles o ON o.oid = d.datdba WHERE o.rolname ~ '^deskdb_a_' AND o.oid <> $1::oid),
	deps AS (
		SELECT s.deptype::text AS deptype,
			CASE WHEN s.dbid = 0 OR s.dbid = here.oid THEN COALESCE(pg_describe_object(s.classid, s.objid, s.objsubid), 'an object')
			     ELSE 'an object in the database ' || COALESCE((SELECT datname FROM pg_database WHERE oid = s.dbid), '?') END AS what,
			s.classid = 'pg_database'::regclass AND s.objid IN (SELECT oid FROM own_db) AS own_database,
			s.dbid IN (SELECT oid FROM own_db) AS in_own_database,
			s.dbid IN (SELECT oid FROM other_app) OR (s.classid = 'pg_database'::regclass AND s.objid IN (SELECT oid FROM other_app)) AS in_other_app,
			$2 <> '' AND s.deptype = 'a' AND (
				(s.dbid = 0 AND s.classid = 'pg_database'::regclass AND s.objid = here.oid)
				OR (s.dbid = here.oid AND s.classid = 'pg_namespace'::regclass AND s.objid IN (SELECT oid FROM pg_namespace WHERE nspname = $2))
				OR (s.dbid = here.oid AND s.classid = 'pg_class'::regclass AND s.objid IN
					(SELECT c.oid FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $2 AND c.relkind = 'v'))) AS allowed
		FROM pg_shdepend s, here
		WHERE s.refclassid = 'pg_authid'::regclass AND s.refobjid = $1::oid AND s.classid <> 'pg_auth_members'::regclass)`

// missing names what a login should have but has not, or "".
func (m *Manager) missing(ctx context.Context, q db.Querier, l Login) (string, error) {
	sql, what, name := `SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $2 AND has_schema_privilege($1, oid, 'USAGE'))`,
		"schema with USAGE for the login: ", l.Schema()
	if l.Kind == KindApp {
		sql, what, name = `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $2 AND pg_get_userbyid(datdba) = $1)`,
			"database owned by the login: ", l.Database
	}
	var ok bool
	if err := q.QueryRow(ctx, sql, l.Role, name).Scan(&ok); err != nil {
		return "", fmt.Errorf("pgconn: look for what the login uses: %w", err)
	}
	if ok {
		return "", nil
	}
	return what + name, nil
}

// requeueStuck queues a job for logins that wait for one that is not there:
// the jobs table was restored from another time, or the job ran out of
// attempts while a login was being dropped.
func (m *Manager) requeueStuck(ctx context.Context) error {
	ids, err := collect[uuid.UUID](ctx, m.pool, `
		SELECT id FROM deskdb.pg_logins l
		WHERE state IN ('pending', 'dropping') AND updated_at < now() - $1 * interval '1 second'
		  AND NOT EXISTS (SELECT 1 FROM deskdb.jobs j WHERE j.kind = $2 AND j.state IN ('queued', 'running', 'failed')
		                  AND j.payload->>'loginId' = l.id::text)`, stuckAfter.Seconds(), KindApply)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := m.apply.Enqueue(ctx, m.pool, applyArgs{LoginID: id}); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) hasJob(ctx context.Context, q db.Querier, id uuid.UUID) (bool, error) {
	var has bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.jobs WHERE kind = $1 AND state IN ('queued', 'running', 'failed')
		AND payload->>'loginId' = $2::text)`, KindApply, id.String()).Scan(&has)
	if err != nil {
		return false, fmt.Errorf("pgconn: look for the login's job: %w", err)
	}
	return has, nil
}

// alert raises the alert for the findings, or clears it after a complete
// check that found nothing.
func (m *Manager) alert(ctx context.Context, findings []Finding, complete bool) error {
	if complete || len(findings) > 0 { // PC07: for the scorecard
		if err := m.noteCheck(ctx, findings); err != nil {
			return err
		}
	}
	if m.alerts == nil {
		return nil
	}
	if len(findings) == 0 {
		if !complete {
			return nil
		}
		return m.alerts.Clear(ctx, KeyLogins)
	}
	var open []string
	for _, f := range findings {
		if !f.Off {
			open = append(open, f.Role)
		}
	}
	sev, openText := alerts.SeverityWarning, "-"
	if len(open) > 0 {
		slices.Sort(open)
		sev, openText = alerts.SeverityCritical, strings.Join(slices.Compact(open), ", ")
	}
	return m.alerts.Raise(ctx, KeyLogins, sev, map[string]any{"findings": describe(findings), "open": openText})
}

func collect[T any](ctx context.Context, q db.Querier, sql string, args ...any) ([]T, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("pgconn: read the catalog: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[T])
	if err != nil {
		return nil, fmt.Errorf("pgconn: read the catalog: %w", err)
	}
	return out, nil
}
