package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/recovery"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/testutil"
)

func doctorEnv(t *testing.T, origin string) []string {
	t.Helper()
	if os.Getenv("DESKDB_TEST_DATABASE_URL") == "" {
		t.Skip("DESKDB_TEST_DATABASE_URL is not set")
	}
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	return []string{
		"DESKDB_ENV=development", "DESKDB_DATABASE_URL=" + pool.Config().ConnConfig.ConnString(),
		"DESKDB_PUBLIC_ORIGIN=" + origin, "DESKDB_DATA_DIR=" + t.TempDir(),
	}
}

func TestDoctorPrintsTheScorecardAndFailsOnAFailingCheck(t *testing.T) {
	// A public address in plain HTTP on a real host name and backups switched
	// off (DESKDB_BACKUP_SCHEDULE=off; a schedule that was never set is
	// the daily default, M5-S04): two failing checks.
	var out bytes.Buffer
	err := doctor(context.Background(), append(doctorEnv(t, "http://desk.example.org"), "DESKDB_BACKUP_SCHEDULE=off"), &out)
	if err == nil || !strings.Contains(err.Error(), "failing") {
		t.Fatalf("doctor returned %v, want an error for failing checks", err)
	}
	text := out.String()
	for _, want := range []string{
		"[FAIL] Public address uses HTTPS", "[FAIL] Backups are scheduled and recent",
		"[SKIP] Requests really arrive over HTTPS", "[SKIP] Server is the latest release",
		"fix: DESKDB_PUBLIC_ORIGIN",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("output lacks %q:\n%s", want, text)
		}
	}
}

// confirmKit marks the recovery kit as saved (M5-S03): an upgraded install
// fails the "Recovery kit saved" check until an admin has done that.
// It opens its own pool from env: a second testutil.DB in the same test would
// wait for the advisory lock the first one holds.
func confirmKit(t *testing.T, env []string) {
	t.Helper()
	var url string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "DESKDB_DATABASE_URL="); ok {
			url = v
		}
	}
	pool, err := db.Open(context.Background(), url, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	k, err := secrets.NewKeyring(1, bytes.Repeat([]byte{7}, secrets.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := recovery.Ensure(context.Background(), pool, k); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(), `UPDATE deskdb.recovery_kit SET confirmed_at = now()`); err != nil {
		t.Fatal(err)
	}
}

func TestDoctorFailsUntilTheRecoveryKitIsConfirmed(t *testing.T) {
	env := append(doctorEnv(t, "https://desk.example.org"), "DESKDB_BACKUP_SCHEDULE=@daily")
	var out bytes.Buffer
	err := doctor(context.Background(), env, &out)
	if err == nil || !strings.Contains(out.String(), "[FAIL] Recovery kit saved") {
		t.Fatalf("doctor on an upgraded install: %v\n%s", err, out.String())
	}
}

func TestDoctorSucceedsWithoutFailures(t *testing.T) {
	env := append(doctorEnv(t, "https://desk.example.org"), "DESKDB_BACKUP_SCHEDULE=@daily")
	confirmKit(t, env)
	var out bytes.Buffer
	err := doctor(context.Background(), env, &out)
	text := out.String()
	// Backups are scheduled but none has run yet: a warning, not a failure.
	if err != nil || !strings.Contains(text, "[WARN] Backups are scheduled and recent") || !strings.Contains(text, " 0 failing") {
		t.Fatalf("doctor: %v\n%s", err, text)
	}
}
