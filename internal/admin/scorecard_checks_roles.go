package admin

// The database role check (M5-S09, docs/INSTALL.md "Database roles"): the
// server must not connect as a superuser, nor as a role that can read or write
// files of the database host or run programs there, because a flaw that
// reaches SQL would then reach the host. A role that is also the owner of the
// schema is a weaker setup: it works, and the check says so.

import (
	"context"
	"fmt"
	"strings"

	"github.com/Delogon/deskdb/internal/db"
)

// rolesChecks are the checks of M5-S09; builtinChecks adds them after the
// database checks.
func rolesChecks() []Check {
	return []Check{
		{
			ID: "db_role", Title: "The database role has least privilege",
			Why: "If the server runs as a PostgreSQL superuser, one flaw that reaches SQL can read files of the database host and run programs there. The server should connect as a role that owns nothing and cannot change DeskDB's own tables.",
			Fix: ScorecardFix{Setting: "DESKDB_DATABASE_URL"}, Run: checkDBRole,
		},
	}
}

func checkDBRole(ctx context.Context, env *CheckEnv) (Result, error) {
	st, err := db.InspectRole(ctx, env.Pool)
	if err != nil {
		return Result{}, err
	}
	// M5 review S1: the owner URL belongs to `deskdb maintain` only, and
	// someone must run it.
	var f roleFacts
	f.OwnerURLSet = env.Cfg != nil && env.Cfg.OwnerDatabaseURL != ""
	if f.Maintain, err = ReadMaintainStatus(ctx, env.Pool, env.now()); err != nil {
		return Result{}, err
	}
	return decideDBRole(st, f)
}

// roleFacts are what decides the row besides the role itself (M5 review S1).
type roleFacts struct {
	// OwnerURLSet: DESKDB_OWNER_DATABASE_URL is in the environment the check
	// runs with, which `deskdb serve` refuses.
	OwnerURLSet bool
	Maintain    MaintainStatus
}

// decideDBRole turns the facts into the finding.
func decideDBRole(st db.RoleStatus, f roleFacts) (Result, error) {
	switch {
	case st.Superuser:
		return res(StatusFailing, "superuser", fmt.Sprintf(
			"The server connects as %s, a PostgreSQL superuser. A flaw that reaches SQL could read files and run programs on the database host. "+
				"Run `deskdb migrate` with this connection to create the roles, then set DESKDB_DATABASE_URL to deskdb_app (docs/INSTALL.md, \"Database roles\").", st.User), st.User)
	case len(st.Dangerous) > 0 || st.CreateRole || st.Replication || st.Bypass:
		var what []string
		what = append(what, st.Dangerous...)
		if st.CreateRole {
			what = append(what, "CREATEROLE")
		}
		if st.Replication {
			what = append(what, "REPLICATION")
		}
		if st.Bypass {
			what = append(what, "BYPASSRLS")
		}
		list := strings.Join(what, ", ")
		return res(StatusFailing, "dangerous", fmt.Sprintf(
			"The server's role %s has %s, which gives access to the database host or to other roles. Use a role without it (docs/INSTALL.md, \"Database roles\").", st.User, list), st.User, list)
	case st.OwnsSchema:
		return res(StatusWarning, "owner", fmt.Sprintf(
			"The server connects as %s, which also owns DeskDB's tables, so a flaw that reaches SQL could change the schema. "+
				"Use the three-role setup: deskdb_app for `deskdb serve` and deskdb_owner in DESKDB_OWNER_DATABASE_URL for migrate, backup and restore (docs/INSTALL.md, \"Database roles\").", st.User), st.User)
	case f.OwnerURLSet:
		return res(StatusWarning, "owner_url", fmt.Sprintf(
			"DESKDB_OWNER_DATABASE_URL is set in the server's environment. Whoever takes over the server process could read it and use the owner role, so `deskdb serve` refuses to start with it. "+
				"Give it only to `deskdb maintain` (docs/UPGRADING.md, \"The maintenance process\"). The server connects as %s.", st.User), st.User)
	case f.Maintain.Missing:
		return res(StatusWarning, "maintain_missing", fmt.Sprintf(
			"No `deskdb maintain` process has run the maintenance jobs since %s: the restore drill, audit retention, the signed audit anchor and the collation rebuild wait for it. "+
				"Start it with DESKDB_OWNER_DATABASE_URL (docs/OPERATIONS.md, \"The maintenance process\").", f.Maintain.LastSeenText()), f.Maintain.LastSeenText())
	}
	return pass("least_privilege", fmt.Sprintf("The server connects as %s, which cannot change DeskDB's tables, create roles or reach the host.", st.User), st.User)
}
