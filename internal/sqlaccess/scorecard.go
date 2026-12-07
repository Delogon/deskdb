package sqlaccess

// M6-A15: read-only SQL for agents (docs/SQL.md). Two rows, both skipped
// while DESKDB_SQL_DATABASE_URL is not set. The first runs the self-check of
// the role deskdb_sql; the second advises on bases that are open to SQL and
// that no agent read with SQL for 90 days.

import (
	"context"
	"fmt"
	"time"

	"github.com/Delogon/deskdb/internal/scorecard"
)

const sqlUnusedAfter = 90 * 24 * time.Hour

// ScorecardChecks are the rows "sql_role" and "sql_unused".
func ScorecardChecks() []scorecard.Check {
	fix := scorecard.ScorecardFix{Setting: "DESKDB_SQL_DATABASE_URL"}
	return []scorecard.Check{
		{
			ID: "sql_role", Title: "The SQL role can only read the SQL views",
			Why: "Agents run their SQL as the role deskdb_sql. If it can do more than read the views of the bases that are open to SQL (an extra grant, a membership, a setting), an agent can too. While the check fails, SQL is unavailable on the whole instance.",
			Fix: fix, Run: checkSQLRole,

			TitleDE: "Die SQL-Rolle kann nur die SQL-Sichten lesen",
			WhyDE:   "Agenten führen ihr SQL als Rolle deskdb_sql aus. Kann sie mehr als die Sichten der für SQL geöffneten Basen lesen (ein zusätzliches Recht, eine Mitgliedschaft, eine Einstellung), kann ein Agent das auch. Solange die Prüfung fehlschlägt, ist SQL auf der ganzen Instanz nicht verfügbar.",
			FindingsDE: map[string]scorecard.Finding{
				"off":    scorecard.Plain("SQL für Agenten ist nicht eingerichtet: DESKDB_SQL_DATABASE_URL ist nicht gesetzt."),
				"ok":     scorecard.Plain("Die Rolle deskdb_sql kann die SQL-Sichten lesen und sonst nichts."),
				"failed": scorecard.Format("Die Selbstprüfung der Rolle deskdb_sql ist fehlgeschlagen (%v: %v), deshalb ist SQL auf dieser Instanz nicht verfügbar. Befunde insgesamt: %v."),
			},
		},
		{
			ID: "sql_unused", Title: "Bases open to SQL are read with SQL",
			Why: "A base that is open to SQL and that no agent has read with SQL for 90 days is exposure for nothing. Close it in the base's settings until an agent needs it.",
			Fix: fix, Run: checkSQLUnused,

			TitleDE: "Für SQL geöffnete Basen werden mit SQL gelesen",
			WhyDE:   "Eine Basis, die für SQL geöffnet ist und die seit 90 Tagen kein Agent mit SQL gelesen hat, ist Angriffsfläche ohne Nutzen. Schließen Sie sie in den Einstellungen der Basis, bis ein Agent sie braucht.",
			FindingsDE: map[string]scorecard.Finding{
				"off":    scorecard.Plain("SQL für Agenten ist nicht eingerichtet: DESKDB_SQL_DATABASE_URL ist nicht gesetzt."),
				"unused": scorecard.Format("%v Basen sind für SQL geöffnet und seit 90 Tagen hat sie kein Agent mit SQL gelesen. Schließen Sie sie in den Einstellungen der Basis, bis ein Agent sie braucht."),
				"used":   scorecard.Plain("Jede für SQL geöffnete Basis wurde in den letzten 90 Tagen mit SQL gelesen oder vor weniger als 90 Tagen geöffnet."),
			},
		},
	}
}

func checkSQLRole(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	if env.Cfg == nil || env.Cfg.SQLDatabaseURL == "" {
		return scorecard.Found(scorecard.StatusSkipped, "off", "SQL for agents is not set up: DESKDB_SQL_DATABASE_URL is not set.")
	}
	failures, err := SelfCheck(ctx, env.Pool)
	if err != nil {
		return scorecard.Result{}, err
	}
	return decideSQLRole(failures)
}

func decideSQLRole(failures []Failure) (scorecard.Result, error) {
	if len(failures) == 0 {
		return scorecard.Pass("ok", "The role deskdb_sql can read the SQL views and nothing else.")
	}
	f := failures[0]
	return scorecard.Found(scorecard.StatusFailing, "failed", fmt.Sprintf("The self-check of the role deskdb_sql failed (%s: %s), so SQL is unavailable on this instance. %d finding(s) in all.", f.Check, f.Detail, len(failures)),
		f.Check, f.Detail, len(failures))
}

func checkSQLUnused(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	if env.Cfg == nil || env.Cfg.SQLDatabaseURL == "" {
		return scorecard.Found(scorecard.StatusSkipped, "off", "SQL for agents is not set up: DESKDB_SQL_DATABASE_URL is not set.")
	}
	now := env.At()
	var unused int
	err := env.Pool.QueryRow(ctx, `
		SELECT count(*) FROM deskdb.sql_bases s JOIN deskdb.bases b ON b.id = s.base_id
		WHERE s.enabled AND b.deleted_at IS NULL AND s.updated_at < $1
		  AND (s.last_statement_at IS NULL OR s.last_statement_at < $1)`,
		now.Add(-sqlUnusedAfter)).Scan(&unused)
	if err != nil {
		return scorecard.Result{}, fmt.Errorf("sqlaccess: read the bases open to SQL: %w", err)
	}
	return decideSQLUnused(unused)
}

func decideSQLUnused(unused int) (scorecard.Result, error) {
	if unused > 0 {
		return scorecard.Found(scorecard.StatusWarning, "unused", fmt.Sprintf("%d base(s) are open to SQL and no agent has read them with SQL for 90 days. Close them in the base's settings until an agent needs them.", unused), unused)
	}
	return scorecard.Pass("used", "Every base that is open to SQL was read with SQL within the last 90 days, or was opened less than 90 days ago.")
}
