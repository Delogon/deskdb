package admin

import (
	"testing"
	"time"
)

func TestAgentsHTTPSDecides(t *testing.T) {
	for origin, want := range map[string]Status{
		"https://db.example.org": StatusPass,
		"http://db.example.org":  StatusFailing,
		"http://localhost:5173":  StatusFailing,
		"":                       StatusFailing,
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
		f     agentFacts
		since time.Time
		known bool
		want  Status
		code  string
	}{
		{"used", agentFacts{MCPUsed: true}, old, true, StatusPass, "used"},
		{"never used for 90 days", agentFacts{}, old, true, StatusWarning, "unused"},
		{"turned on recently", agentFacts{}, recent, true, StatusPass, "recent"},
		{"date unknown", agentFacts{}, time.Time{}, false, StatusSkipped, "unknown"},
	} {
		r, _ := decideAgentsUnused(c.f, c.since, c.known, now)
		if r.Status != c.want || r.Code != c.code {
			t.Errorf("%s: %s/%s, want %s/%s", c.name, r.Status, r.Code, c.want, c.code)
		}
	}
}

func TestAgentTokenRowsDecide(t *testing.T) {
	if r, _ := decideAgentsManage(agentFacts{}); r.Status != StatusPass {
		t.Errorf("no manage token: %s", r.Status)
	}
	if r, _ := decideAgentsManage(agentFacts{ManageViaMCP: 2}); r.Status != StatusWarning || r.Args[0] != 2 {
		t.Errorf("manage via mcp: %+v", r)
	}
	if r, _ := decideAgentsIdlePower(agentFacts{}); r.Status != StatusPass {
		t.Errorf("no idle token: %s", r.Status)
	}
	if r, _ := decideAgentsIdlePower(agentFacts{IdlePower: 1}); r.Status != StatusWarning {
		t.Errorf("idle token: %s", r.Status)
	}
}

// Every row has its German title and a German sentence for each finding the
// decision functions can return.
func TestAgentRowsAreTranslated(t *testing.T) {
	for _, c := range agentChecks() {
		if _, ok := scorecardDE[c.ID]; !ok {
			t.Errorf("%s has no German title", c.ID)
		}
	}
	now := time.Now()
	var found []Result
	for _, o := range []string{"https://x.org", "http://x.org"} {
		r, _ := decideAgentsHTTPS(o)
		found = append(found, r)
	}
	for _, f := range []agentFacts{{MCPUsed: true}, {}} {
		r, _ := decideAgentsUnused(f, now.Add(-200*24*time.Hour), true, now)
		found = append(found, r)
	}
	r, _ := decideAgentsUnused(agentFacts{}, now, true, now)
	found = append(found, r)
	r, _ = decideAgentsUnused(agentFacts{}, now, false, now)
	found = append(found, r)
	for _, f := range []agentFacts{{}, {ManageViaMCP: 1, IdlePower: 1}} {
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
		if _, ok := scorecardFindingsDE[id+"/"+r.Code]; !ok {
			t.Errorf("no German finding for %s/%s", id, r.Code)
		}
	}
	for _, k := range []string{"agents_manage/none", "agents_idle_power/none", "agents_https/off", "agents_unused/off"} {
		if _, ok := scorecardFindingsDE[k]; !ok {
			t.Errorf("no German finding for %s", k)
		}
	}
}
