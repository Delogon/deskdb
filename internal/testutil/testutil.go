// Package testutil is the shared fixture for tests that need a real
// PostgreSQL: the connection, a migrated and empty database, and a
// configuration for a test server.
//
// Only tests import it, so none of it is linked into the server.
package testutil

import (
	"context"
	"crypto/rand"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/kernel"
)

// PublicOrigin is the origin of the test server's web app, and the only one
// its configuration allows.
const PublicOrigin = "http://localhost:5173"

// lockKey serialises the tests of one test binary that share its database.
// It is distinct from the lock the migrations runner takes.
const lockKey int64 = 0x746573746462

// DB connects to the test database as the runtime role (deskdb_app), the one
// `deskdb serve` runs as, so that the whole suite runs with the privileges of
// production (M5-S09). It uses this test binary's own database (see
// DatabaseURL), reached through DESKDB_TEST_DATABASE_URL, which must be a
// superuser's: on first use in a process DB creates the three
// roles of internal/db (idempotently; they are shared by every test database
// on the server), hands the database to them, and applies the migrations as
// deskdb_owner. Code under test that needs the owner (Reset, backup, restore)
// gets it from OwnerPool or OwnerURL. The test is skipped when the variable is
// not set, or when it belongs to another shard (DESKDB_TEST_SHARD).
//
// Every table is emptied between tests, so two tests of one binary must never
// use the database at once. An advisory lock sees to that, also for tests
// that call t.Parallel. Test binaries do not wait for each other: each has a
// database of its own.
func DB(t testing.TB) *pgxpool.Pool {
	t.Helper()
	adminURL := DatabaseURL(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// The lock lives on a connection of its own, held until the test ends.
	// Waiting for it takes as long as the other test binaries need.
	lockConn, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatalf("test database: %v", err)
	}
	if _, err := lockConn.Exec(ctx, `SET lock_timeout = 0`); err != nil {
		t.Fatalf("test database: %v", err)
	}
	if _, err := lockConn.Exec(ctx, `SELECT pg_advisory_lock($1)`, lockKey); err != nil {
		_ = lockConn.Close(ctx)
		t.Fatalf("lock the test database: %v", err)
	}
	t.Cleanup(func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = lockConn.Close(closeCtx) // closing the session releases the lock
	})

	ownerURL, appURL := prepareRoles(ctx, t, lockConn, adminURL)

	owner, err := db.Open(ctx, ownerURL, 4)
	if err != nil {
		t.Fatalf("test database (owner): %v", err)
	}
	t.Cleanup(owner.Close)
	migrations, err := db.LoadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.Apply(ctx, owner); err != nil {
		t.Fatalf("migrate the test database: %v", err)
	}
	// An installed database is at the build's data layout (deskdb migrate does
	// this); the test database must be too, so that archives record it.
	if _, _, err := db.UpgradeLayout(ctx, owner); err != nil {
		t.Fatalf("upgrade the data layout of the test database: %v", err)
	}

	pool, err := db.Open(ctx, appURL, 10)
	if err != nil {
		t.Fatalf("test database: %v", err)
	}
	t.Cleanup(pool.Close)
	registry.Store(pool, &roles{owner: owner, ownerURL: ownerURL, adminURL: adminURL})
	t.Cleanup(func() { registry.Delete(pool) })
	return pool
}

// Reset empties the database: every internal table and every base schema.
//
// Only the owner may truncate the tables, so it runs as deskdb_owner.
func Reset(t testing.TB, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	if r := lookupRoles(pool); r != nil {
		pool = r.owner
	}

	// M6-A15: the schemas of SQL views (sql_*) go with the bases, and so do
	// those of PostgreSQL read logins (c_*, PC01).
	rows, err := pool.Query(ctx, `SELECT nspname FROM pg_namespace WHERE nspname LIKE 'b\_%' OR nspname LIKE 'sql\_%' OR nspname LIKE 'c\_%'`)
	if err != nil {
		t.Fatalf("list base schemas: %v", err)
	}
	var schemas []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("list base schemas: %v", err)
		}
		schemas = append(schemas, name)
	}
	rows.Close()

	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		for _, name := range schemas {
			if _, err := tx.Exec(ctx, "DROP SCHEMA "+sqlbuilder.Ident(name)+" CASCADE"); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `
			TRUNCATE deskdb.users, deskdb.setup_tokens, deskdb.workspaces, deskdb.bases,
				deskdb.trash, deskdb.outbox, deskdb.audit_events, deskdb.audit_anchors, deskdb.audit_prunes, deskdb.secret_keys, deskdb.recovery_keys, deskdb.signing_keys, deskdb.tls_seen, deskdb.jobs,
				deskdb.job_schedules, deskdb.webhook_events, deskdb.pending_signups, deskdb.oauth_clients CASCADE`)
		return err
	})
	if err != nil {
		t.Fatalf("empty the test database: %v", err)
	}
}

// Config returns the configuration of a test server, read the way the real
// server reads it.
func Config(t testing.TB, pool *pgxpool.Pool) *kernel.Config {
	t.Helper()
	cfg, err := kernel.FromEnviron([]string{
		"DESKDB_ENV=development",
		"DESKDB_SHUTDOWN_DELAY=0",
		"DESKDB_DISK_GUARD=false", // M5-S08: tests write to ./data; a test that wants the guard turns it on
		"DESKDB_DATABASE_URL=" + pool.Config().ConnConfig.ConnString(),
		ownerURLSetting(pool),
		"DESKDB_PUBLIC_ORIGIN=" + PublicOrigin,
	})
	if err != nil {
		t.Fatalf("test configuration: %v", err)
	}
	return cfg
}

// Logger returns a logger that writes to the test's log, which is shown when
// the test fails.
// Lines logged after the test ended (a server goroutine that is still
// finishing a request) are dropped: testing does not allow t.Log then.
func Logger(t testing.TB) *slog.Logger {
	w := &testWriter{t: t}
	t.Cleanup(func() {
		w.mu.Lock()
		w.done = true
		w.mu.Unlock()
	})
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

type testWriter struct {
	t    testing.TB
	mu   sync.Mutex
	done bool
}

func (w *testWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.done {
		w.t.Log(string(p))
	}
	return len(p), nil
}

// User is an account that owns a workspace.
type User struct {
	ID          uuid.UUID
	Email       string
	Name        string
	WorkspaceID uuid.UUID
}

// NewUser writes an account with a workspace it owns straight to the
// database. The product creates accounts only through first-run setup, so
// tests that need several accounts make them this way. The account has no
// usable password; open a session with NewSession.
func NewUser(t testing.TB, pool *pgxpool.Pool, email, name string) User {
	t.Helper()
	u := User{ID: uuid.New(), Email: email, Name: name, WorkspaceID: uuid.New()}
	err := pgx.BeginFunc(context.Background(), pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(context.Background(), `
			INSERT INTO deskdb.users (id, email, name, password_hash) VALUES ($1, $2, $3, 'no-password')`,
			u.ID, u.Email, u.Name); err != nil {
			return err
		}
		if _, err := tx.Exec(context.Background(), `
			INSERT INTO deskdb.workspaces (id, name) VALUES ($1, $2)`, u.WorkspaceID, name+"'s workspace"); err != nil {
			return err
		}
		_, err := tx.Exec(context.Background(), `
			INSERT INTO deskdb.memberships (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`,
			u.WorkspaceID, u.ID)
		return err
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	return u
}

// AddMembership makes a user a member of a workspace with a role.
func AddMembership(t testing.TB, pool *pgxpool.Pool, workspaceID, userID uuid.UUID, role string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO deskdb.memberships (workspace_id, user_id, role) VALUES ($1, $2, $3)
		ON CONFLICT (workspace_id, user_id) DO UPDATE SET role = $3`, workspaceID, userID, role); err != nil {
		t.Fatalf("add membership: %v", err)
	}
}

// NewSession opens a session for a user and returns its id. The session is
// valid for a day. Nothing can sign in with it; it stands for a user who did.
func NewSession(t testing.TB, pool *pgxpool.Pool, userID uuid.UUID) uuid.UUID {
	t.Helper()
	// The stored hash is random bytes that no token matches.
	hash := make([]byte, 32)
	if _, err := rand.Read(hash); err != nil {
		t.Fatalf("random: %v", err)
	}
	id := uuid.New()
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO deskdb.sessions (id, user_id, token_hash, idle_expires_at, absolute_expires_at)
		VALUES ($1, $2, $3, now() + interval '1 day', now() + interval '1 day')`,
		id, userID, hash); err != nil {
		t.Fatalf("create session: %v", err)
	}
	return id
}
