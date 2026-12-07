package admin

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/scorecard"
)

func TestFilesystemCheck(t *testing.T) {
	if !filesystemKindSupported {
		t.Skip("Linux only")
	}
	c := newCard(t)
	c.SC = scorecard.New()
	for _, ck := range FilesystemChecks() {
		c.SC.Add(ck)
	}
	t.Cleanup(func() { filesystemKindOf = filesystemKind })

	filesystemKindOf = func(string) string { return "" }
	c.Want("filesystem", scorecard.StatusPass, "ok")

	c.Cfg.DataDir = t.TempDir()
	filesystemKindOf = func(p string) string {
		if p == c.Cfg.DataDir {
			return "NFS"
		}
		return ""
	}
	r := c.Run("filesystem")
	if r.Status != scorecard.StatusWarning || r.Code != "network" || !strings.Contains(r.Detail, "NFS") {
		t.Errorf("data dir on NFS: %+v", r)
	}

	// The PostgreSQL data directory counts too, when the role can see it and it
	// exists here (not when PostgreSQL runs in another container, as in CI).
	var pgdir string
	if err := c.Pool.QueryRow(context.Background(), `SELECT current_setting('data_directory', true)`).Scan(&pgdir); err == nil && pgdir != "" && pathExists(pgdir) {
		filesystemKindOf = func(p string) string {
			if p == pgdir {
				return "FUSE"
			}
			return ""
		}
		if r := c.Run("filesystem"); r.Status != scorecard.StatusWarning || !strings.Contains(r.Detail, "FUSE") {
			t.Errorf("postgres dir on FUSE: %+v", r)
		}
	}
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
