//go:build dev

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/testutil"
	"github.com/Delogon/deskdb/internal/testutil/bigdata"
)

// TestSeedLargeCommand runs `deskdb dev seed-large` on the test database and
// reads the manifest it writes.
func TestSeedLargeCommand(t *testing.T) {
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	manifest := filepath.Join(t.TempDir(), "manifest.json")
	environ := []string{
		"DESKDB_ENV=development",
		"DESKDB_DATABASE_URL=" + pool.Config().ConnConfig.ConnString(),
		"DESKDB_PUBLIC_ORIGIN=" + testutil.PublicOrigin,
		"DESKDB_DATA_DIR=" + t.TempDir(),
		"DESKDB_DISK_GUARD=false",
	}
	var out, errOut bytes.Buffer
	err := seedLarge(context.Background(), []string{"--shape", "articles", "--records", "2000", "--out", manifest}, environ, &out, &errOut)
	if err != nil {
		t.Fatalf("seed-large: %v\n%s", err, errOut.String())
	}
	if !strings.Contains(out.String(), "2000 Articles records") {
		t.Errorf("output %q", out.String())
	}
	info, err := os.Stat(manifest)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("manifest %v %v: it holds a token and must be private", info, err)
	}
	raw, _ := os.ReadFile(manifest)
	var m bigdata.Manifest
	if err := json.Unmarshal(raw, &m); err != nil || m.Token == "" || m.Records != 2000 || len(m.Plan.Sorts) != 3 {
		t.Fatalf("manifest %+v %v", m, err)
	}
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM deskdb.links`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	// A second run in the same database is refused: it is not empty.
	if err := seedLarge(context.Background(), []string{"--records", "10", "--out", manifest}, environ, &out, &errOut); err == nil {
		t.Errorf("seed-large ran in a database that already has an account")
	}
}
