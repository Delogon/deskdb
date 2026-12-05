package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/recovery"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/testutil"
)

// M5-S06: `deskdb backup verify` by hand.

func TestBackupVerifyChecksAnArchiveAndOptionallyRestoresIt(t *testing.T) {
	key := secrets.GenerateKey()
	env, dir, pool := backupEnv(t, "DESKDB_SECRET_KEY="+key)
	ctx := context.Background()
	ring, err := secrets.LoadDefault(key, "", dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := recovery.Ensure(ctx, pool, ring); err != nil {
		t.Fatal(err)
	}
	testutil.NewUser(t, pool, "ada@example.org", "Ada")
	var num int
	if err := pool.QueryRow(ctx, `SELECT current_setting('server_version_num')::int`).Scan(&num); err == nil && num < 180000 {
		scratchTemplate = "template1" // where the tests keep a stand-in for uuidv7()
		defer func() { scratchTemplate = "" }()
	}

	out := filepath.Join(dir, "a.tar.gz.enc")
	if err := backupCommand(ctx, []string{"-o", out}, env, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	if err := backupCommand(ctx, []string{"verify", out}, env, &stdout, &stdout); err != nil {
		t.Fatalf("verify: %v\n%s", err, stdout.String())
	}
	for _, want := range []string{"encrypted, every chunk authenticated", "match the checksums in the trailer", "pg_restore --list reads the dump"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, stdout.String())
		}
	}

	stdout.Reset()
	if err := backupCommand(ctx, []string{"verify", "--restore", out}, env, &stdout, &stdout); err != nil {
		t.Fatalf("verify --restore: %v\n%s", err, stdout.String())
	}
	if !strings.Contains(stdout.String(), "all counts match the archive") {
		t.Errorf("output:\n%s", stdout.String())
	}
	if left := scratchLeft(t, pool); len(left) != 0 {
		t.Fatalf("scratch databases left: %v", left)
	}

	// A damaged archive fails, with a message and a non-zero exit.
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)/2] ^= 1
	bad := filepath.Join(dir, "bad.tar.gz.enc")
	if err := os.WriteFile(bad, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	if err := backupCommand(ctx, []string{"verify", bad}, env, &stdout, &stdout); err == nil {
		t.Fatalf("a damaged archive verified:\n%s", stdout.String())
	}
	if err := backupCommand(ctx, []string{"verify", "--restore", bad}, env, &stdout, &stdout); err == nil {
		t.Fatal("a damaged archive restored")
	}
	if err := backupCommand(ctx, []string{"verify"}, env, &stdout, &stdout); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Fatalf("no archive: %v", err)
	}
}

func scratchLeft(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT datname FROM pg_database WHERE starts_with(datname, 'deskdb_verify_' || current_database() || '_')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		out = append(out, n)
	}
	return out
}
