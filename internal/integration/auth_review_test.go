package integration

import (
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/kernel"
)

// M4 review, group auth.

var resetToken = regexp.MustCompile(`/reset-password#(reset_[A-Za-z0-9_-]+)`)

// S9: a reset link sent before an account was disabled does not work again
// when the account is enabled.
func TestDisablingAnAccountDropsItsResetLinks(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	s.addAccount("grace@example.org", "Grace")
	graceID := userID(s, "grace@example.org")

	ada.ok(http.MethodPost, adminURL("users", graceID.String(), "password-reset"), map[string]any{}, nil)
	token, n := s.mailedLink("password_reset", "grace@example.org", resetToken)
	if n != 1 || token == "" {
		t.Fatalf("reset mail: %q, %d", token, n)
	}
	ada.ok(http.MethodPatch, adminURL("users", graceID.String()), map[string]any{"disabled": true}, nil)
	if got := s.count(`SELECT count(*) FROM deskdb.password_resets WHERE user_id = $1 AND used_at IS NULL`, graceID); got != 0 {
		t.Fatalf("%d unused reset links survive the disabling", got)
	}
	ada.ok(http.MethodPatch, adminURL("users", graceID.String()), map[string]any{"disabled": false}, nil)

	s.browser().send(http.MethodPost, apiPrefix+"/auth/password-reset",
		map[string]string{"token": token, "password": "a brand new password"}).refused(http.StatusUnprocessableEntity, "not valid")
	s.browser().ok(http.MethodPost, apiPrefix+"/auth/sign-in", map[string]string{"email": "grace@example.org", "password": password}, nil)
}

// S2: duplicating a table with its records counts the copied files against
// the workspace's attachment limit.
func TestDuplicatingATableRespectsTheAttachmentQuota(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.DataDir = t.TempDir() })
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Projects")
	table := createTable(ada, base.ID, "Tasks")
	files := addField(ada, table.ID, "Files", "attachment", nil)
	records := addRecords(ada, table, "one")
	ada.ok(http.MethodPut, adminURL("workspaces", ws.ID.String(), "quota"), map[string]any{"maxAttachmentBytes": 1000}, nil)
	uploadAttachment(ada, url("tables", table.ID.String(), "records", records[0].ID.String(), "fields", files.ID.String(), "attachments"),
		"a.txt", []byte(strings.Repeat("a", 600))).wantStatus(http.StatusCreated)

	dup := func() response {
		return ada.send(http.MethodPost, url("tables", table.ID.String(), "duplicate"), map[string]any{"includeRecords": true})
	}
	tables := s.count(`SELECT count(*) FROM deskdb.tables WHERE base_id = $1 AND deleted_at IS NULL`, base.ID)
	dup().refused(http.StatusForbidden, "attachment storage limit")
	if got := s.count(`SELECT count(*) FROM deskdb.tables WHERE base_id = $1 AND deleted_at IS NULL`, base.ID); got != tables {
		t.Fatalf("%d tables, want %d: a refused duplicate left a table", got, tables)
	}
	// Without the records nothing is copied, so it is allowed.
	ada.ok(http.MethodPost, url("tables", table.ID.String(), "duplicate"), map[string]any{"includeRecords": false}, nil)
	// With room it works.
	ada.ok(http.MethodPut, adminURL("workspaces", ws.ID.String(), "quota"), map[string]any{"maxAttachmentBytes": 1300}, nil)
	dup().wantStatus(http.StatusCreated)
}
