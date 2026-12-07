package pitr

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/scorecard/scorecardtest"
)

func TestPITRCheck(t *testing.T) {
	c := scorecardtest.New(t, ScorecardChecks())
	var mode string
	if err := c.Pool.QueryRow(context.Background(), `SELECT current_setting('archive_mode')`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "off" {
		t.Skip("the test server archives WAL")
	}
	// No spool, PostgreSQL does not archive: a warning that says how.
	c.Want("pitr", scorecard.StatusWarning, "off")
	// The spool is set but PostgreSQL was not started with archiving.
	c.Cfg.PITR.Spool = t.TempDir()
	c.Want("pitr", scorecard.StatusFailing, "archive_mode_off")
	if r := c.Run("pitr"); !strings.Contains(r.Detail, "archive_mode is off") {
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
		rows := localized(scorecard.ScorecardRow{ID: "pitr", Code: code, Title: "t", Detail: "english", Args: a})
		if rows[0].Detail == "english" || strings.Contains(rows[0].Detail, "%!") || rows[0].Title == "t" {
			t.Errorf("%s: %q", code, rows[0].Detail)
		}
	}
}

// D1: the row passes only when an off-site target alone holds a chain that
// reaches the newest shipped WAL.
func TestPITRJudgesOffsiteTargetsOnTheirOwn(t *testing.T) {
	now := time.Date(2026, 3, 4, 9, 0, 0, 0, time.UTC)
	w := &Range{From: now.Add(-48 * time.Hour), To: now}
	st := Status{Window: w, Encryption: "recovery_key", Targets: []TargetStatus{
		{Key: "primary", Label: "local", Kind: "local", Window: w, Current: true},
	}}
	check := func(want scorecard.Status, code string) {
		t.Helper()
		r, err := judgeTargets(st, "x")
		if err != nil || r.Status != want || r.Code != code {
			t.Fatalf("got %s %s %v, want %s %s", r.Status, r.Code, err, want, code)
		}
	}
	check(scorecard.StatusWarning, "local_only")
	// An S3 target was added: it has the WAL since, but no base backup.
	st.Targets = append(st.Targets, TargetStatus{Key: "s3", Label: "S3", Kind: "s3", Offsite: true})
	check(scorecard.StatusWarning, "offsite_incomplete")
	// Its chain does not reach the newest WAL.
	st.Targets[1].Window = &Range{From: now.Add(-time.Hour), To: now.Add(-30 * time.Minute)}
	check(scorecard.StatusWarning, "offsite_incomplete")
	st.Targets[1].Current = true
	check(scorecard.StatusPass, "ok")
	if r, _ := judgeTargets(st, "x"); !strings.Contains(r.Detail, now.Add(-time.Hour).Format("2006-01-02 15:04")) {
		t.Fatalf("the window is not the off-site target's: %q", r.Detail)
	}
	st.Targets = nil
	check(scorecard.StatusWarning, "targets_unknown")
}

// O4: the password is set before the script runs (the script does nothing
// without it), and the command names the compose file.
func TestPITRReplicationStepsOrder(t *testing.T) {
	for _, text := range []string{pitrReplicationSteps, localized(scorecard.ScorecardRow{ID: "pitr", Code: "no_replication", Title: "t", Detail: "x", Args: []any{pitrReplicationFix}})[0].Detail} {
		pw, run := strings.Index(text, "DESKDB_REPLICATION_PASSWORD"), strings.Index(text, "exec postgres")
		if pw < 0 || run < 0 || pw > run || !strings.Contains(text, "docker compose -f deploy/compose.yml exec") {
			t.Errorf("steps out of order: %q", text)
		}
	}
}

// localized is row in German.
func localized(row scorecard.ScorecardRow) []scorecard.ScorecardRow {
	sc := scorecard.New()
	sc.Add(ScorecardChecks()...)
	return sc.Localize([]scorecard.ScorecardRow{row}, "de")
}
