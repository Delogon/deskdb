package integration

import (
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/Delogon/deskdb/internal/kernel"
)

// M4 review S3: quota gaps.

// A base restored from the trash counts against the base limit.
func TestRestoringABaseRespectsTheBaseLimit(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	ada.ok(http.MethodPut, adminURL("workspaces", ws.ID.String(), "quota"), map[string]any{"maxBases": 1}, nil)
	a := createBase(ada, ws.ID, "A")
	ada.send(http.MethodDelete, url("bases", a.ID.String()), nil).wantStatus(http.StatusNoContent)
	item := trashItem(ada, ws.ID, "base", a.ID)
	createBase(ada, ws.ID, "B")
	restore(ada, item).refused(http.StatusForbidden, "limit of 1 bases")
	if got := s.count(`SELECT count(*) FROM deskdb.bases WHERE workspace_id = $1 AND deleted_at IS NULL`, ws.ID); got != 1 {
		t.Fatalf("%d bases, want 1", got)
	}
}

// Parallel uploads cannot each pass the attachment check.
func TestParallelUploadsCannotOvershootTheAttachmentQuota(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.DataDir = t.TempDir() })
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Projects")
	table := createTable(ada, base.ID, "Tasks")
	files := addField(ada, table.ID, "Files", "attachment", nil)
	const n = 8
	names := make([]string, n)
	for i := range names {
		names[i] = "r" + string(rune('a'+i))
	}
	records := addRecords(ada, table, names...)
	ada.ok(http.MethodPut, adminURL("workspaces", ws.ID.String(), "quota"), map[string]any{"maxAttachmentBytes": 1000}, nil)
	var wg sync.WaitGroup
	statuses := make([]int, n)
	for i := range records {
		wg.Add(1)
		go func() {
			defer wg.Done()
			path := url("tables", table.ID.String(), "records", records[i].ID.String(), "fields", files.ID.String(), "attachments")
			statuses[i] = uploadAttachment(ada, path, "a.txt", []byte(strings.Repeat("a", 400))).status
		}()
	}
	wg.Wait()
	accepted := 0
	for _, st := range statuses {
		if st == http.StatusCreated {
			accepted++
		}
	}
	if accepted != 2 {
		t.Fatalf("%d uploads of 400 bytes were accepted under a 1000 byte limit (%v), want 2", accepted, statuses)
	}
}

// quota.workspaces_per_user limits the workspaces one person owns.
func TestWorkspacesPerUserLimit(t *testing.T) {
	s := start(t)
	ada, _ := s.admin() // owns the first workspace
	createWorkspace(ada, "Two")
	updateAdminSettings(ada, map[string]any{"quota.workspaces_per_user": 3}).wantStatus(http.StatusOK)
	createWorkspace(ada, "Three")
	ada.send(http.MethodPost, url("workspaces"), map[string]string{"name": "Four"}).refused(http.StatusForbidden, "already own 3")
	grace := s.stranger("grace@example.org", "Grace")
	createWorkspace(grace, "Graces")
	updateAdminSettings(ada, map[string]any{"quota.workspaces_per_user": 0}).wantStatus(http.StatusOK)
	createWorkspace(ada, "Four")
}
