package integration

import (
	"net/http"
	"testing"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/app"
	"github.com/Delogon/deskdb/internal/scorecard"
)

// The setup scorecard through the API (#88). Each check's pass and fail
// states are tested in internal/admin; this covers the routes and the e-mail
// test result that feeds a check.

func scorecardRow(r admin.ScorecardReport, id string) scorecard.ScorecardRow {
	for _, row := range r.Checks {
		if row.ID == id {
			return row
		}
	}
	return scorecard.ScorecardRow{}
}

func TestScorecardIsForAdminsAndListsEveryCheck(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	stranger := s.stranger("stranger@example.org", "Sam")
	stranger.send(http.MethodGet, adminURL("scorecard"), nil).refused(http.StatusNotFound, "not found")
	stranger.send(http.MethodPut, adminURL("scorecard", "settings"), map[string]any{"updateCheck": true}).refused(http.StatusNotFound, "not found")

	var r admin.ScorecardReport
	ada.ok(http.MethodGet, adminURL("scorecard"), nil, &r)
	want := len(app.NewScorecard().Checks()) // M5-S04: the count changes with every item
	if len(r.Checks) != want {
		t.Fatalf("%d checks, want %d", len(r.Checks), want)
	}
	sum := r.Summary
	if sum.Pass+sum.Warning+sum.Failing+sum.Skipped != want {
		t.Fatalf("summary %+v", sum)
	}
	for _, row := range r.Checks {
		if row.Title == "" || row.Why == "" || row.Detail == "" || (row.Fix.Section == "" && row.Fix.Setting == "" && row.Fix.Action == "") {
			t.Errorf("incomplete row %+v", row)
		}
	}
	// A fresh instance: update checks are off; backups are scheduled by default
	// but have not run yet (M5-S04), and are encrypted with the recovery key.
	if got := scorecardRow(r, "updates"); got.Status != scorecard.StatusSkipped || r.UpdateCheck {
		t.Errorf("updates: %+v", got)
	}
	if got := scorecardRow(r, "backups"); got.Status != scorecard.StatusWarning || got.Code != "none_yet" {
		t.Errorf("backups: %+v", got)
	}
	if got := scorecardRow(r, "backup_encryption"); got.Status != scorecard.StatusPass || got.Code != "recovery_key" {
		t.Errorf("backup_encryption: %+v", got)
	}
	// The test server is plain HTTP, so the proxy check does not apply.
	if got := scorecardRow(r, "https_requests"); got.Status != scorecard.StatusSkipped {
		t.Errorf("https_requests: %+v", got)
	}
}

func TestScorecardSettingsAreAudited(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	var r admin.ScorecardReport
	ada.ok(http.MethodPut, adminURL("scorecard", "settings"), map[string]any{"updateCheck": true}, &r)
	if !r.UpdateCheck {
		t.Fatalf("report %+v", r)
	}
	// Turned on, the update check waits for its first look-up.
	if got := scorecardRow(r, "updates"); got.Status != scorecard.StatusWarning || got.Code != "pending" {
		t.Errorf("updates: %+v", got)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'admin.setting_update' AND object_id LIKE 'scorecard.%'`); n != 1 {
		t.Fatalf("%d audited settings, want 1", n)
	}
}

func TestEmailTestResultFeedsTheScorecard(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	smtp := startFakeSMTP(t)
	ada.ok(http.MethodPut, adminURL("email"), emailForm("127.0.0.1", smtp.port(), "none", "", "db@example.org"), nil)

	var r admin.ScorecardReport
	ada.ok(http.MethodGet, adminURL("scorecard"), nil, &r)
	if got := scorecardRow(r, "email"); got.Code != "untested" {
		t.Fatalf("before a test: %+v", got)
	}
	var res admin.EmailTestResult
	ada.ok(http.MethodPost, adminURL("email", "test"), map[string]any{"to": "anyone@example.org"}, &res)
	ada.ok(http.MethodGet, adminURL("scorecard"), nil, &r)
	if got := scorecardRow(r, "email"); got.Status != scorecard.StatusPass {
		t.Fatalf("after a good test: %+v", got)
	}
	// One admin, and e-mail works: a password reset is the recovery path.
	if got := scorecardRow(r, "admins"); got.Status != scorecard.StatusPass || got.Code != "recovery" {
		t.Fatalf("admins: %+v", got)
	}

	ada.ok(http.MethodPut, adminURL("email"), emailForm("127.0.0.1", 1, "none", "", "db@example.org"), nil)
	ada.ok(http.MethodPost, adminURL("email", "test"), map[string]any{"to": "anyone@example.org"}, &res)
	ada.ok(http.MethodGet, adminURL("scorecard"), nil, &r)
	if got := scorecardRow(r, "email"); got.Status != scorecard.StatusFailing {
		t.Fatalf("after a failed test: %+v", got)
	}
}
