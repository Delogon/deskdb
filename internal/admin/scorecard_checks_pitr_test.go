package admin

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/pitr"
)

func TestPITRCheck(t *testing.T) {
	c := newCard(t)
	var mode string
	if err := c.pool.QueryRow(context.Background(), `SELECT current_setting('archive_mode')`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "off" {
		t.Skip("the test server archives WAL")
	}
	// No spool, PostgreSQL does not archive: a warning that says how.
	c.want("pitr", StatusWarning, "off")
	// The spool is set but PostgreSQL was not started with archiving.
	c.cfg.PITR.Spool = t.TempDir()
	c.want("pitr", StatusFailing, "archive_mode_off")
	if r := c.run("pitr"); !strings.Contains(r.Detail, "archive_mode is off") {
		t.Fatalf("detail %q", r.Detail)
	}
}

func TestPITRFindingsHaveGerman(t *testing.T) {
	args := map[string][]any{
		"off": nil, "no_base": nil,
		"external_failing": {"x"}, "external_ok": {"on", 3}, "archive_mode_off": {"off"}, "archive_failing": {"x"},
		"lag_high": {70, "boom"}, "verify_failed": {"x"}, "no_replication": {pitrReplicationFix},
		"base_stale": {"w"}, "base_old": {"w"}, "gap_open": {"w", "r"}, "lag": {20},
		"local_only": {"w"}, "offsite_incomplete": {"S3 (primary)"}, "targets_unknown": {"x"}, "ok_plain": {"a", "b"}, "ok": {"a", "b"},
	}
	for code, a := range args {
		rows := NewScorecard().Localize([]ScorecardRow{{ID: "pitr", Code: code, Title: "t", Detail: "english", args: a}}, "de")
		if rows[0].Detail == "english" || strings.Contains(rows[0].Detail, "%!") || rows[0].Title == "t" {
			t.Errorf("%s: %q", code, rows[0].Detail)
		}
	}
}

// D1: the row passes only when an off-site target alone holds a chain that
// reaches the newest shipped WAL.
func TestPITRJudgesOffsiteTargetsOnTheirOwn(t *testing.T) {
	now := time.Date(2026, 3, 4, 9, 0, 0, 0, time.UTC)
	w := &pitr.Range{From: now.Add(-48 * time.Hour), To: now}
	st := pitr.Status{Window: w, Encryption: "recovery_key", Targets: []pitr.TargetStatus{
		{Key: "primary", Label: "local", Kind: "local", Window: w, Current: true},
	}}
	check := func(want Status, code string) {
		t.Helper()
		r, err := judgeTargets(st, "x")
		if err != nil || r.Status != want || r.Code != code {
			t.Fatalf("got %s %s %v, want %s %s", r.Status, r.Code, err, want, code)
		}
	}
	check(StatusWarning, "local_only")
	// An S3 target was added: it has the WAL since, but no base backup.
	st.Targets = append(st.Targets, pitr.TargetStatus{Key: "s3", Label: "S3", Kind: "s3", Offsite: true})
	check(StatusWarning, "offsite_incomplete")
	// Its chain does not reach the newest WAL.
	st.Targets[1].Window = &pitr.Range{From: now.Add(-time.Hour), To: now.Add(-30 * time.Minute)}
	check(StatusWarning, "offsite_incomplete")
	st.Targets[1].Current = true
	check(StatusPass, "ok")
	if r, _ := judgeTargets(st, "x"); !strings.Contains(r.Detail, now.Add(-time.Hour).Format("2006-01-02 15:04")) {
		t.Fatalf("the window is not the off-site target's: %q", r.Detail)
	}
	st.Targets = nil
	check(StatusWarning, "targets_unknown")
}

// O4: the password is set before the script runs (the script does nothing
// without it), and the command names the compose file.
func TestPITRReplicationStepsOrder(t *testing.T) {
	for _, text := range []string{pitrReplicationSteps, NewScorecard().Localize([]ScorecardRow{{ID: "pitr", Code: "no_replication", Title: "t", Detail: "x", args: []any{pitrReplicationFix}}}, "de")[0].Detail} {
		pw, run := strings.Index(text, "DESKDB_REPLICATION_PASSWORD"), strings.Index(text, "exec postgres")
		if pw < 0 || run < 0 || pw > run || !strings.Contains(text, "docker compose -f deploy/compose.yml exec") {
			t.Errorf("steps out of order: %q", text)
		}
	}
}
