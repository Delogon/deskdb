package admin

import "testing"

func TestPersonalRowsDecide(t *testing.T) {
	if r, _ := decidePersonalUnflagged(personalFacts{}); r.Status != StatusPass {
		t.Errorf("nothing unflagged: %s", r.Status)
	}
	if r, _ := decidePersonalUnflagged(personalFacts{UnflaggedBases: 2}); r.Status != StatusWarning || r.Args[0] != 2 {
		t.Errorf("unflagged: %+v", r)
	}
	if r, _ := decidePersonalIdleToken(personalFacts{}); r.Status != StatusPass {
		t.Errorf("no idle token: %s", r.Status)
	}
	if r, _ := decidePersonalIdleToken(personalFacts{IdleTokens: 1}); r.Status != StatusWarning {
		t.Errorf("idle token: %s", r.Status)
	}
}

func TestPersonalRowsAreTranslated(t *testing.T) {
	for _, c := range personalChecks() {
		if _, ok := scorecardDE[c.ID]; !ok {
			t.Errorf("%s has no German title", c.ID)
		}
	}
	for _, f := range []personalFacts{{}, {UnflaggedBases: 1}} {
		r, _ := decidePersonalUnflagged(f)
		if _, ok := scorecardFindingsDE["personal_unflagged/"+r.Code]; !ok {
			t.Errorf("personal_unflagged/%s has no German sentence", r.Code)
		}
	}
	for _, f := range []personalFacts{{}, {IdleTokens: 1}} {
		r, _ := decidePersonalIdleToken(f)
		if _, ok := scorecardFindingsDE["personal_idle_token/"+r.Code]; !ok {
			t.Errorf("personal_idle_token/%s has no German sentence", r.Code)
		}
	}
}
