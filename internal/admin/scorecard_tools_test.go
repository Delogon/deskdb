package admin

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// versionProgram writes a program that prints a pg_dump style version line.
func versionProgram(t *testing.T, dir, name string, major int) string {
	t.Helper()
	p := filepath.Join(dir, name)
	body := fmt.Sprintf("#!/bin/sh\necho '%s (PostgreSQL) %d.0'\n", name, major)
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBackupToolsCheckAndSystemInfo(t *testing.T) {
	c := newCard(t)
	var num int
	if err := c.pool.QueryRow(context.Background(), `SELECT current_setting('server_version_num')::int`).Scan(&num); err != nil {
		t.Fatal(err)
	}
	server := num / 10000
	dir := t.TempDir()

	c.cfg.PgDump = filepath.Join(dir, "absent")
	c.cfg.PgRestore = ""
	c.want("backup_tools", StatusFailing, "missing")
	if info := describeBackupTools(context.Background(), c.cfg, server); info.OK || !strings.Contains(info.Problem, "DESKDB_PG_DUMP") {
		t.Fatalf("missing: %+v", info)
	}

	c.cfg.PgDump = versionProgram(t, dir, "pg_dump", server-1)
	c.cfg.PgRestore = versionProgram(t, dir, "pg_restore", server-1)
	c.want("backup_tools", StatusFailing, "too_old")
	if info := describeBackupTools(context.Background(), c.cfg, server); info.OK || info.ClientMajor != server-1 || info.ServerMajor != server || info.Problem == "" {
		t.Fatalf("too old: %+v", info)
	}

	c.cfg.PgDump = versionProgram(t, dir, "pg_dump", server)
	c.cfg.PgRestore = versionProgram(t, dir, "pg_restore", server+1)
	c.want("backup_tools", StatusPass, "ok")
	if info := describeBackupTools(context.Background(), c.cfg, server); !info.OK || info.ClientMajor != server || info.PgDump == "" || info.Problem != "" {
		t.Fatalf("ok: %+v", info)
	}

	// German text exists for every code.
	for _, code := range []string{"missing", "too_old", "error", "ok"} {
		if _, ok := scorecardFindingsDE["backup_tools/"+code]; !ok {
			t.Errorf("no German text for backup_tools/%s", code)
		}
	}
}
