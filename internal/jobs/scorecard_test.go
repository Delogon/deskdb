package jobs

import (
	"context"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/scorecard/scorecardtest"
)

func TestDeadJobsCheck(t *testing.T) {
	c := scorecardtest.New(t, ScorecardChecks())
	c.Want("dead_jobs", scorecard.StatusPass, "ok")
	insert := func(finished time.Time) {
		_, err := c.Pool.Exec(context.Background(), `
			INSERT INTO deskdb.jobs (kind, state, max_attempts, attempts, finished_at) VALUES ('x', 'dead', 3, 3, $1)`, finished)
		if err != nil {
			t.Fatal(err)
		}
	}
	insert(time.Now().Add(-2 * time.Hour)) // dead, but not for a day yet
	c.Want("dead_jobs", scorecard.StatusPass, "ok")
	insert(time.Now().Add(-30 * time.Hour))
	c.Want("dead_jobs", scorecard.StatusFailing, "dead")
}

func TestDeadJobsIsTranslated(t *testing.T) {
	sc := scorecard.New()
	sc.Add(ScorecardChecks()...)
	got := sc.Localize([]scorecard.ScorecardRow{
		{ID: "dead_jobs", Code: "dead", Detail: "english", Args: []any{3}},
		{ID: "dead_jobs", Code: "ok", Detail: "english"},
	}, "de")
	if got[0].Detail != "3 Aufgaben sind seit mehr als einem Tag tot." || got[1].Detail != "Keine Aufgabe ist seit mehr als einem Tag tot." {
		t.Errorf("German: %+v", got)
	}
}
