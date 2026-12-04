package secrets_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/testutil"
)

func keyring(t *testing.T, version uint32, b byte) *secrets.Keyring {
	t.Helper()
	k, err := secrets.NewKeyring(version, bytes.Repeat([]byte{b}, secrets.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestVerify(t *testing.T) {
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	ctx := context.Background()

	// No key and nothing encrypted: the server starts without secrets.
	if err := secrets.Verify(ctx, pool, nil); err != nil {
		t.Fatalf("no key, no data: %v", err)
	}

	// The first start with a key records it, and later starts accept it.
	first := keyring(t, 1, 1)
	if err := secrets.Verify(ctx, pool, first); err != nil {
		t.Fatalf("first start: %v", err)
	}
	if err := secrets.Verify(ctx, pool, first); err != nil {
		t.Fatalf("second start: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.secret_keys`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("recorded versions = %d, %v", n, err)
	}
	// The new key version is in the audit log once, by its number only.
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM deskdb.audit_events
		WHERE action = 'secrets.key_add' AND object_id = '1' AND workspace_id IS NULL`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audited key versions = %d, %v", n, err)
	}

	// Removing the key after data was encrypted stops the start.
	err := secrets.Verify(ctx, pool, nil)
	if err == nil || !strings.Contains(err.Error(), "no key is configured") || !strings.Contains(err.Error(), "DESKDB_SECRET_KEY") {
		t.Fatalf("key removed: err = %v", err)
	}

	// A different key under the same version is refused.
	err = secrets.Verify(ctx, pool, keyring(t, 1, 2))
	if err == nil || !strings.Contains(err.Error(), "not the key that encrypted") {
		t.Fatalf("wrong key: err = %v", err)
	}

	// A key under a new version without the old one is refused too: the
	// stored data could not be read.
	err = secrets.Verify(ctx, pool, keyring(t, 2, 1))
	if err == nil || !strings.Contains(err.Error(), "version 1, which is not configured") {
		t.Fatalf("old version dropped: err = %v", err)
	}

	// None of the failures recorded anything.
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.secret_keys`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("recorded versions after failures = %d, %v", n, err)
	}
}
