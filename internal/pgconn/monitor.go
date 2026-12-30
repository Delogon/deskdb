package pgconn

// PC07: what the check in maintain writes down for the setup scorecard, which
// runs as deskdb_app: the result of the self-check, and what pg_hba.conf lets
// outside logins do, which only a role with a grant can read.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/settings"
)

const (
	checkStateKey = "pgconn.state.check"
	hbaStateKey   = "pgconn.state.hba"
)

// CheckState is the result of the last complete check of the logins.
type CheckState struct {
	At time.Time `json:"at"`
	// Findings counts what does not match the design; Open the roles among
	// them that could not be switched off.
	Findings int      `json:"findings"`
	Open     []string `json:"open,omitempty"`
	Text     string   `json:"text,omitempty"`
}

// HBAState is what the last check found in pg_hba_file_rules.
type HBAState struct {
	At time.Time `json:"at"`
	// Readable is false when Role has no right to read the rules.
	Readable bool   `json:"readable"`
	Role     string `json:"role"`
	// Problems are the rules that admit an outside login without TLS or
	// without SCRAM, and lines PostgreSQL cannot read.
	Problems []string `json:"problems,omitempty"`
}

// HBAGrantSQL lets role read the rules, in DeskDB's database, as a superuser.
func HBAGrantSQL(role string) string {
	id := pgx.Identifier{role}.Sanitize()
	return "GRANT SELECT ON pg_catalog.pg_hba_file_rules TO " + id + "; GRANT EXECUTE ON FUNCTION pg_catalog.pg_hba_file_rules() TO " + id + ";"
}

// ReadCheckState returns false when no check has written one.
func ReadCheckState(ctx context.Context, q db.Querier) (CheckState, bool, error) {
	var st CheckState
	ok, err := settings.ReadState(ctx, q, checkStateKey, &st)
	return st, ok, err
}

// ReadHBAState returns false when no check has written one.
func ReadHBAState(ctx context.Context, q db.Querier) (HBAState, bool, error) {
	var st HBAState
	ok, err := settings.ReadState(ctx, q, hbaStateKey, &st)
	return st, ok, err
}

func (m *Manager) noteCheck(ctx context.Context, findings []Finding) error {
	st := CheckState{At: time.Now(), Findings: len(findings)}
	if len(findings) > 0 {
		st.Text = describe(findings)
	}
	for _, f := range findings {
		if !f.Off {
			st.Open = append(st.Open, f.Role)
		}
	}
	slices.Sort(st.Open)
	st.Open = slices.Compact(st.Open)
	return settings.WriteState(ctx, m.pool, checkStateKey, st)
}

// hbaRule is one line of pg_hba_file_rules with what SQL can tell about it.
type hbaRule struct {
	Line                  int
	Type, Address, Method string
	Netmask, Error        string
	// Logins: the line's users include outside logins; Databases: its
	// databases include DeskDB's or an app database.
	Logins, Databases     bool
	AllUsers, AllDatabase bool
}

func (r hbaRule) loopback() bool {
	return r.Address == "samehost" || r.Address == "localhost" || r.Address == "::1" ||
		strings.HasPrefix(r.Address, "127.") && strings.HasPrefix(r.Netmask, "255.")
}

// judgeHBA returns what is wrong with the rules, in their order: the first
// line that matches a connection decides it.
func judgeHBA(rules []hbaRule) []string {
	var problems []string
	tlsOnly := false // an earlier line refuses everything without TLS
	for _, r := range rules {
		if r.Error != "" {
			problems = append(problems, fmt.Sprintf("line %d cannot be read: %s", r.Line, r.Error))
			continue
		}
		if r.Type == "local" || r.loopback() || !r.Logins || !r.Databases {
			continue
		}
		everything := r.AllUsers && r.AllDatabase && r.Address == "all"
		if r.Method == "reject" {
			if everything && r.Type == "hostnossl" {
				tlsOnly = true
			}
			if everything && r.Type == "host" {
				break
			}
			continue
		}
		var wrong []string
		switch r.Type {
		case "hostssl":
		case "hostnossl":
			if tlsOnly {
				continue
			}
			wrong = append(wrong, "without TLS")
		case "hostgssenc":
			wrong = append(wrong, "without TLS")
		default:
			if !tlsOnly {
				wrong = append(wrong, "without TLS")
			}
		}
		if r.Method != "scram-sha-256" {
			wrong = append(wrong, "with "+r.Method+" instead of SCRAM")
		}
		if len(wrong) > 0 {
			problems = append(problems, fmt.Sprintf("line %d (%s %s) accepts logins %s", r.Line, r.Type, r.Address, strings.Join(wrong, " and ")))
		}
	}
	if len(problems) > 5 {
		problems = append(problems[:5], fmt.Sprintf("and %d more", len(problems)-5))
	}
	return problems
}

// noteHBA reads pg_hba_file_rules, when the role may, and writes down what it
// found.
func (m *Manager) noteHBA(ctx context.Context) error {
	st := HBAState{At: time.Now()}
	if err := m.pool.QueryRow(ctx, `
		SELECT current_user::text,
		       has_table_privilege('pg_catalog.pg_hba_file_rules', 'SELECT')
		       AND has_function_privilege('pg_catalog.pg_hba_file_rules()', 'EXECUTE')`).Scan(&st.Role, &st.Readable); err != nil {
		return fmt.Errorf("pgconn: look for the right to read pg_hba.conf: %w", err)
	}
	if st.Readable {
		// The samples are names as newRoleName makes them, for the regular
		// expressions of a line, which PostgreSQL has to judge.
		rows, err := m.pool.Query(ctx, `
			WITH sample(login) AS (VALUES ('deskdb_c_aaaaaaaaaaaa'), ('deskdb_a_aaaaaaaaaaaa')),
			     dbs(name) AS (SELECT current_database()::text UNION ALL SELECT datname::text FROM pg_database WHERE datname ~ '^app_')
			SELECT COALESCE(line_number, 0), COALESCE(type, ''), COALESCE(address, ''), COALESCE(auth_method, ''),
			       COALESCE(netmask, ''), COALESCE(error, ''),
			       EXISTS (SELECT 1 FROM unnest(user_name) u WHERE u = 'all' OR u ~ '^deskdb_[ac]_'
			               OR (left(u, 1) = '/' AND EXISTS (SELECT 1 FROM sample WHERE login ~ substr(u, 2)))),
			       EXISTS (SELECT 1 FROM unnest(database) d WHERE d = 'all' OR d IN (SELECT name FROM dbs)
			               OR (left(d, 1) = '/' AND EXISTS (SELECT 1 FROM dbs WHERE name ~ substr(d, 2)))),
			       COALESCE('all' = ANY (user_name), false), COALESCE('all' = ANY (database), false)
			FROM pg_hba_file_rules ORDER BY rule_number NULLS FIRST, line_number`)
		if err != nil {
			return fmt.Errorf("pgconn: read pg_hba.conf: %w", err)
		}
		rules, err := pgx.CollectRows(rows, pgx.RowToStructByPos[hbaRule])
		if err != nil {
			return fmt.Errorf("pgconn: read pg_hba.conf: %w", err)
		}
		st.Problems = judgeHBA(rules)
	}
	return settings.WriteState(ctx, m.pool, hbaStateKey, st)
}
