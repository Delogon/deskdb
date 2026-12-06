package integration

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auditchain"
	"github.com/Delogon/deskdb/internal/auditlog"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/pqsign"
	"github.com/Delogon/deskdb/internal/testutil"
)

// M5-S13: the tamper-evident audit log (docs/AUDIT.md, "Tamper evidence").

// chainEvents records n audit events, each in a transaction of its own, the way
// a change does.
func chainEvents(t testing.TB, s *server, ws uuid.UUID, n int) {
	t.Helper()
	for i := range n {
		recordEvent(t, s, ws, i)
	}
}

func recordEvent(t testing.TB, s *server, ws uuid.UUID, i int) {
	t.Helper()
	ctx := context.Background()
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &ws, Action: audit.WorkspaceRename, ObjectType: "workspace", ObjectID: ws.String(),
			IP: "203.0.113.7", UserAgent: "chain-test/ü", Details: map[string]any{"name": fmt.Sprintf("W %d", i), "n": i, "nested": map[string]any{"b": 2, "a": []int{1, 2}}},
		})
	})
	if err != nil {
		t.Fatalf("record: %v", err)
	}
}

// freshChain starts a server, empties the audit log of the setup events and
// returns the chain and a workspace id.
func freshChain(t testing.TB) (*server, *auditchain.Chain, uuid.UUID) {
	t.Helper()
	s := start(t)
	_, ws := s.admin()
	if _, err := s.owner().Exec(context.Background(), `TRUNCATE deskdb.audit_events, deskdb.audit_anchors, deskdb.audit_prunes`); err != nil {
		t.Fatal(err)
	}
	return s, s.app.AuditChain, ws.ID
}

func mustVerify(t testing.TB, c *auditchain.Chain) *auditchain.Verification {
	t.Helper()
	res, err := c.Verify(context.Background())
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	return res
}

func wantOK(t testing.TB, c *auditchain.Chain, rows int64) *auditchain.Verification {
	t.Helper()
	res := mustVerify(t, c)
	if res.Status != auditchain.StatusOK || res.RowsChecked != rows {
		t.Fatalf("verification = %+v (broken %+v), want ok with %d rows", res, res.Broken, rows)
	}
	return res
}

func wantBroken(t testing.TB, c *auditchain.Chain, code string, seq int64) *auditchain.Verification {
	t.Helper()
	res := mustVerify(t, c)
	if res.Status != auditchain.StatusBroken || res.Broken == nil {
		t.Fatalf("verification = %+v, want broken", res)
	}
	if res.Broken.Code != code || res.Broken.Seq != seq {
		t.Fatalf("first broken row = %+v, want %s at %d", res.Broken, code, seq)
	}
	return res
}

func ownerExec(t testing.TB, s *server, sql string, args ...any) {
	t.Helper()
	if _, err := s.owner().Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("as the owner: %v", err)
	}
}

func TestAuditChainLinksRowsAndVerifies(t *testing.T) {
	s, c, ws := freshChain(t)
	if res := mustVerify(t, c); res.Status != auditchain.StatusOK || res.RowsChecked != 0 {
		t.Fatalf("an empty log: %+v", res)
	}
	chainEvents(t, s, ws, 12)
	res := wantOK(t, c, 12)
	if res.HeadSeq != 12 || res.FirstSeq != 1 || len(res.HeadHash) != 64 {
		t.Fatalf("head = %+v", res)
	}
	// Positions have no gaps and every row has both hashes.
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE seq IS NULL OR hash IS NULL OR prev_hash IS NULL`); n != 0 {
		t.Fatalf("%d rows without a chain", n)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE seq <> id`); n != 12 && n != 0 {
		t.Logf("ids and positions differ in %d rows (identity gaps), which is fine", n)
	}
	// A rolled-back change leaves no hole.
	ctx := context.Background()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := audit.Record(ctx, tx, audit.Entry{WorkspaceID: &ws, Action: audit.WorkspaceRename}); err != nil {
		t.Fatal(err)
	}
	_ = tx.Rollback(ctx)
	chainEvents(t, s, ws, 1)
	wantOK(t, c, 13)

	// Two events of one transaction are chained in order.
	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for i := range 3 {
			if err := audit.Record(ctx, tx, audit.Entry{WorkspaceID: &ws, Action: audit.WorkspaceRename, Details: map[string]any{"i": i}}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wantOK(t, c, 16)
}

func TestAuditChainDetectsUpdateDeleteAndReorder(t *testing.T) {
	ids := func(s *server) []int64 {
		rows, err := s.owner().Query(context.Background(), `SELECT id FROM deskdb.audit_events ORDER BY seq`)
		if err != nil {
			t.Fatal(err)
		}
		out, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	t.Run("update", func(t *testing.T) {
		s, c, ws := freshChain(t)
		chainEvents(t, s, ws, 10)
		wantOK(t, c, 10)
		id := ids(s)[4]
		ownerExec(t, s, `UPDATE deskdb.audit_events SET actor_id = $2 WHERE id = $1`, id, uuid.New())
		res := wantBroken(t, c, auditchain.CodeContentChanged, 5)
		if res.Broken.ID != id {
			t.Fatalf("named row %d, want %d", res.Broken.ID, id)
		}
	})
	t.Run("update of the details and the time", func(t *testing.T) {
		s, c, ws := freshChain(t)
		for _, set := range []string{`details = '{"name": "other"}'`, `created_at = created_at + interval '1 second'`, `ip = '198.51.100.1'`, `action = 'workspace.delete'`} {
			ownerExec(t, s, `TRUNCATE deskdb.audit_events`)
			chainEvents(t, s, ws, 6)
			wantOK(t, c, 6)
			ownerExec(t, s, `UPDATE deskdb.audit_events SET `+set+` WHERE seq = 3`)
			wantBroken(t, c, auditchain.CodeContentChanged, 3)
		}
	})
	t.Run("delete in the middle", func(t *testing.T) {
		s, c, ws := freshChain(t)
		chainEvents(t, s, ws, 10)
		ownerExec(t, s, `DELETE FROM deskdb.audit_events WHERE id = $1`, ids(s)[6])
		// The row after the hole is the first one that does not fit.
		res := wantBroken(t, c, auditchain.CodeGap, 8)
		if res.Broken.Detail == "" {
			t.Fatal("no detail")
		}
	})
	t.Run("delete of the oldest rows", func(t *testing.T) {
		s, c, ws := freshChain(t)
		chainEvents(t, s, ws, 10)
		ownerExec(t, s, `DELETE FROM deskdb.audit_events WHERE seq <= 3`)
		wantBroken(t, c, auditchain.CodeStartMissing, 4)
	})
	t.Run("delete of the newest rows is caught by the anchor", func(t *testing.T) {
		s, c, ws := freshChain(t)
		chainEvents(t, s, ws, 10)
		if _, err := c.Anchor(context.Background()); err != nil {
			t.Fatal(err)
		}
		wantOK(t, c, 10)
		ownerExec(t, s, `DELETE FROM deskdb.audit_events WHERE seq > 7`)
		wantBroken(t, c, auditchain.CodeTailMissing, 8)
	})
	t.Run("reorder", func(t *testing.T) {
		s, c, ws := freshChain(t)
		chainEvents(t, s, ws, 10)
		// Swap the positions of two rows.
		ownerExec(t, s, `UPDATE deskdb.audit_events SET seq = -4 WHERE seq = 4`)
		ownerExec(t, s, `UPDATE deskdb.audit_events SET seq = 4 WHERE seq = 5`)
		ownerExec(t, s, `UPDATE deskdb.audit_events SET seq = 5 WHERE seq = -4`)
		wantBroken(t, c, auditchain.CodeLinkBroken, 4)
	})
	t.Run("reorder by swapping content", func(t *testing.T) {
		s, c, ws := freshChain(t)
		chainEvents(t, s, ws, 10)
		ownerExec(t, s, `
			WITH a AS (SELECT id, details FROM deskdb.audit_events WHERE seq = 4), b AS (SELECT id, details FROM deskdb.audit_events WHERE seq = 5)
			UPDATE deskdb.audit_events e SET details = CASE e.seq WHEN 4 THEN (SELECT details FROM b) ELSE (SELECT details FROM a) END WHERE e.seq IN (4, 5)`)
		wantBroken(t, c, auditchain.CodeContentChanged, 4)
	})
	t.Run("an insert of a forged row in the middle", func(t *testing.T) {
		s, c, ws := freshChain(t)
		chainEvents(t, s, ws, 5)
		// Even the owner cannot place a row with the trigger's help in the
		// past: it gets the next position, and a hand-made one does not fit.
		ownerExec(t, s, `ALTER TABLE deskdb.audit_events DISABLE TRIGGER audit_events_chain_seal`)
		ownerExec(t, s, `INSERT INTO deskdb.audit_events (workspace_id, action) VALUES ($1, 'workspace.rename')`, ws)
		ownerExec(t, s, `ALTER TABLE deskdb.audit_events ENABLE TRIGGER audit_events_chain_seal`)
		ownerExec(t, s, `UPDATE deskdb.audit_events SET seq = 6, prev_hash = (SELECT hash FROM deskdb.audit_events WHERE seq = 5), hash = '\x00' WHERE seq IS NULL`)
		res := mustVerify(t, c)
		if res.Status != auditchain.StatusBroken {
			t.Fatalf("%+v", res)
		}
	})
	t.Run("a hash removed after the backfill", func(t *testing.T) {
		s, c, ws := freshChain(t)
		chainEvents(t, s, ws, 6)
		ownerExec(t, s, `UPDATE deskdb.audit_events SET seq = NULL, prev_hash = NULL, hash = NULL WHERE seq = 2`)
		res := mustVerify(t, c)
		if res.Status != auditchain.StatusBroken {
			t.Fatalf("%+v", res)
		}
	})
}

func TestAuditChainRuntimeRoleCannotChangeRows(t *testing.T) {
	s, _, ws := freshChain(t)
	chainEvents(t, s, ws, 3)
	ctx := context.Background()
	denied := func(sql string) {
		t.Helper()
		_, err := s.pool.Exec(ctx, sql)
		var pe *pgconn.PgError
		if !errors.As(err, &pe) || pe.Code != "42501" {
			t.Errorf("%s: %v, want permission denied", sql, err)
		}
	}
	denied(`UPDATE deskdb.audit_events SET action = 'x'`)
	denied(`DELETE FROM deskdb.audit_events`)
	denied(`TRUNCATE deskdb.audit_events`)
	denied(`UPDATE deskdb.audit_anchors SET head_seq = 1`)
	denied(`DELETE FROM deskdb.audit_anchors`)
	denied(`INSERT INTO deskdb.audit_anchors (head_seq, head_hash, row_count) VALUES (1, '\x00', 1)`)
	denied(`INSERT INTO deskdb.audit_prunes (through_seq, last_hash, rows_pruned, cutoff) VALUES (1, '\x00', 1, now())`)
	denied(`DELETE FROM deskdb.audit_prunes`)
	denied(`ALTER TABLE deskdb.audit_events DISABLE TRIGGER ALL`)
	// INSERT and SELECT work, and the chain columns it sets itself are ignored.
	if _, err := s.pool.Exec(ctx, `INSERT INTO deskdb.audit_events (action, seq, hash) VALUES ('workspace.rename', 99, '\x01')`); err != nil {
		t.Fatalf("insert: %v", err)
	}
	for _, tbl := range []string{"audit_events", "audit_anchors", "audit_prunes"} {
		if _, err := s.pool.Exec(ctx, `SELECT count(*) FROM deskdb.`+tbl); err != nil {
			t.Errorf("select %s: %v", tbl, err)
		}
	}
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE seq = 99`); n != 0 {
		t.Fatalf("an inserted position was kept")
	}
	// The grants survive a new run of sync_roles (every migration and restore).
	ownerExec(t, s, `SELECT deskdb.sync_roles()`)
	denied(`UPDATE deskdb.audit_events SET action = 'x'`)
	denied(`DELETE FROM deskdb.audit_anchors`)
}

func TestAuditChainPruningKeepsItVerifiable(t *testing.T) {
	s, _, ws := freshChain(t)
	// The retention of this instance, as the check compares it with each marker.
	c := auditchain.New(auditchain.Options{Pool: s.pool, Retention: 30 * 24 * time.Hour, RetentionKnown: true})
	ctx := context.Background()
	// 40 days of events, one a day, the oldest first (as time goes).
	ownerExec(t, s, `ALTER TABLE deskdb.audit_events DISABLE TRIGGER audit_events_chain_seal`)
	ownerExec(t, s, `
		INSERT INTO deskdb.audit_events (workspace_id, action, created_at)
		SELECT $1, 'workspace.rename', now() - make_interval(days => d) + interval '12 hours' FROM generate_series(40, 1, -1) AS d`, ws)
	ownerExec(t, s, `ALTER TABLE deskdb.audit_events ENABLE TRIGGER audit_events_chain_seal`)
	// The rows were stored without a chain; the backfill makes one.
	if res := mustVerify(t, c); res.Status != auditchain.StatusPending || res.PendingRows != 40 {
		t.Fatalf("before the backfill: %+v", res)
	}
	if n, err := c.Backfill(ctx); err != nil || n != 40 {
		t.Fatalf("backfill: %d, %v", n, err)
	}
	wantOK(t, c, 40)
	anchorBefore, err := c.Anchor(ctx)
	if err != nil || anchorBefore == nil || anchorBefore.HeadSeq != 40 {
		t.Fatalf("anchor: %+v, %v", anchorBefore, err)
	}

	n, err := auditlog.Prune(ctx, s.owner(), 30*24*time.Hour, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if n != 10 {
		t.Fatalf("pruned %d events, want the 10 older than 30 days", n)
	}
	res := wantOK(t, c, 30)
	if res.FirstSeq != 11 || res.PruneMarkers != 1 {
		t.Fatalf("after pruning: %+v", res)
	}
	var through int64
	var rows int64
	if err := s.pool.QueryRow(ctx, `SELECT through_seq, rows_pruned FROM deskdb.audit_prunes`).Scan(&through, &rows); err != nil || through != 10 || rows != 10 {
		t.Fatalf("marker: %d, %d, %v", through, rows, err)
	}
	// New events continue the chain, and the next pruning adds a marker.
	chainEvents(t, s, ws, 3)
	wantOK(t, c, 33)
	// The anchor of before is still valid: its row is in the log.
	if res := mustVerify(t, c); res.AnchorsChecked != 1 {
		t.Fatalf("anchors checked: %+v", res)
	}

	// Removing the marker, or cutting the oldest rows further, is noticed.
	ownerExec(t, s, `DELETE FROM deskdb.audit_events WHERE seq = 11`)
	wantBroken(t, c, auditchain.CodeStartMissing, 12)

	// The function refuses to prune what is not a day old, and the runtime
	// role cannot reach the rows another way.
	if _, err := s.owner().Exec(ctx, `SELECT deskdb.audit_prune(now(), 100)`); err == nil {
		t.Fatal("pruned the recent log")
	}
	if n, err := auditlog.Prune(ctx, s.owner(), 0, time.Now()); err != nil || n != 0 {
		t.Fatalf("prune with 0: %d, %v", n, err)
	}
}

func TestAuditChainPruneOnTheOwnerConnection(t *testing.T) {
	s, c, ws := freshChain(t)
	chainEvents(t, s, ws, 4)
	ownerExec(t, s, `UPDATE deskdb.audit_events SET created_at = created_at - interval '60 days'`) // content changed, but that is not under test
	// With an owner URL the chain prunes on it, with the pool otherwise.
	owner := auditchain.New(auditchain.Options{Pool: s.pool, OwnerURL: testutil.OwnerURL(t, s.pool)})
	_ = c
	if _, err := owner.PruneBefore(context.Background(), time.Now().Add(-30*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	// All but the newest row go; the newest is the head and stays.
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events`); n != 1 {
		t.Fatalf("%d rows left, want the head", n)
	}
}

func TestAuditChainBackfillOfExistingRows(t *testing.T) {
	s, c, ws := freshChain(t)
	ctx := context.Background()
	// An install from before the chain: rows without hashes.
	ownerExec(t, s, `ALTER TABLE deskdb.audit_events DISABLE TRIGGER audit_events_chain_seal`)
	ownerExec(t, s, `INSERT INTO deskdb.audit_events (workspace_id, action, details) SELECT $1, 'workspace.rename', jsonb_build_object('i', i) FROM generate_series(1, 25) i`, ws)
	ownerExec(t, s, `ALTER TABLE deskdb.audit_events ENABLE TRIGGER audit_events_chain_seal`)

	res := mustVerify(t, c)
	if res.Status != auditchain.StatusPending || res.PendingRows != 25 || res.RowsChecked != 0 {
		t.Fatalf("before: %+v", res)
	}
	// Events written while the backfill is not done wait behind the old rows.
	chainEvents(t, s, ws, 5)
	res = mustVerify(t, c)
	if res.Status != auditchain.StatusPending || res.PendingRows != 30 {
		t.Fatalf("during: %+v", res)
	}
	// Part of the work done: valid so far, the rest pending.
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT deskdb.audit_backfill(10)`).Scan(&n); err != nil || n != 10 {
		t.Fatalf("one batch: %d, %v", n, err)
	}
	res = mustVerify(t, c)
	if res.Status != auditchain.StatusPending || res.RowsChecked != 10 || res.PendingRows != 20 {
		t.Fatalf("half way: %+v (broken %+v)", res, res.Broken)
	}
	// A change to an already chained row is found even now.
	ownerExec(t, s, `UPDATE deskdb.audit_events SET object_id = 'x' WHERE seq = 4`)
	wantBroken(t, c, auditchain.CodeContentChanged, 4)
	ownerExec(t, s, `UPDATE deskdb.audit_events SET object_id = '' WHERE seq = 4`)

	done, err := c.Backfill(ctx)
	if err != nil || done != 20 {
		t.Fatalf("backfill: %d, %v", done, err)
	}
	wantOK(t, c, 30)
	// The chain follows the ids, the old rows first.
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events a JOIN deskdb.audit_events b ON b.seq = a.seq + 1 WHERE b.id < a.id`); n != 0 {
		t.Fatalf("%d rows out of id order", n)
	}
	// From now on rows are chained at once.
	chainEvents(t, s, ws, 2)
	wantOK(t, c, 32)
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE seq IS NULL`); n != 0 {
		t.Fatalf("%d rows unchained", n)
	}
	if again, err := c.Backfill(ctx); err != nil || again != 0 {
		t.Fatalf("a second backfill did %d, %v", again, err)
	}
}

func TestAuditChainConcurrentWritersDoNotFork(t *testing.T) {
	s, c, ws := freshChain(t)
	const writers, each = 8, 25
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	start := time.Now()
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				ctx := context.Background()
				err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
					// Some other change in the same transaction, then the event,
					// then more: the event is not last.
					if _, err := tx.Exec(ctx, `UPDATE deskdb.workspaces SET name = name WHERE id = $1`, ws); err != nil {
						return err
					}
					if err := audit.Record(ctx, tx, audit.Entry{WorkspaceID: &ws, Action: audit.WorkspaceRename, Details: map[string]any{"w": w, "i": i}}); err != nil {
						return err
					}
					_, err := tx.Exec(ctx, `UPDATE deskdb.workspaces SET name = name WHERE id = $1`, ws)
					return err
				})
				if err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("a writer failed: %v", err)
	}
	took := time.Since(start)
	res := wantOK(t, c, writers*each)
	if res.HeadSeq != writers*each {
		t.Fatalf("head = %d", res.HeadSeq)
	}
	t.Logf("%d concurrent audit writes by %d writers in %s (%.2f ms each, %.0f/s)", writers*each, writers, took,
		float64(took.Microseconds())/1000/float64(writers*each), float64(writers*each)/took.Seconds())
}

// BenchmarkAuditWrite measures an audit row in the transaction of a change,
// with the chain (the trigger of migration 0051) and without it.
func BenchmarkAuditWrite(b *testing.B) {
	s, _, ws := freshChain(b)
	ctx := context.Background()
	run := func(b *testing.B, parallel bool) {
		b.ResetTimer()
		write := func() {
			err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
				return audit.Record(ctx, tx, audit.Entry{WorkspaceID: &ws, Action: audit.WorkspaceRename, Details: map[string]any{"name": "x"}})
			})
			if err != nil {
				b.Error(err)
			}
		}
		if parallel {
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					write()
				}
			})
			return
		}
		for range b.N {
			write()
		}
	}
	b.Run("chained/serial", func(b *testing.B) { run(b, false) })
	b.Run("chained/parallel", func(b *testing.B) { run(b, true) })
	ownerExec(b, s, `ALTER TABLE deskdb.audit_events DISABLE TRIGGER audit_events_chain_seal`)
	b.Run("unchained/serial", func(b *testing.B) { run(b, false) })
	b.Run("unchained/parallel", func(b *testing.B) { run(b, true) })
	ownerExec(b, s, `ALTER TABLE deskdb.audit_events ENABLE TRIGGER audit_events_chain_seal`)
}

// TestAuditChainCost reports what the chain adds to a write and to a check.
func TestAuditChainCost(t *testing.T) {
	s, c, ws := freshChain(t)
	ctx := context.Background()
	const n = 300
	timeit := func() time.Duration {
		begin := time.Now()
		for i := range n {
			recordEvent(t, s, ws, i)
		}
		return time.Since(begin)
	}
	ownerExec(t, s, `ALTER TABLE deskdb.audit_events DISABLE TRIGGER audit_events_chain_seal`)
	plain := timeit()
	ownerExec(t, s, `ALTER TABLE deskdb.audit_events ENABLE TRIGGER audit_events_chain_seal`)
	ownerExec(t, s, `TRUNCATE deskdb.audit_events`)
	chained := timeit()
	t.Logf("%d audit writes: %.2f ms each without the chain, %.2f ms each with it", n, float64(plain.Microseconds())/1000/n, float64(chained.Microseconds())/1000/n)

	// A bulk size: verify and backfill 100,000 rows.
	ownerExec(t, s, `TRUNCATE deskdb.audit_events`)
	ownerExec(t, s, `ALTER TABLE deskdb.audit_events DISABLE TRIGGER audit_events_chain_seal`)
	ownerExec(t, s, `INSERT INTO deskdb.audit_events (workspace_id, action, details, ip, user_agent) SELECT $1, 'workspace.rename', jsonb_build_object('i', i, 'name', 'Name ' || i), '203.0.113.7', 'agent' FROM generate_series(1, 100000) i`, ws)
	ownerExec(t, s, `ALTER TABLE deskdb.audit_events ENABLE TRIGGER audit_events_chain_seal`)
	begin := time.Now()
	if done, err := c.Backfill(ctx); err != nil || done != 100000 {
		t.Fatalf("backfill: %d, %v", done, err)
	}
	backfill := time.Since(begin)
	begin = time.Now()
	wantOK(t, c, 100000)
	t.Logf("100,000 rows: backfill %s, verification %s", backfill, time.Since(begin))
}

type hmacSigner struct{ key []byte }

func (h hmacSigner) Algorithm() string { return "hmac-sha256-test" }
func (h hmacSigner) Sign(_ context.Context, payload []byte) ([]byte, error) {
	m := hmac.New(sha256.New, h.key)
	m.Write(payload)
	return m.Sum(nil), nil
}
func (h hmacSigner) Verify(ctx context.Context, payload, sig []byte) error {
	want, _ := h.Sign(ctx, payload)
	if !hmac.Equal(want, sig) {
		return errors.New("signature mismatch")
	}
	return nil
}

func TestAuditChainSignerHook(t *testing.T) {
	s, _, ws := freshChain(t)
	ctx := context.Background()
	chainEvents(t, s, ws, 5)
	// Signatures are stored through the owner connection (M5 review S4).
	c := auditchain.New(auditchain.Options{Pool: s.pool, OwnerURL: testutil.OwnerURL(t, s.pool)})
	c.SetSigner(hmacSigner{key: []byte("k")})
	a, err := c.Anchor(ctx)
	if err != nil || a == nil {
		t.Fatalf("anchor: %v", err)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.audit_anchors WHERE signature IS NOT NULL AND signature_alg = 'hmac-sha256-test'`); n != 1 {
		t.Fatalf("%d signed anchors, want 1", n)
	}
	res := wantOK(t, c, 5)
	if res.UnsignedAnchors != 0 {
		t.Fatalf("%+v", res)
	}
	// A signature cannot be replaced by the runtime role, and a forged one is found.
	ownerExec(t, s, `UPDATE deskdb.audit_anchors SET signature = '\x00'`)
	wantBroken(t, c, auditchain.CodeBadSignature, 5)
}

func TestAuditAnchorIsInTheBackupManifestAndAnnounced(t *testing.T) {
	s := startWebhooks(t)
	ada, ws := s.admin()
	ctx := context.Background()
	if _, err := s.owner().Exec(ctx, `TRUNCATE deskdb.audit_events, deskdb.audit_anchors, deskdb.audit_prunes`); err != nil {
		t.Fatal(err)
	}
	c := s.app.AuditChain
	chainEvents(t, s, ws.ID, 7)

	// A webhook receives the anchor, as an info notice.
	rc := newReceiver(t)
	ada.ok(http.MethodPut, adminURL("alerts", "channels"), map[string]any{
		"emailEnabled": true, "webhookUrl": rc.srv.URL + "/hook", "language": "en",
	}, nil)
	a, err := c.Anchor(ctx)
	if err != nil || a == nil {
		t.Fatalf("anchor: %+v, %v", a, err)
	}
	stored := int64(s.count(`SELECT count(*) FROM deskdb.audit_events`)) // the events of 7 writes and the channel change
	if a.HeadSeq != stored || a.Rows != stored || stored < 7 {
		t.Fatalf("anchor = %+v, %d rows stored", a, stored)
	}
	waitFor(t, s, 0, "the anchor on the webhook", func() bool { return len(rc.all()) >= 1 })
	got := rc.all()[0]
	if got.doc["key"] != auditchain.KeyAnchor || got.doc["severity"] != "info" {
		t.Fatalf("webhook = %s", got.body)
	}
	if args, _ := got.doc["args"].(map[string]any); args["head"] != a.HeadHash {
		t.Fatalf("webhook args = %v, want head %s", args, a.HeadHash)
	}
	// It is no banner, and no mail went to the admins.
	if n := s.count(`SELECT count(*) FROM deskdb.instance_alerts WHERE key = $1 AND cleared_at IS NULL`, auditchain.KeyAnchor); n != 0 {
		t.Fatalf("%d open alerts", n)
	}
	if got := s.mailsTo("instance_alert", "ada@example.com"); len(got) != 0 {
		t.Fatalf("%d anchor mails", len(got))
	}

	// Every backup carries the head of the moment.
	chainEvents(t, s, ws.ID, 2)
	_, res := writeArchive(t, s.engine(t.TempDir()), backup.Instance())
	head := res.Manifest.AuditAnchor
	if head == nil || head.HeadSeq != stored+2 || head.Rows != stored+2 || len(head.HeadHash) != 64 {
		t.Fatalf("manifest anchor = %+v", head)
	}
	if want := mustVerify(t, c); want.HeadHash != head.HeadHash {
		t.Fatalf("manifest head %s, log head %s", head.HeadHash, want.HeadHash)
	}
	// A base backup has it too.
	base := createBase(ada, ws.ID, "Chained")
	_, res = writeArchive(t, s.engine(t.TempDir()), backup.OneBase(base.ID))
	if res.Manifest.AuditAnchor == nil || res.Manifest.AuditAnchor.HeadSeq < stored+2 {
		t.Fatalf("base manifest anchor = %+v", res.Manifest.AuditAnchor)
	}
}

func TestAuditChainSurvivesBackupAndRestore(t *testing.T) {
	s, c, ws := freshChain(t)
	chainEvents(t, s, ws, 6)
	if _, err := c.Anchor(context.Background()); err != nil {
		t.Fatal(err)
	}
	path, _ := writeArchive(t, s.engine(t.TempDir()), backup.Instance())
	target := restoreTarget(t, "s13chain")
	eng := &backup.Engine{Pool: target, Tools: toolsFor(target), DataDir: t.TempDir()}
	ctx := context.Background()
	plan, err := eng.Preflight(ctx, openArchive(t, path), backup.RestoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{Plan: plan}); err != nil {
		t.Fatalf("restore: %v", err)
	}
	restored := auditchain.New(auditchain.Options{Pool: target})
	res, err := restored.Verify(ctx)
	if err != nil || res.Status != auditchain.StatusOK || res.RowsChecked == 0 || res.AnchorsChecked != 1 {
		t.Fatalf("restored chain: %+v, %v", res, err)
	}
	// The restored database goes on chaining.
	if _, err := target.Exec(ctx, `INSERT INTO deskdb.audit_events (action) VALUES ('workspace.rename')`); err != nil {
		t.Fatal(err)
	}
	if res, err = restored.Verify(ctx); err != nil || res.Status != auditchain.StatusOK {
		t.Fatalf("after one more event: %+v, %v", res, err)
	}
}

func TestAuditVerifyEndpoints(t *testing.T) {
	s := start(t)
	s.app.AuditLog.SetVerifyInterval(0) // every check scans; the cache has its own test
	ada, ws := s.admin()
	chainEvents(t, s, ws.ID, 3)

	var out auditchain.Verification
	ada.ok(http.MethodPost, adminURL("audit", "verify"), nil, &out)
	if out.Status != auditchain.StatusOK || out.RowsChecked < 3 {
		t.Fatalf("admin check = %+v", out)
	}
	out = auditchain.Verification{}
	ada.ok(http.MethodPost, url("workspaces", ws.ID.String(), "audit", "verify"), nil, &out)
	if out.Status != auditchain.StatusOK {
		t.Fatalf("workspace check = %+v", out)
	}

	// Tampering shows, and names the row.
	ownerExec(t, s, `UPDATE deskdb.audit_events SET ip = 'tampered' WHERE seq = 2`)
	out = auditchain.Verification{}
	ada.ok(http.MethodPost, url("workspaces", ws.ID.String(), "audit", "verify"), nil, &out)
	if out.Status != auditchain.StatusBroken || out.Broken == nil || out.Broken.Seq != 2 || out.Broken.Code != auditchain.CodeContentChanged {
		t.Fatalf("tampered check = %+v / %+v", out, out.Broken)
	}

	// A member without audit.read, and an outsider, may not.
	s.addAccount("eve@example.com", "Eve")
	eve := s.signIn("eve@example.com")
	r := eve.send(http.MethodPost, url("workspaces", ws.ID.String(), "audit", "verify"), nil)
	if r.status != http.StatusNotFound && r.status != http.StatusForbidden {
		t.Fatalf("outsider got %d", r.status)
	}
	r = eve.send(http.MethodPost, adminURL("audit", "verify"), nil)
	r.wantStatus(http.StatusNotFound)
}

// M5 review S3: a pruning marker that cut away more than the retention allows
// (or any marker, with retention 0) is found, however it came about.
func TestAuditChainFlagsAMarkerThatCutMoreThanTheRetention(t *testing.T) {
	s, _, ws := freshChain(t)
	ctx := context.Background()
	ownerExec(t, s, `ALTER TABLE deskdb.audit_events DISABLE TRIGGER audit_events_chain_seal`)
	ownerExec(t, s, `
		INSERT INTO deskdb.audit_events (workspace_id, action, created_at)
		SELECT $1, 'workspace.rename', now() - make_interval(days => d) + interval '12 hours' FROM generate_series(40, 1, -1) AS d`, ws)
	ownerExec(t, s, `ALTER TABLE deskdb.audit_events ENABLE TRIGGER audit_events_chain_seal`)
	plain := auditchain.New(auditchain.Options{Pool: s.pool})
	if _, err := plain.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	// Somebody prunes at 30 days.
	if n, err := auditlog.Prune(ctx, s.owner(), 30*24*time.Hour, time.Now()); err != nil || n != 10 {
		t.Fatalf("prune: %d, %v", n, err)
	}
	with := func(keep time.Duration) *auditchain.Chain {
		return auditchain.New(auditchain.Options{Pool: s.pool, Retention: keep, RetentionKnown: true})
	}
	wantOK(t, with(30*24*time.Hour), 30)
	wantOK(t, with(7*24*time.Hour), 30) // retention shorter than what was cut: fine
	wantOK(t, plain, 30)                // retention not known: not compared
	wantBroken(t, with(365*24*time.Hour), auditchain.CodeMarkerMismatch, 10)
	res := wantBroken(t, with(0), auditchain.CodeMarkerMismatch, 10) // kept forever, yet a marker exists
	if !strings.Contains(res.Broken.Detail, "forever") {
		t.Fatalf("detail: %s", res.Broken.Detail)
	}
}

// M5 review S3, S4, S2: the runtime role can neither prune, nor store a
// signature, nor change the signing keys; the owner can.
func TestTheRuntimeRoleCannotPruneSignOrChangeSigningKeys(t *testing.T) {
	s, _, ws := freshChain(t)
	ctx := context.Background()
	chainEvents(t, s, ws, 3)
	a, err := auditchain.New(auditchain.Options{Pool: s.pool}).Anchor(ctx)
	if err != nil || a == nil {
		t.Fatalf("anchor: %v", err)
	}
	denied := func(what, sql string, args ...any) {
		t.Helper()
		_, err := s.pool.Exec(ctx, sql, args...)
		var pe *pgconn.PgError
		if !errors.As(err, &pe) || pe.Code != "42501" {
			t.Errorf("%s as the runtime role: %v, want permission denied", what, err)
		}
	}
	denied("audit_prune", `SELECT deskdb.audit_prune(now() - interval '25 hours', 100)`)
	denied("audit_set_signature", `SELECT deskdb.audit_set_signature('anchor', $1, '\x00', 'x')`, a.ID)
	denied("INSERT into signing_keys", `INSERT INTO deskdb.signing_keys (id, ed25519_public, ed25519_sealed, mldsa65_public, mldsa65_sealed, state, retired_at)
		VALUES (repeat('ab', 16), '\x00', '\x00', '\x00', '\x00', 'retired', now())`)
	denied("UPDATE signing_keys", `UPDATE deskdb.signing_keys SET state = 'retired', retired_at = now()`)
	denied("DELETE from signing_keys", `DELETE FROM deskdb.signing_keys`)
	if n := s.count(`SELECT count(*) FROM deskdb.signing_keys`); n != 1 {
		t.Fatalf("the runtime role cannot read the signing keys: %d", n)
	}
	// The owner may.
	var stored bool
	if err := s.owner().QueryRow(ctx, `SELECT deskdb.audit_set_signature('anchor', $1, '\x00', 'x')`, a.ID).Scan(&stored); err != nil || !stored {
		t.Fatalf("as the owner: %v %v", stored, err)
	}
	// A restore or a migration keeps it so.
	ownerExec(t, s, `SELECT deskdb.sync_roles()`)
	denied("audit_prune after sync_roles", `SELECT deskdb.audit_prune(now() - interval '25 hours', 100)`)
}

// M5 review S2: only keys whose id is the one of their public halves are
// trusted for archives; the signing key is created through the owner.
func TestSigningKeysAreCreatedByTheOwnerAndTrustedByTheirPublicHalves(t *testing.T) {
	s := start(t)
	ctx := context.Background()
	ids := pqsign.KeyIDs(ctx, s.pool)
	if len(ids) != 1 {
		t.Fatalf("ids: %v", ids)
	}
	ownerExec(t, s, `INSERT INTO deskdb.signing_keys (id, ed25519_public, ed25519_sealed, mldsa65_public, mldsa65_sealed, state, retired_at)
		VALUES (repeat('ab', 16), '\x00', '\x00', '\x00', '\x00', 'retired', now())`)
	if got := pqsign.KeyIDs(ctx, s.pool); len(got) != 1 || got[0] != ids[0] {
		t.Fatalf("a made-up row is trusted: %v", got)
	}

	// A fresh instance: the runtime role cannot make the key, the owner can.
	ownerExec(t, s, `DELETE FROM deskdb.signing_keys`)
	keys := testKeyring(t)
	if err := pqsign.NewStore(s.pool, keys).Ensure(ctx); err == nil {
		t.Fatal("the runtime role created a signing key")
	}
	store := pqsign.NewStore(s.pool, keys)
	store.SetKeyWriter(func(context.Context) (pqsign.DB, func(), error) { return s.owner(), func() {}, nil })
	if err := store.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.signing_keys WHERE state = 'current'`); n != 1 {
		t.Fatalf("%d current keys", n)
	}
}

// M5 review S8: the workspace check shares one result for a while, and shows
// the instance-wide counts to instance admins only.
func TestTheWorkspaceAuditCheckIsRateLimitedAndHidesInstanceCounts(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	chainEvents(t, s, ws.ID, 3)
	s.addAccount("olive@example.org", "Olive")
	s.addMember(ws.ID, userID(s, "olive@example.org"), "owner")
	olive := s.signIn("olive@example.org")
	checkURL := url("workspaces", ws.ID.String(), "audit", "verify")

	var first, second, plain auditchain.Verification
	ada.ok(http.MethodPost, checkURL, nil, &first)
	if first.Status != auditchain.StatusOK || first.RowsChecked < 3 || first.HeadHash == "" {
		t.Fatalf("admin: %+v", first)
	}
	// Tampering within the window is not scanned for again.
	ownerExec(t, s, `UPDATE deskdb.audit_events SET ip = 'tampered' WHERE seq = 2`)
	ada.ok(http.MethodPost, checkURL, nil, &second)
	if second.Status != auditchain.StatusOK || !second.CheckedAt.Equal(first.CheckedAt) {
		t.Fatalf("a second check inside the window ran again: %+v", second)
	}
	olive.ok(http.MethodPost, checkURL, nil, &plain)
	if plain.Status != auditchain.StatusOK || plain.RowsChecked != 0 || plain.HeadHash != "" || plain.HeadSeq != 0 || plain.PruneMarkers != 0 {
		t.Fatalf("a workspace owner saw instance counts: %+v", plain)
	}
	// The admin panel's check and the command always scan.
	var admin auditchain.Verification
	ada.ok(http.MethodPost, adminURL("audit", "verify"), nil, &admin)
	if admin.Status != auditchain.StatusBroken {
		t.Fatalf("the admin check did not scan: %+v", admin)
	}
}
