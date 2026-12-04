package integration

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/webhooks"
)

// A database problem while webhooks collect an event must not lose the event:
// the relay keeps it and offers it again.
func TestWebhookEventsSurviveACollectFailure(t *testing.T) {
	s := startWebhooks(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "CRM")
	table := createTable(admin, base.ID, "Leads")
	rc := newReceiver(t)
	created := createWebhook(admin, base.ID, api.WebhookCreate{
		Name: "CRM sync", URL: rc.srv.URL + "/hook", Events: []string{webhooks.EventRecordCreated},
	})

	ctx := context.Background()
	// With the table gone, collecting fails.
	if _, err := s.pool.Exec(ctx, `ALTER TABLE deskdb.webhook_events RENAME TO webhook_events_away`); err != nil {
		t.Fatal(err)
	}
	restored := false
	restore := func() {
		if !restored {
			restored = true
			if _, err := s.pool.Exec(ctx, `ALTER TABLE deskdb.webhook_events_away RENAME TO webhook_events`); err != nil {
				t.Error(err)
			}
		}
	}
	defer restore()

	addRecords(admin, table, "Ada")
	// Give the relay time to try and fail at least once.
	time.Sleep(800 * time.Millisecond)
	if len(rc.all()) != 0 {
		t.Fatal("delivered while collecting was broken")
	}
	var pending int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.outbox WHERE event = 'records.changed'`).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending == 0 {
		t.Fatal("the relay dropped the event after a failed collect")
	}
	restore()
	waitFor(t, s, 0, "the event after recovery", func() bool { return len(deliveries(admin, created.Webhook.ID)) >= 1 })
	waitFor(t, s, 0, "the delivery", func() bool { return len(rc.all()) >= 1 })
}

// Pruning handles a backlog of several batches, keeps what is newer than the
// cutoff even between old entries, and finds nothing the second time.
func TestHistoryPruneBacklogBiggerThanABatch(t *testing.T) {
	s := start(t)
	ctx := context.Background()
	ws := uuid.New()
	tbl := uuid.New()
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO deskdb.record_history (workspace_id, table_id, record_id, action, source, created_at)
		SELECT $1, $2, gen_random_uuid(), 'update', 'api',
			CASE WHEN g % 5000 = 0 THEN now() ELSE now() - interval '400 days' END
		FROM generate_series(1, 25000) g`, ws, tbl); err != nil {
		t.Fatal(err)
	}
	n, err := history.Prune(ctx, s.pool, 365*24*time.Hour)
	if err != nil || n != 24995 {
		t.Fatalf("pruned %d entries: %v", n, err)
	}
	var left int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.record_history WHERE table_id = $1`, tbl).Scan(&left); err != nil || left != 5 {
		t.Fatalf("%d entries left: %v", left, err)
	}
	if n, err := history.Prune(ctx, s.pool, 365*24*time.Hour); err != nil || n != 0 {
		t.Fatalf("second prune removed %d: %v", n, err)
	}
}
