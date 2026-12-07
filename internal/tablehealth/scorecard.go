package tablehealth

// M7-D01: one scorecard line, "n tables need attention", from the findings
// the daily table health sample stored (deskdb.table_stats.findings), minus
// the ones a person dismissed. The line links to the table health list of the
// admin area. Reading the stored sample keeps the check cheap and lets it run
// in `deskdb doctor`, where the sources are not registered.

import (
	"context"
	"fmt"

	"github.com/Delogon/deskdb/internal/scorecard"
)

// tableHealthStaleDays is how old the newest sample of a table may be and
// still count: a table whose samples stopped is not judged by them.
const tableHealthStaleDays = 3

// ScorecardChecks is the row "table_health".
func ScorecardChecks() []scorecard.Check {
	return []scorecard.Check{{
		ID: "table_health", Title: "No table needs attention",
		Why: "A table that has grown very large, is full of dead rows, or fills the disk slows every view on it, or stops the instance. " +
			"The table health list shows which tables and why.",
		Fix: scorecard.ScorecardFix{Section: "table-health"}, Run: checkTableHealth,

		TitleDE: "Keine Tabelle braucht Aufmerksamkeit",
		WhyDE:   "Eine Tabelle, die sehr groß geworden ist, voller toter Zeilen steckt oder den Datenträger füllt, macht jede Ansicht darauf langsam oder hält die Instanz an. Die Liste der Tabellengesundheit zeigt, welche Tabellen und warum.",
		FindingsDE: map[string]scorecard.Finding{
			"no_sample": scorecard.Plain("Die tägliche Stichprobe der Tabellengesundheit ist noch nicht gelaufen. Sie läuft jede Nacht."),
			"ok":        scorecard.Format("Keine Tabelle braucht Aufmerksamkeit (%v Tabellen geprüft)."),
			"attention": func(a []any) string {
				if n, _ := a[0].(int); n == 1 {
					return "1 Tabelle braucht Aufmerksamkeit. Öffnen Sie die Liste der Tabellengesundheit im Adminbereich."
				}
				return fmt.Sprintf("%v Tabellen brauchen Aufmerksamkeit. Öffnen Sie die Liste der Tabellengesundheit im Adminbereich.", a[0])
			},
		},
	}}
}

// tableHealthFacts counts the tables with a finding of severity attention
// (2) in their newest sample that is not dismissed at that severity, and the
// tables that have any sample.
func scorecardFacts(ctx context.Context, e *scorecard.CheckEnv) (attention, sampled int, err error) {
	err = e.Pool.QueryRow(ctx, `
		WITH latest AS (
			SELECT DISTINCT ON (s.table_id) s.table_id, s.findings
			FROM deskdb.table_stats s
			JOIN deskdb.tables t ON t.id = s.table_id AND t.deleted_at IS NULL
			JOIN deskdb.bases b ON b.id = t.base_id AND b.deleted_at IS NULL
			WHERE s.day >= (now() AT TIME ZONE 'utc')::date - $1::int
			ORDER BY s.table_id, s.day DESC
		)
		SELECT
		  (SELECT count(DISTINCT l.table_id)
		     FROM latest l
		     CROSS JOIN LATERAL jsonb_array_elements(l.findings) f
		     LEFT JOIN deskdb.health_dismissals d ON d.table_id = l.table_id AND d.kind = f->>'kind'
		    WHERE (f->>'severity')::int = 2 AND (d.severity IS NULL OR d.severity < 2)),
		  (SELECT count(*) FROM latest)`, tableHealthStaleDays).Scan(&attention, &sampled)
	if err != nil {
		return 0, 0, fmt.Errorf("tablehealth: read the scorecard facts: %w", err)
	}
	return attention, sampled, nil
}

func checkTableHealth(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	attention, sampled, err := scorecardFacts(ctx, env)
	if err != nil {
		return scorecard.Result{}, err
	}
	switch {
	case sampled == 0:
		return scorecard.Found(scorecard.StatusSkipped, "no_sample", "The daily table health sample has not run yet. It runs every night.")
	case attention == 0:
		return scorecard.Pass("ok", fmt.Sprintf("No table needs attention (%d tables sampled).", sampled), sampled)
	case attention == 1:
		return scorecard.Found(scorecard.StatusWarning, "attention", "1 table needs attention. Open the table health list in the admin area.", attention)
	default:
		return scorecard.Found(scorecard.StatusWarning, "attention", fmt.Sprintf("%d tables need attention. Open the table health list in the admin area.", attention), attention)
	}
}
