package bigdata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/Delogon/deskdb/internal/backup/backupops"
	"github.com/Delogon/deskdb/internal/snapshots"
)

// longest a snapshot or a backup of the largest table may take.
const maxJobWait = 12 * time.Hour

// snapshot takes a snapshot of the base and waits until it is done.
func (h *Harness) snapshot(ctx context.Context) (int64, error) {
	a, err := h.call(ctx, http.MethodPost, "/api/v1/bases/"+h.m.BaseID+"/snapshots", map[string]any{"name": "scale " + time.Now().Format("150405")}, 202)
	if err != nil {
		return 0, err
	}
	var run snapshots.SnapshotRun
	if err := json.Unmarshal(a.body, &run); err != nil {
		return 0, err
	}
	err = poll(ctx, 250*time.Millisecond, maxJobWait, func() (bool, error) {
		a, err := h.call(ctx, http.MethodGet, "/api/v1/snapshot-runs/"+run.ID.String(), nil)
		if err != nil {
			return false, err
		}
		if err := json.Unmarshal(a.body, &run); err != nil {
			return false, err
		}
		switch run.State {
		case "done":
			return true, nil
		case "failed":
			return false, fmt.Errorf("the snapshot failed: %s", run.Error)
		}
		return false, nil
	})
	if err != nil {
		return 0, err
	}
	// Remove it again: a snapshot of 10 million records is as big as the table.
	if run.SnapshotID != nil {
		_, _ = h.call(ctx, http.MethodDelete, "/api/v1/snapshots/"+run.SnapshotID.String(), nil, 200, 204)
	}
	return 0, nil
}

// signIn opens the session the admin operations use.
func (h *Harness) signIn(ctx context.Context) error {
	if h.m.Email == "" {
		return errors.New("the manifest has no account")
	}
	_, err := h.send(ctx, request{method: http.MethodPost, path: "/api/v1/auth/sign-in", session: true,
		body: map[string]string{"email": h.m.Email, "password": h.m.Password}, want: []int{200}})
	return err
}

// ensureSession signs the admin in once.
func (h *Harness) ensureSession(ctx context.Context) error {
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	if h.signedIn {
		return nil
	}
	if err := h.signIn(ctx); err != nil {
		return err
	}
	h.signedIn = true
	return nil
}

// backupOverview is what the admin's backup page loads.
type backupOverview struct {
	Settings map[string]any     `json:"settings"`
	Runs     []backupops.BackupRun `json:"runs"`
}

func (h *Harness) backupOverview(ctx context.Context) (backupOverview, error) {
	var overview backupOverview
	err := h.adminJSON(ctx, http.MethodGet, "/api/v1/admin/backups", nil, &overview, 200)
	return overview, err
}

// backup takes an instance backup through the admin API, waits until it is
// done and returns the size of the archive.
func (h *Harness) backup(ctx context.Context) (int64, error) {
	if err := h.plainBackups(ctx); err != nil {
		return 0, err
	}
	var run backupops.BackupRun
	if err := h.adminJSON(ctx, http.MethodPost, "/api/v1/admin/backups/runs", struct{}{}, &run, 202); err != nil {
		return 0, err
	}
	var size int64
	err := poll(ctx, 500*time.Millisecond, maxJobWait, func() (bool, error) {
		overview, err := h.backupOverview(ctx)
		if err != nil {
			return false, err
		}
		for _, r := range overview.Runs {
			if r.ID != run.ID {
				continue
			}
			switch r.Status {
			case "succeeded":
				h.stateMu.Lock()
				h.lastBackup = r.Location
				h.stateMu.Unlock()
				if r.SizeBytes != nil {
					size = *r.SizeBytes
				}
				if st, err := os.Stat(r.Location); err == nil {
					size = st.Size()
				}
				return true, nil
			case "failed":
				return false, fmt.Errorf("the backup failed: %s", r.Error)
			}
		}
		return false, nil
	})
	return size, err
}

// lastBackupPath is the archive of the latest backup, for the restore.
func (h *Harness) lastBackupPath() string {
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	return h.lastBackup
}

// restore runs `deskdb restore` on the archive of the latest backup in a
// process of its own and returns the peak memory of that process: measure
// cannot sample it, because the process starts inside the operation.
func (h *Harness) restore(ctx context.Context) (int64, float64, error) {
	path := h.lastBackupPath()
	if path == "" {
		return 0, 0, errors.New("no backup archive to restore (the backup operation did not run or failed)")
	}
	r := h.opt.Restore
	if r.Reset != nil {
		if err := r.Reset(ctx); err != nil {
			return 0, 0, fmt.Errorf("prepare the empty database: %w", err)
		}
	}
	args := append([]string{"restore", "--yes", "--skip-attachments"}, r.Args...)
	cmd := exec.CommandContext(ctx, r.Bin, append(args, path)...)
	cmd.Env = r.Environ
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		return 0, 0, err
	}
	peak, stop := sampleRSS(cmd.Process.Pid)
	err := cmd.Wait()
	stop()
	if err != nil {
		text := out.String()
		if len(text) > 500 {
			text = text[len(text)-500:]
		}
		return 0, 0, fmt.Errorf("deskdb restore: %w: %s", err, text)
	}
	mb := *peak
	if ru, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage); ok && ru != nil {
		mb = max(mb, float64(ru.Maxrss)/1024) // kilobytes on Linux
	}
	return 0, mb, nil
}

// plainBackups saves the backup settings with no schedule and no encryption:
// the restore that follows must be able to read the archive without a recovery
// kit, and a scheduled run must not start in the middle of the measurements.
func (h *Harness) plainBackups(ctx context.Context) error {
	overview, err := h.backupOverview(ctx)
	if err != nil {
		return err
	}
	// The overview says which secrets are set (passphraseSet and the like); the
	// settings do not take those back.
	for k := range overview.Settings {
		if strings.HasSuffix(k, "Set") {
			delete(overview.Settings, k)
		}
	}
	overview.Settings["encryption"] = "none"
	overview.Settings["schedule"] = ""
	return h.adminJSON(ctx, http.MethodPut, "/api/v1/admin/backups/settings", overview.Settings, nil, 200)
}
