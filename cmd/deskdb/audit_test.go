package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/testutil"
)

func TestAuditVerifyCommand(t *testing.T) {
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	ctx := context.Background()
	for range 3 {
		if err := audit.Record(ctx, pool, audit.Entry{Action: audit.AuthSetup}); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"DESKDB_DATABASE_URL=" + pool.Config().ConnConfig.ConnString(), "DESKDB_ENV=development", "DESKDB_PUBLIC_ORIGIN=" + testutil.PublicOrigin}
	var out bytes.Buffer
	if err := auditCommand(ctx, []string{"verify"}, env, &out); err != nil || !strings.Contains(out.String(), "intact: 3 rows") {
		t.Fatalf("intact log: %v\n%s", err, &out)
	}
	if _, err := testutil.OwnerPool(t, pool).Exec(ctx, `UPDATE deskdb.audit_events SET ip = 'x' WHERE seq = 2`); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	err := auditCommand(ctx, []string{"verify"}, env, &out)
	if err == nil || !strings.Contains(out.String(), "position 2 (content_changed)") {
		t.Fatalf("tampered log: %v\n%s", err, &out)
	}
	if err := auditCommand(ctx, []string{"nope"}, env, &out); err == nil {
		t.Fatal("unknown subcommand accepted")
	}
}
