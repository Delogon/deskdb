package jobs

// The scorecard row about jobs that gave up for good (#88).

import (
	"context"
	"fmt"
	"time"

	"github.com/Delogon/deskdb/internal/scorecard"
)

// deadJobMaxAge is how long a job may be dead before the row fails.
const deadJobMaxAge = 24 * time.Hour

// ScorecardChecks is the row "dead_jobs".
func ScorecardChecks() []scorecard.Check {
	return []scorecard.Check{
		{
			ID: "dead_jobs", Title: "No dead jobs older than a day",
			Why: "A dead job is work that gave up for good: an e-mail, a webhook or a backup that never happened.",
			Fix: scorecard.ScorecardFix{Section: "jobs"}, Run: checkDeadJobs,

			TitleDE: "Keine toten Aufgaben älter als ein Tag",
			WhyDE:   "Eine tote Aufgabe hat endgültig aufgegeben: eine E-Mail, ein Webhook oder ein Backup, das nie stattfand.",
			FindingsDE: map[string]scorecard.Finding{
				"dead": scorecard.Format("%v Aufgaben sind seit mehr als einem Tag tot."),
				"ok":   scorecard.Plain("Keine Aufgabe ist seit mehr als einem Tag tot."),
			},
		},
	}
}

func checkDeadJobs(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	cutoff := env.At().Add(-deadJobMaxAge)
	var n int
	err := env.Pool.QueryRow(ctx, `
		SELECT count(*) FROM deskdb.jobs WHERE state = 'dead' AND COALESCE(finished_at, run_at) < $1`, cutoff).Scan(&n)
	if err != nil {
		return scorecard.Result{}, fmt.Errorf("count dead jobs: %w", err)
	}
	if n > 0 {
		return scorecard.Found(scorecard.StatusFailing, "dead", fmt.Sprintf("%d jobs have been dead for more than a day.", n), n)
	}
	return scorecard.Pass("ok", "No job has been dead for more than a day.")
}
