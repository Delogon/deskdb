package mcp

import (
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/scorecard/scorecardtest"
)

func TestAgentsHTTPSDecides(t *testing.T) {
	for origin, want := range map[string]scorecard.Status{
		"https://db.example.org": scorecard.StatusPass,
		"http://db.example.org":  scorecard.StatusFailing,
		"http://localhost:5173":  scorecard.StatusFailing,
		"":                       scorecard.StatusFailing,
	} {
		if r, _ := decideAgentsHTTPS(origin); r.Status != want {
			t.Errorf("%q: %s, want %s", origin, r.Status, want)
		}
	}
}

func TestAgentsUnusedDecides(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	old, recent := now.Add(-100*24*time.Hour), now.Add(-10*24*time.Hour)
	for _, c := range []struct {
		name  string
		f     auth.TokenUse
		since time.Time
		known bool
		want  scorecard.Status
		code  string
	}{
		{"used", auth.TokenUse{MCPUsed: true}, old, true, scorecard.StatusPass, "used"},
		{"never used for 90 days", auth.TokenUse{}, old, true, scorecard.StatusWarning, "unused"},
		{"turned on recently", auth.TokenUse{}, recent, true, scorecard.StatusPass, "recent"},
		{"date unknown", auth.TokenUse{}, time.Time{}, false, scorecard.StatusSkipped, "unknown"},
	} {
		r, _ := decideAgentsUnused(c.f, c.since, c.known, now)
		if r.Status != c.want || r.Code != c.code {
			t.Errorf("%s: %s/%s, want %s/%s", c.name, r.Status, r.Code, c.want, c.code)
		}
	}
}

func TestAgentTokenRowsDecide(t *testing.T) {
	if r, _ := decideAgentsManage(auth.TokenUse{}); r.Status != scorecard.StatusPass {
		t.Errorf("no manage token: %s", r.Status)
	}
	if r, _ := decideAgentsManage(auth.TokenUse{ManageViaMCP: 2}); r.Status != scorecard.StatusWarning || r.Args[0] != 2 {
		t.Errorf("manage via mcp: %+v", r)
	}
	if r, _ := decideAgentsIdlePower(auth.TokenUse{}); r.Status != scorecard.StatusPass {
		t.Errorf("no idle token: %s", r.Status)
	}
	if r, _ := decideAgentsIdlePower(auth.TokenUse{IdlePower: 1}); r.Status != scorecard.StatusWarning {
		t.Errorf("idle token: %s", r.Status)
	}
}

// Every row has its German title and a German sentence for each finding the
// decision functions can return.
func TestAgentRowsAreTranslated(t *testing.T) {
	for _, c := range ScorecardChecks() {
		if _, ok := scorecardtest.GermanTitle(ScorecardChecks(), c.ID); !ok {
			t.Errorf("%s has no German title", c.ID)
		}
	}
	now := time.Now()
	var found []scorecard.Result
	for _, o := range []string{"https://x.org", "http://x.org"} {
		r, _ := decideAgentsHTTPS(o)
		found = append(found, r)
	}
	for _, f := range []auth.TokenUse{{MCPUsed: true}, {}} {
		r, _ := decideAgentsUnused(f, now.Add(-200*24*time.Hour), true, now)
		found = append(found, r)
	}
	r, _ := decideAgentsUnused(auth.TokenUse{}, now, true, now)
	found = append(found, r)
	r, _ = decideAgentsUnused(auth.TokenUse{}, now, false, now)
	found = append(found, r)
	for _, f := range []auth.TokenUse{{}, {ManageViaMCP: 1, IdlePower: 1}} {
		a, _ := decideAgentsManage(f)
		b, _ := decideAgentsIdlePower(f)
		found = append(found, a, b)
	}
	ids := map[string]string{"https": "agents_https", "http": "agents_https", "used": "agents_unused", "unused": "agents_unused",
		"recent": "agents_unused", "unknown": "agents_unused", "none": "", "manage": "agents_manage", "idle": "agents_idle_power"}
	for _, r := range found {
		id := ids[r.Code]
		if id == "" {
			continue
		}
		if _, ok := scorecardtest.GermanFinding(ScorecardChecks(), id+"/"+r.Code); !ok {
			t.Errorf("no German finding for %s/%s", id, r.Code)
		}
	}
	for _, k := range []string{"agents_manage/none", "agents_idle_power/none", "agents_https/off", "agents_unused/off"} {
		if _, ok := scorecardtest.GermanFinding(ScorecardChecks(), k); !ok {
			t.Errorf("no German finding for %s", k)
		}
	}
}
