package main

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/db"
)

func TestWithOwnerURLStandsInForTheRuntimeURL(t *testing.T) {
	owner := "DESKDB_OWNER_DATABASE_URL=postgres://o@h/d"
	if got := withOwnerURL([]string{owner}); len(got) != 2 || got[1] != "DESKDB_DATABASE_URL=postgres://o@h/d" {
		t.Fatalf("owner only: %v", got)
	}
	both := []string{owner, "DESKDB_DATABASE_URL=postgres://a@h/d"}
	if got := withOwnerURL(both); len(got) != 2 {
		t.Fatalf("both set: %v", got)
	}
	if got := withOwnerURL([]string{"DESKDB_ENV=x"}); len(got) != 1 {
		t.Fatalf("neither set: %v", got)
	}
}

// TestRestoreChecksTheRoleBeforeWritingAnything: a restore with a connection
// that cannot create schemas stops before the plan, names
// DESKDB_OWNER_DATABASE_URL and the compose service, and writes no attachment
// files (M5 drill D1, D8).
func TestRestoreChecksTheRoleBeforeWritingAnything(t *testing.T) {
	pool := scratchDatabase(t, "drillrole")
	ctx := context.Background()
	const role = "deskdb_drill_noprivs"
	if _, err := pool.Exec(ctx, `DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '`+role+`') THEN CREATE ROLE `+role+` NOLOGIN; END IF; END $$`); err != nil {
		t.Skipf("cannot create a role: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), "DROP ROLE IF EXISTS "+role) })
	acting, err := db.ActAs(pool.Config().ConnString(), role)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := url.Parse(acting); err != nil {
		t.Fatal(err)
	}
	// The archive is never opened: a missing file would be the next error.
	archive := filepath.Join(t.TempDir(), "missing.tar.gz")
	dataDir := t.TempDir()
	run := func(extra ...string) error {
		env := serveEnv(t, acting, dataDir, extra...)
		var out, errb bytes.Buffer
		err := restoreCommand(ctx, []string{"--yes", archive}, env, strings.NewReader(""), &out, &errb)
		if strings.Contains(out.String(), "This will:") {
			t.Errorf("the plan was printed:\n%s", out.String())
		}
		return err
	}
	err = run()
	if err == nil || !strings.Contains(err.Error(), "DESKDB_OWNER_DATABASE_URL") || !strings.Contains(err.Error(), "deskdb-maintain") {
		t.Fatalf("without the owner URL: %v", err)
	}
	err = run("DESKDB_OWNER_DATABASE_URL=" + acting)
	if err == nil || !strings.Contains(err.Error(), "DESKDB_OWNER_DATABASE_URL connects as "+role) {
		t.Fatalf("with an owner URL that cannot create schemas: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "attachments")); err == nil {
		t.Error("attachment files were written")
	}
	// A role that may create schemas passes the check (the next error is the missing archive).
	ok := serveEnv(t, pool.Config().ConnString(), dataDir)
	err = restoreCommand(ctx, []string{"--yes", archive}, ok, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || strings.Contains(err.Error(), "owner role") {
		t.Fatalf("a capable role was refused: %v", err)
	}
}

// TestPrintSignatureSaysWhichKeyMatched (M5 drill D5).
func TestPrintSignatureSaysWhichKeyMatched(t *testing.T) {
	sig := crypt.SignatureStatus{Present: true, KeyID: "abc", Algorithms: []string{"ed25519", "ml-dsa-65"}}
	for _, c := range []struct {
		trusted []string
		kit     bool
		want    string
	}{
		{[]string{"abc"}, true, "signing key matches the recovery kit"},
		{[]string{"abc"}, false, "signing key matches the signing key of this database"},
		{nil, false, ""},
	} {
		var out bytes.Buffer
		printSignature(&out, sig, c.trusted, c.kit)
		if !strings.Contains(out.String(), "signature valid: ed25519 + ml-dsa-65, key abc") {
			t.Errorf("no signature line: %q", out.String())
		}
		if c.want == "" && strings.Contains(out.String(), "matches") || !strings.Contains(out.String(), c.want) {
			t.Errorf("trusted %v kit %v: %q", c.trusted, c.kit, out.String())
		}
	}
}
