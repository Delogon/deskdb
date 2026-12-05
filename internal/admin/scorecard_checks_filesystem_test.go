package admin

import (
	"context"
	"strings"
	"testing"
)

func TestFilesystemCheck(t *testing.T) {
	if !filesystemKindSupported {
		t.Skip("Linux only")
	}
	c := newCard(t)
	c.sc = &Scorecard{}
	for _, ck := range filesystemChecks() {
		c.sc.Add(ck)
	}
	t.Cleanup(func() { filesystemKindOf = filesystemKind })

	filesystemKindOf = func(string) string { return "" }
	c.want("filesystem", StatusPass, "ok")

	c.cfg.DataDir = t.TempDir()
	filesystemKindOf = func(p string) string {
		if p == c.cfg.DataDir {
			return "NFS"
		}
		return ""
	}
	r := c.run("filesystem")
	if r.Status != StatusWarning || r.Code != "network" || !strings.Contains(r.Detail, "NFS") {
		t.Errorf("data dir on NFS: %+v", r)
	}

	// The PostgreSQL data directory counts too, when the role can see it and it exists here.
	var pgdir string
	if err := c.pool.QueryRow(context.Background(), `SELECT current_setting('data_directory', true)`).Scan(&pgdir); err == nil && pgdir != "" {
		filesystemKindOf = func(p string) string {
			if p == pgdir {
				return "FUSE"
			}
			return ""
		}
		if r := c.run("filesystem"); r.Status != StatusWarning || !strings.Contains(r.Detail, "FUSE") {
			t.Errorf("postgres dir on FUSE: %+v", r)
		}
	}
}
