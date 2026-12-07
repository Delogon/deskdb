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

func TestBackupToolsSystemInfo(t *testing.T) {
	c := newCard(t)
	var num int
	if err := c.Pool.QueryRow(context.Background(), `SELECT current_setting('server_version_num')::int`).Scan(&num); err != nil {
		t.Fatal(err)
	}
	server := num / 10000
	dir := t.TempDir()

	c.Cfg.PgDump = filepath.Join(dir, "absent")
	c.Cfg.PgRestore = ""
	if info := describeBackupTools(context.Background(), c.Cfg, server); info.OK || !strings.Contains(info.Problem, "DESKDB_PG_DUMP") {
		t.Fatalf("missing: %+v", info)
	}

	c.Cfg.PgDump = versionProgram(t, dir, "pg_dump", server-1)
	c.Cfg.PgRestore = versionProgram(t, dir, "pg_restore", server-1)
	if info := describeBackupTools(context.Background(), c.Cfg, server); info.OK || info.ClientMajor != server-1 || info.ServerMajor != server || info.Problem == "" {
		t.Fatalf("too old: %+v", info)
	}

	c.Cfg.PgDump = versionProgram(t, dir, "pg_dump", server)
	c.Cfg.PgRestore = versionProgram(t, dir, "pg_restore", server+1)
	if info := describeBackupTools(context.Background(), c.Cfg, server); !info.OK || info.ClientMajor != server || info.PgDump == "" || info.Problem != "" {
		t.Fatalf("ok: %+v", info)
	}
}
