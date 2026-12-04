package integration

import (
	"net/http"
	"testing"

	"github.com/Delogon/deskdb/internal/admin"
)

// The setup scorecard through the API (#88). Each check's pass and fail
// states are tested in internal/admin; this covers the routes and the e-mail
// test result that feeds a check.

func scorecardRow(r admin.ScorecardReport, id string) admin.ScorecardRow {
	for _, row := range r.Checks {
		if row.ID == id {
			return row
		}
	}
	return admin.ScorecardRow{}
}

func TestScorecardIsForAdminsAndListsEveryCheck(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	stranger := s.stranger("stranger@example.org", "Sam")
	stranger.send(http.MethodGet, adminURL("scorecard"), nil).refused(http.StatusNotFound, "not found")
	stranger.send(http.MethodPut, adminURL("scorecard", "settings"), map[string]any{"updateCheck": true}).refused(http.StatusNotFound, "not found")

	var r admin.ScorecardReport
	ada.ok(http.MethodGet, adminURL("scorecard"), nil, &r)
	if len(r.Checks) != 12 {
		t.Fatalf("%d checks, want 12", len(r.Checks))
	}
	sum := r.Summary
	if sum.Pass+sum.Warning+sum.Failing+sum.Skipped != 12 {
		t.Fatalf("summary %+v", sum)
	}
	for _, row := range r.Checks {
		if row.Title == "" || row.Why == "" || row.Detail == "" || (row.Fix.Section == "" && row.Fix.Setting == "" && row.Fix.Action == "") {
			t.Errorf("incomplete row %+v", row)
		}
	}
	// A fresh instance: update checks are off, backups are not scheduled.
	if got := scorecardRow(r, "updates"); got.Status != admin.StatusSkipped || r.UpdateCheck {
		t.Errorf("updates: %+v", got)
	}
	if got := scorecardRow(r, "backups"); got.Status != admin.StatusFailing {
		t.Errorf("backups: %+v", got)
	}
	// The test server is plain HTTP, so the proxy check does not apply.
	if got := scorecardRow(r, "https_requests"); got.Status != admin.StatusSkipped {
		t.Errorf("https_requests: %+v", got)
	}
}

func TestScorecardSettingsAreAudited(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	var r admin.ScorecardReport
	ada.ok(http.MethodPut, adminURL("scorecard", "settings"), map[string]any{"secretKeyConfirmed": true, "updateCheck": true}, &r)
	if !r.SecretKeyConfirmed || !r.UpdateCheck {
		t.Fatalf("report %+v", r)
	}
	if got := scorecardRow(r, "secret_key"); got.Status == admin.StatusPass && got.Code != "ok" {
		t.Errorf("secret_key: %+v", got)
	}
	// Turned on, the update check waits for its first look-up.
	if got := scorecardRow(r, "updates"); got.Status != admin.StatusWarning || got.Code != "pending" {
		t.Errorf("updates: %+v", got)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'admin.setting_update' AND object_id LIKE 'scorecard.%'`); n != 2 {
		t.Fatalf("%d audited settings, want 2", n)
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
	if got := scorecardRow(r, "email"); got.Status != admin.StatusPass {
		t.Fatalf("after a good test: %+v", got)
	}
	// One admin, and e-mail works: a password reset is the recovery path.
	if got := scorecardRow(r, "admins"); got.Status != admin.StatusPass || got.Code != "recovery" {
		t.Fatalf("admins: %+v", got)
	}

	ada.ok(http.MethodPut, adminURL("email"), emailForm("127.0.0.1", 1, "none", "", "db@example.org"), nil)
	ada.ok(http.MethodPost, adminURL("email", "test"), map[string]any{"to": "anyone@example.org"}, &res)
	ada.ok(http.MethodGet, adminURL("scorecard"), nil, &r)
	if got := scorecardRow(r, "email"); got.Status != admin.StatusFailing {
		t.Fatalf("after a failed test: %+v", got)
	}
}
