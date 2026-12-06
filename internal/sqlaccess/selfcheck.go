package sqlaccess

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/Delogon/deskdb/internal/db"
)

// The self-check proves, from the catalog and as the server's own role, that
// deskdb_sql can do nothing but read the SQL views. It is a positive test:
// every privilege the role has is looked at, so an extra grant by a hosting
// provider or an operator is found too, not only the ones this code makes.
// A failed check makes SQL unavailable on the whole instance.

// Failure is one thing the self-check found.
type Failure struct {
	// Check is a stable name: role, attributes, setting, membership,
	// database, schema_create, schema_usage, relation, extension,
	// statements, definer, large_objects.
	Check  string `json:"check"`
	Detail string `json:"detail"`
}

func (f Failure) String() string { return f.Check + ": " + f.Detail }

// checkLimit bounds how many offending objects one finding lists.
const checkLimit = 5

// SelfCheck runs the check against the database q is connected to. It
// returns no failures when everything holds; the error is for a check that
// could not run.
func SelfCheck(ctx context.Context, q db.Querier) ([]Failure, error) {
	var out []Failure
	fail := func(check, format string, args ...any) {
		out = append(out, Failure{Check: check, Detail: fmt.Sprintf(format, args...)})
	}

	var (
		exists                                                  bool
		super, createdb, createrole, inherit, repl, bypass, can bool
		connlimit                                               int
		config                                                  []string
	)
	if err := q.QueryRow(ctx, `SELECT to_regrole($1) IS NOT NULL`, db.RoleSQL).Scan(&exists); err != nil {
		return nil, fmt.Errorf("sqlaccess: self-check: %w", err)
	}
	if !exists {
		fail("role", "the role %s does not exist", db.RoleSQL)
		return out, nil
	}
	err := q.QueryRow(ctx, `
		SELECT rolsuper, rolcreatedb, rolcreaterole, rolinherit, rolreplication, rolbypassrls, rolcanlogin,
		       rolconnlimit, COALESCE(rolconfig, '{}')
		FROM pg_roles WHERE rolname = $1`, db.RoleSQL).
		Scan(&super, &createdb, &createrole, &inherit, &repl, &bypass, &can, &connlimit, &config)
	if err != nil {
		return nil, fmt.Errorf("sqlaccess: self-check: read the role: %w", err)
	}
	var bad []string
	for _, a := range []struct {
		name string
		on   bool
	}{{"SUPERUSER", super}, {"CREATEDB", createdb}, {"CREATEROLE", createrole}, {"INHERIT", inherit}, {"REPLICATION", repl}, {"BYPASSRLS", bypass}} {
		if a.on {
			bad = append(bad, a.name)
		}
	}
	if len(bad) > 0 {
		fail("attributes", "%s has %s", db.RoleSQL, strings.Join(bad, ", "))
	}
	if !can {
		fail("attributes", "%s cannot log in", db.RoleSQL)
	}
	if connlimit < 1 || connlimit > db.SQLRoleConnectionLimit {
		fail("attributes", "%s has a connection limit of %d instead of %d", db.RoleSQL, connlimit, db.SQLRoleConnectionLimit)
	}
	have := map[string]string{}
	for _, kv := range config {
		k, v, _ := strings.Cut(kv, "=")
		have[strings.ToLower(k)] = strings.ToLower(strings.TrimSpace(v))
	}
	var keys []string
	for k := range db.SQLRoleSettings {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if want := strings.ToLower(db.SQLRoleSettings[k]); have[k] != want {
			fail("setting", "%s has %s = %q instead of %q", db.RoleSQL, k, have[k], db.SQLRoleSettings[k])
		}
	}

	list := func(sql string, args ...any) ([]string, error) {
		rows, err := q.Query(ctx, sql, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var names []string
		for rows.Next() {
			var n string
			if err := rows.Scan(&n); err != nil {
				return nil, err
			}
			names = append(names, n)
		}
		return names, rows.Err()
	}
	some := func(names []string) string {
		if len(names) > checkLimit {
			return strings.Join(names[:checkLimit], ", ") + fmt.Sprintf(" and %d more", len(names)-checkLimit)
		}
		return strings.Join(names, ", ")
	}

	checks := []struct {
		check, sql, format string
	}{
		{"membership", `SELECT g.rolname FROM pg_auth_members m JOIN pg_roles g ON g.oid = m.roleid
			WHERE m.member = to_regrole($1) ORDER BY 1`,
			"%s is a member of %s"},
		{"database", `SELECT p FROM unnest(ARRAY['CREATE', 'TEMPORARY']) p
			WHERE has_database_privilege($1, current_database(), p) ORDER BY 1`,
			"%s has %s on the database"},
		{"schema_create", `SELECT nspname FROM pg_namespace WHERE has_schema_privilege($1, oid, 'CREATE') ORDER BY 1`,
			"%s may create objects in the schema(s) %s"},
		{"schema_usage", `SELECT nspname FROM pg_namespace
			WHERE has_schema_privilege($1, oid, 'USAGE')
			  AND nspname NOT IN ('pg_catalog', 'information_schema') AND nspname NOT LIKE 'pg\_toast%'
			  AND nspname NOT LIKE 'sql\_%' ORDER BY 1`,
			"%s may use the schema(s) %s"},
		{"relation", `SELECT n.nspname || '.' || c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f', 'S')
			  AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg\_%'
			  AND (
			    (n.nspname NOT LIKE 'sql\_%' AND has_any_column_privilege($1, c.oid, 'SELECT'))
			    OR has_table_privilege($1, c.oid, 'INSERT, UPDATE, DELETE, TRUNCATE, REFERENCES, TRIGGER')
			    OR has_any_column_privilege($1, c.oid, 'INSERT, UPDATE, REFERENCES')
			    OR (n.nspname LIKE 'sql\_%' AND c.relkind <> 'v' AND has_any_column_privilege($1, c.oid, 'SELECT')))
			ORDER BY 1`,
			"%s may read or change %s"},
		{"extension", `SELECT extname FROM pg_extension WHERE extname IN ('dblink', 'postgres_fdw') ORDER BY 1`,
			"the extension(s) %[2]s are installed; they let a statement open connections as another role (%[1]s)"},
		{"statements", `SELECT n.nspname || '.pg_stat_statements' FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace
			WHERE e.extname = 'pg_stat_statements' AND has_schema_privilege($1, n.oid, 'USAGE')
			  AND (has_table_privilege($1, to_regclass(quote_ident(n.nspname) || '.pg_stat_statements'), 'SELECT')
			       OR EXISTS (SELECT 1 FROM pg_proc p WHERE p.pronamespace = n.oid AND p.proname = 'pg_stat_statements'
			                  AND has_function_privilege($1, p.oid, 'EXECUTE')))`,
			"%s can read %s, which shows the text of earlier agent statements"},
		{"definer", `SELECT p.oid::regprocedure::text FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
			WHERE p.prosecdef AND n.nspname NOT IN ('pg_catalog', 'information_schema')
			  AND has_schema_privilege($1, n.oid, 'USAGE') AND has_function_privilege($1, p.oid, 'EXECUTE')
			ORDER BY 1`,
			"%s may call the SECURITY DEFINER function(s) %s"},
		{"large_objects", `SELECT 'lo_compat_privileges' WHERE current_setting('lo_compat_privileges')::boolean`,
			"lo_compat_privileges is on, so %s could read every large object (%s)"},
	}
	for _, c := range checks {
		var args []any
		if strings.Contains(c.sql, "$1") {
			args = append(args, db.RoleSQL)
		}
		names, err := list(c.sql, args...)
		if err != nil {
			return nil, fmt.Errorf("sqlaccess: self-check %s: %w", c.check, err)
		}
		if len(names) > 0 {
			fail(c.check, c.format, db.RoleSQL, some(names))
		}
	}
	return out, nil
}
