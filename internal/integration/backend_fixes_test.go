package integration

import (
	"context"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/api"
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
