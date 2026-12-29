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
	"github.com/Delogon/deskdb/internal/scorecard"
)

// RoleChecks is the row "db_role".
func RoleChecks() []scorecard.Check {
	return []scorecard.Check{
		{
			ID: "db_role", Title: "The database role has least privilege",
			Why: "If the server runs as a PostgreSQL superuser, one flaw that reaches SQL can read files of the database host and run programs there. The server should connect as a role that owns nothing and cannot change DeskDB's own tables.",
			Fix: scorecard.ScorecardFix{Setting: "DESKDB_DATABASE_URL"}, Run: checkDBRole,

			TitleDE: "Die Datenbankrolle hat minimale Rechte",
			WhyDE:   "Läuft der Server als PostgreSQL-Superuser, kann ein Fehler, der SQL erreicht, Dateien des Datenbankrechners lesen und dort Programme ausführen. Der Server sollte als Rolle verbinden, die nichts besitzt und die Tabellen von DeskDB nicht ändern kann.",
			FindingsDE: map[string]scorecard.Finding{
				"superuser": scorecard.Format("Der Server verbindet als %v, einen PostgreSQL-Superuser. Ein Fehler, der SQL erreicht, könnte Dateien lesen und Programme auf dem Datenbankrechner ausführen. " +
					"Führen Sie `deskdb migrate` mit dieser Verbindung aus, um die Rollen anzulegen, und setzen Sie dann DESKDB_DATABASE_URL auf deskdb_app (docs/INSTALL.md, „Database roles“)."),
				"dangerous": scorecard.Format("Die Rolle %v des Servers hat %v; das gibt Zugriff auf den Datenbankrechner oder auf andere Rollen. " +
					"Nutzen Sie eine Rolle ohne diese Rechte (docs/INSTALL.md, „Database roles“)."),
				"role_makers": scorecard.Format("%v darf Datenbankrollen anlegen (CREATEROLE). Das darf nur deskdb_owner, denn die Zugänge von DeskDB legt der Wartungsprozess an. " +
					"Führen Sie als Superuser aus: ALTER ROLE ... NOCREATEROLE (docs/INSTALL.md, „Database roles“)."),
				"owner": scorecard.Format("Der Server verbindet als %v, das auch die Tabellen von DeskDB besitzt; ein Fehler, der SQL erreicht, könnte das Schema ändern. " +
					"Nutzen Sie die Einrichtung mit drei Rollen: deskdb_app für `deskdb serve` und deskdb_owner in DESKDB_OWNER_DATABASE_URL für migrate, backup und restore (docs/INSTALL.md, „Database roles“)."),
				"owner_url": scorecard.Format("DESKDB_OWNER_DATABASE_URL ist in der Umgebung des Servers gesetzt. Wer den Serverprozess übernimmt, könnte sie lesen und die Eigentümerrolle nutzen; deshalb startet `deskdb serve` damit nicht. " +
					"Geben Sie sie nur `deskdb maintain` (docs/UPGRADING.md, „The maintenance process“). Der Server verbindet als %v."),
				"maintain_missing": func(a []any) string {
					since := fmt.Sprint(a[0])
					if since == "it was set up (never seen)" {
						since = "der Einrichtung (noch nie gesehen)"
					}
					return "Seit " + since + " hat kein `deskdb maintain`-Prozess die Wartungsaufgaben ausgeführt: Die Wiederherstellungsprobe, die Aufbewahrung des Audit-Protokolls, der signierte Audit-Anker und der Neuaufbau nach einer Collation-Änderung warten darauf. " +
						"Starten Sie ihn mit DESKDB_OWNER_DATABASE_URL (docs/OPERATIONS.md, „The maintenance process“)."
				},
				"least_privilege": scorecard.Format("Der Server verbindet als %v; die Rolle kann die Tabellen von DeskDB nicht ändern, keine Rollen anlegen und den Datenbankrechner nicht erreichen; die Rolle für lesendes SQL ebenso wenig. Rollen anlegen darf nur deskdb_owner, den der Wartungsprozess nutzt."),
			},
		},
	}
}

func checkDBRole(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	st, err := db.InspectRole(ctx, env.Pool)
	if err != nil {
		return scorecard.Result{}, err
	}
	// M5 review S1: the owner URL belongs to `deskdb maintain` only, and
	// someone must run it.
	var f roleFacts
	f.OwnerURLSet = env.Cfg != nil && env.Cfg.OwnerDatabaseURL != ""
	if f.Maintain, err = ReadMaintainStatus(ctx, env.Pool, env.At()); err != nil {
		return scorecard.Result{}, err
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
func decideDBRole(st db.RoleStatus, f roleFacts) (scorecard.Result, error) {
	switch {
	case st.Superuser:
		return scorecard.Found(scorecard.StatusFailing, "superuser", fmt.Sprintf(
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
		return scorecard.Found(scorecard.StatusFailing, "dangerous", fmt.Sprintf(
			"The server's role %s has %s, which gives access to the database host or to other roles. Use a role without it (docs/INSTALL.md, \"Database roles\").", st.User, list), st.User, list)
	case len(st.RoleMakers) > 0: // PC01: only deskdb_owner makes roles
		list := strings.Join(st.RoleMakers, ", ")
		return scorecard.Found(scorecard.StatusFailing, "role_makers", fmt.Sprintf(
			"%s may create database roles (CREATEROLE); only deskdb_owner may, because DeskDB's logins are made by the maintenance process. "+
				"Run as a superuser: ALTER ROLE ... NOCREATEROLE (docs/INSTALL.md, \"Database roles\").", list), list)
	case st.OwnsSchema:
		return scorecard.Found(scorecard.StatusWarning, "owner", fmt.Sprintf(
			"The server connects as %s, which also owns DeskDB's tables, so a flaw that reaches SQL could change the schema. "+
				"Use the three-role setup: deskdb_app for `deskdb serve` and deskdb_owner in DESKDB_OWNER_DATABASE_URL for migrate, backup and restore (docs/INSTALL.md, \"Database roles\").", st.User), st.User)
	case f.OwnerURLSet:
		return scorecard.Found(scorecard.StatusWarning, "owner_url", fmt.Sprintf(
			"DESKDB_OWNER_DATABASE_URL is set in the server's environment. Whoever takes over the server process could read it and use the owner role, so `deskdb serve` refuses to start with it. "+
				"Give it only to `deskdb maintain` (docs/UPGRADING.md, \"The maintenance process\"). The server connects as %s.", st.User), st.User)
	case f.Maintain.Missing:
		return scorecard.Found(scorecard.StatusWarning, "maintain_missing", fmt.Sprintf(
			"No `deskdb maintain` process has run the maintenance jobs since %s: the restore drill, audit retention, the signed audit anchor and the collation rebuild wait for it. "+
				"Start it with DESKDB_OWNER_DATABASE_URL (docs/OPERATIONS.md, \"The maintenance process\").", f.Maintain.LastSeenText()), f.Maintain.LastSeenText())
	}
	return scorecard.Pass("least_privilege", fmt.Sprintf("The server connects as %s, which cannot change DeskDB's tables, create roles or reach the host; neither can the role for read-only SQL. Only deskdb_owner, used by the maintenance process, may create roles.", st.User), st.User)
}
