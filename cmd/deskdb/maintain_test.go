package main

// M5 review S1: `deskdb serve` without the owner URL, and `deskdb maintain`
// with it.

import (
	"bytes"
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/app"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/testutil"
)

func TestServeRefusesTheOwnerURL(t *testing.T) {
	pool := testutil.DB(t)
	env := serveEnv(t, pool.Config().ConnString(), t.TempDir(), "DESKDB_OWNER_DATABASE_URL="+testutil.OwnerURL(t, pool))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var stderr bytes.Buffer
	if err := serve(ctx, env, &stderr); !errors.Is(err, errOwnerURLInServe) {
		t.Fatalf("serve started with the owner URL: %v", err)
	}
}

func TestMaintainNeedsTheOwnerURL(t *testing.T) {
	if _, _, err := maintainEnviron([]string{"DESKDB_DATABASE_URL=postgres://x@y/z"}); err == nil || !strings.Contains(err.Error(), "DESKDB_OWNER_DATABASE_URL") {
		t.Fatalf("maintain ran without the owner URL: %v", err)
	}
	if _, _, err := maintainEnviron([]string{"DESKDB_OWNER_DATABASE_URL=postgres://owner@h/d"}); err == nil || !strings.Contains(err.Error(), "DESKDB_DATABASE_URL") {
		t.Fatalf("maintain ran without the runtime URL: %v", err)
	}
	env, runtime, err := maintainEnviron([]string{"DESKDB_DATABASE_URL=postgres://app@h/d", "DESKDB_OWNER_DATABASE_URL=postgres://owner@h/d", "X=1"})
	if err != nil || runtime != "postgres://app@h/d" {
		t.Fatal(runtime, err)
	}
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "DESKDB_DATABASE_URL=postgres://app@h/d") || !strings.Contains(joined, "DESKDB_DATABASE_URL=postgres://owner@h/d") || !strings.Contains(joined, "X=1") {
		t.Fatalf("maintain environment: %v", env)
	}
}

// insertJob queues a job the way a schedule or an admin's "run now" does.
func insertJob(t *testing.T, pool *pgxpool.Pool, kind string, runAt time.Time) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO deskdb.jobs (id, kind, payload, max_attempts, run_at) VALUES ($1, $2, '{}', 3, $3)`, id, kind, runAt); err != nil {
		t.Fatal(err)
	}
	return id
}

type jobState struct {
	state, lastError string
}

func readJob(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) jobState {
	t.Helper()
	var s jobState
	var last *string
	if err := pool.QueryRow(context.Background(), `SELECT state, last_error FROM deskdb.jobs WHERE id = $1`, id).Scan(&s.state, &last); err != nil {
		t.Fatal(err)
	}
	if last != nil {
		s.lastError = *last
	}
	return s
}

// startProcess runs serve or maintain until the test ends.
func startProcess(t *testing.T, run func(ctx context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("process: %v", err)
			}
		case <-time.After(30 * time.Second):
			t.Error("the process did not stop")
		}
	})
	select {
	case err := <-done:
		t.Fatalf("the process ended at start: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
}

func waitUntil(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// TestServeLeavesTheOwnerJobsToMaintain: serve runs as deskdb_app without the
// owner URL, starts and serves; the jobs that need the owner wait, the
// scorecard says that no maintenance process runs, and `deskdb maintain`
// then runs every one of them as the owner.
func TestServeLeavesTheOwnerJobsToMaintain(t *testing.T) {
	pool := testutil.DB(t)
	testutil.Reset(t, pool) // no signing key yet: maintain makes it
	ctx := context.Background()
	addr := freeAddr(t)
	env := serveEnv(t, pool.Config().ConnString(), t.TempDir(), "DESKDB_ADDR="+addr)

	startProcess(t, func(ctx context.Context) error {
		var stderr bytes.Buffer
		return serve(ctx, env, &stderr)
	})
	waitUntil(t, "serve to listen", 20*time.Second, func() bool {
		c, err := net.Dial("tcp", addr)
		if err == nil {
			_ = c.Close()
		}
		return err == nil
	})

	// An audit event, so that the anchor has a head to sign.
	if err := audit.Record(ctx, pool, audit.Entry{Action: audit.AdminCollationReindex, ObjectType: "job", ObjectID: "s1"}); err != nil {
		t.Fatal(err)
	}
	ids := map[string]uuid.UUID{}
	for _, kind := range app.MaintenanceKinds() {
		ids[kind] = insertJob(t, pool, kind, time.Now().Add(-time.Hour))
	}
	appJob := insertJob(t, pool, "invitations.cleanup", time.Now())
	waitUntil(t, "serve to run its own job", 15*time.Second, func() bool { return readJob(t, pool, appJob).state == "done" })
	time.Sleep(1500 * time.Millisecond) // more than a poll interval
	for kind, id := range ids {
		if s := readJob(t, pool, id); s.state != "queued" {
			t.Fatalf("serve ran %s, which needs the owner role: %+v", kind, s)
		}
	}
	var signingKeys int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.signing_keys`).Scan(&signingKeys); err != nil || signingKeys != 0 {
		t.Fatalf("serve made a signing key as the runtime role: %d %v", signingKeys, err)
	}

	// The heartbeat waited an hour: the scorecard row says why.
	st, err := admin.ReadMaintainStatus(ctx, pool, time.Now())
	if err != nil || !st.Missing {
		t.Fatalf("the missing maintenance process was not noticed: %+v %v", st, err)
	}
	var out bytes.Buffer
	_ = doctor(ctx, env, &out)
	if !strings.Contains(out.String(), "deskdb maintain") {
		t.Fatalf("doctor does not report the missing maintenance process:\n%s", out.String())
	}

	// maintain, with the owner URL and the same secret key.
	menv := append(append([]string{}, env...), "DESKDB_OWNER_DATABASE_URL="+testutil.OwnerURL(t, pool))
	startProcess(t, func(ctx context.Context) error {
		var stderr bytes.Buffer
		return maintain(ctx, menv, &stderr)
	})
	for kind, id := range ids {
		waitUntil(t, kind+" to finish in maintain", 60*time.Second, func() bool {
			s := readJob(t, pool, id)
			return s.state == "done" || s.state == "skipped" || s.state == "dead"
		})
		if s := readJob(t, pool, id); s.state == "dead" || strings.Contains(s.lastError, "permission denied") {
			t.Errorf("%s in maintain: %+v", kind, s)
		}
	}
	// The signing key exists now, and the anchor is signed (only the owner
	// may store a signature, migration 0054).
	var signed bool
	if err := pool.QueryRow(ctx, `SELECT count(*) > 0 AND bool_and(signature IS NOT NULL) FROM deskdb.audit_anchors`).Scan(&signed); err != nil || !signed {
		t.Fatalf("the anchor was not signed by maintain: %v", err)
	}
	var drill string
	if err := pool.QueryRow(ctx, `SELECT status FROM deskdb.restore_drills ORDER BY started_at DESC LIMIT 1`).Scan(&drill); err != nil || drill != "skipped" {
		t.Fatalf("the drill did not run in maintain: %q %v", drill, err)
	}
	if st, err := admin.ReadMaintainStatus(ctx, pool, time.Now()); err != nil || st.Missing || st.LastSeen == nil {
		t.Fatalf("the heartbeat of maintain was not seen: %+v %v", st, err)
	}
}
