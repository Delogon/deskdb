package main

import (
	"bytes"
	"context"
	"net"
	neturl "net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/testutil"
)

// freeAddr returns a local address that nothing listens on.
func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().String()
}

func serveEnv(t *testing.T, url, dataDir string, extra ...string) []string {
	return append([]string{
		"DESKDB_ENV=development",
		"DESKDB_DATABASE_URL=" + url,
		"DESKDB_PUBLIC_ORIGIN=" + testutil.PublicOrigin,
		"DESKDB_ADDR=" + freeAddr(t),
		"DESKDB_SECRET_KEY=" + secrets.GenerateKey(),
		"DESKDB_DATA_DIR=" + dataDir,
	}, extra...)
}

// TestServeHoldsTheServerLock: while serve runs, `deskdb restore` must refuse
// (the backup engine's running-server lock is held); after shutdown the lock
// is gone.
func TestServeHoldsTheServerLock(t *testing.T) {
	pool := testutil.DB(t)
	testutil.Reset(t, pool) // forgets the secret key that other tests stored
	ctx := context.Background()
	const key int64 = 0x6465736B64623032 // backup.serverLockKey
	count := func() int {
		var n int
		err := pool.QueryRow(ctx, `
			SELECT count(*) FROM pg_locks
			WHERE locktype = 'advisory' AND mode = 'ShareLock' AND granted
			  AND ((classid::bigint << 32) | objid::bigint) = $1`, key).Scan(&n)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(); n != 0 {
		t.Fatalf("lock holders before serve: %d", n)
	}

	addr := freeAddr(t)
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		var stderr bytes.Buffer
		done <- serve(sctx, serveEnv(t, pool.Config().ConnString(), t.TempDir(), "DESKDB_ADDR="+addr), &stderr)
	}()
	deadline := time.Now().Add(20 * time.Second)
	for count() == 0 {
		select {
		case err := <-done:
			t.Fatalf("serve returned before it held the lock: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("serve did not take the server lock")
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Wait until the server accepts connections, so that the shutdown is a
	// clean one.
	for {
		if c, err := net.Dial("tcp", addr); err == nil {
			_ = c.Close()
			break
		}
		select {
		case err := <-done:
			t.Fatalf("serve returned before it listened: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("serve did not listen")
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("serve did not stop")
	}
	for i := 0; count() != 0; i++ {
		if i > 100 {
			t.Fatal("the server lock was not released at shutdown")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// scratchDatabase creates a database of its own next to the test database and
// returns a pool on it, with the deskdb schema removed.
func scratchDatabase(t *testing.T, name string) *pgxpool.Pool {
	t.Helper()
	// Named after this test binary's database, which is cleaned up with it.
	raw := testutil.DatabaseURL(t)
	u, err := neturl.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	dbName := strings.TrimPrefix(u.Path, "/") + "_" + name
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(ctx) }()
	var exists bool
	if err := admin.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, dbName).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if !exists {
		if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{dbName}.Sanitize()); err != nil {
			t.Skipf("cannot create database %s: %v", dbName, err)
		}
	}
	u.Path = "/" + dbName
	pool, err := db.Open(ctx, u.String(), 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, "DROP SCHEMA IF EXISTS deskdb CASCADE"); err != nil {
		t.Fatal(err)
	}
	return pool
}

// TestServeRefusesPendingMigrations: without DESKDB_AUTO_MIGRATE the server
// does not start and names the command to run; with it the server migrates
// first, and backs up an existing database before doing so.
func TestServeRefusesPendingMigrations(t *testing.T) {
	pool := scratchDatabase(t, "serve85")
	ctx := context.Background()
	dir := t.TempDir()
	config := func(extra ...string) *kernel.Config {
		cfg, err := kernel.FromEnviron(serveEnv(t, pool.Config().ConnString(), dir, extra...))
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	log := testutil.Logger(t)
	var stderr bytes.Buffer

	// A database of an older release: only the first migrations are applied.
	all, err := db.LoadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := all.UpTo(27).Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	err = ensureMigrated(ctx, config(), log, pool, &stderr)
	if err == nil || !strings.Contains(err.Error(), "deskdb migrate") || !strings.Contains(err.Error(), "DESKDB_AUTO_MIGRATE") {
		t.Fatalf("pending migrations were not refused with the command to run: %v", err)
	}
	if pending, _ := all.Status(ctx, pool); len(pending) == 0 {
		t.Fatal("a refused start applied migrations")
	}

	if err := ensureMigrated(ctx, config("DESKDB_AUTO_MIGRATE=true"), log, pool, &stderr); err != nil {
		t.Fatalf("auto migrate: %v\n%s", err, stderr.String())
	}
	if pending, err := all.Status(ctx, pool); err != nil || len(pending) != 0 {
		t.Fatalf("still pending: %v %v", pending, err)
	}
	// The backup is encrypted (M5-S04): the database had no recovery key
	// before this upgrade, so with the instance's secret key.
	backups, _ := filepath.Glob(filepath.Join(dir, "backups", "deskdb-pre-upgrade-*.tar.gz.enc"))
	if len(backups) != 1 {
		t.Fatalf("auto migrate did not back up first: %v", backups)
	}
	if raw, err := os.ReadFile(backups[0]); err != nil || !bytes.HasPrefix(raw, []byte("DESKDBENC\x02")) {
		t.Fatalf("the pre-upgrade backup is not encrypted: %v", err)
	}
}
