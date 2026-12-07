package tables

import (
	"testing"

	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/scorecard/scorecardtest"
)

func TestPersonalUnflaggedDecides(t *testing.T) {
	if r, _ := decidePersonalUnflagged(0); r.Status != scorecard.StatusPass {
		t.Errorf("nothing unflagged: %s", r.Status)
	}
	if r, _ := decidePersonalUnflagged(2); r.Status != scorecard.StatusWarning || r.Args[0] != 2 {
		t.Errorf("unflagged: %+v", r)
	}
}

func TestPersonalUnflaggedIsTranslated(t *testing.T) {
	checks := ScorecardChecks()
	for _, c := range checks {
		if _, ok := scorecardtest.GermanTitle(checks, c.ID); !ok {
			t.Errorf("%s has no German title", c.ID)
		}
	}
	for _, n := range []int{0, 1} {
		r, _ := decidePersonalUnflagged(n)
		if _, ok := scorecardtest.GermanFinding(checks, "personal_unflagged/"+r.Code); !ok {
			t.Errorf("personal_unflagged/%s has no German sentence", r.Code)
		}
	}
}
