package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/testutil"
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
	if _, err := s.owner().Exec(ctx, `ALTER TABLE deskdb.webhook_events RENAME TO webhook_events_away`); err != nil {
		t.Fatal(err)
	}
	restored := false
	restore := func() {
		if !restored {
			restored = true
			if _, err := s.owner().Exec(ctx, `ALTER TABLE deskdb.webhook_events_away RENAME TO webhook_events`); err != nil {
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
	ensureHistoryBack(t, s, 401) // M7-D03: the history is partitioned by month
	if _, err := s.owner().Exec(ctx, `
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

// One event that cannot be turned into deliveries is retried and then parked;
// the events behind it, in any workspace, still go out.
func TestAStuckWebhookEventDoesNotBlockTheOthers(t *testing.T) {
	s := startWebhooks(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "CRM")
	table := createTable(admin, base.ID, "Leads")
	name := primary(admin, table)
	rc := newReceiver(t)
	hook := createWebhook(admin, base.ID, api.WebhookCreate{
		Name: "Sync", URL: rc.srv.URL, Events: []string{webhooks.EventRecordCreated, webhooks.EventRecordUpdated},
	})
	ctx := context.Background()
	// Adding a delivery for a created record fails, as a broken table or
	// template would.
	if _, err := s.owner().Exec(ctx, `
		ALTER TABLE deskdb.webhook_deliveries ADD CONSTRAINT boom CHECK (event <> 'record.created') NOT VALID`); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = s.owner().Exec(ctx, `ALTER TABLE deskdb.webhook_deliveries DROP CONSTRAINT IF EXISTS boom`)
	}()

	rec := addRecords(admin, table, "Ada")[0]
	admin.ok(http.MethodPatch, url("tables", table.ID.String(), "records"),
		api.RecordsUpdate{Records: []api.RecordPatch{{ID: rec.ID, Values: map[string]any{name.ID.String(): "Ada L."}}}}, nil)

	// The update goes out although the created event in front of it is stuck.
	waitFor(t, s, 0, "the update delivery", func() bool {
		for _, g := range rc.all() {
			if g.event() == webhooks.EventRecordUpdated {
				return true
			}
		}
		return false
	})
	// Hurry the retries along until the stuck event is parked.
	deadline := time.Now().Add(30 * time.Second)
	for {
		var parked int
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.webhook_events WHERE failed_at IS NOT NULL AND last_error IS NOT NULL`).Scan(&parked); err != nil {
			t.Fatal(err)
		}
		if parked == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the stuck event was not set aside")
		}
		_, _ = s.pool.Exec(ctx, `UPDATE deskdb.webhook_events SET retry_at = now() WHERE failed_at IS NULL AND retry_at IS NOT NULL`)
		_, _ = s.pool.Exec(ctx, `UPDATE deskdb.jobs SET run_at = now() WHERE kind = 'webhooks.fanout' AND state IN ('queued', 'failed')`)
		time.Sleep(100 * time.Millisecond)
	}
	var w api.Webhook
	admin.ok(http.MethodGet, url("webhooks", hook.Webhook.ID.String()), nil, &w)
	if !w.Enabled {
		t.Fatal("the webhook was turned off by one stuck event")
	}
	var dead int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.jobs WHERE kind = 'webhooks.fanout' AND state = 'dead'`).Scan(&dead); err != nil || dead != 0 {
		t.Fatalf("%d dead fanout jobs: %v", dead, err)
	}
}

// After a rotation, deliveries carry a signature of the new secret and one of
// the old, until the grace period ends.
func TestRotatedSecretStillSignsForADay(t *testing.T) {
	s := startWebhooks(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "CRM")
	table := createTable(admin, base.ID, "Leads")
	rc := newReceiver(t)
	hook := createWebhook(admin, base.ID, api.WebhookCreate{
		Name: "Sync", URL: rc.srv.URL, Events: []string{webhooks.EventRecordCreated},
	})
	var rotated api.WebhookSecret
	admin.ok(http.MethodPost, url("webhooks", hook.Webhook.ID.String(), "rotate-secret"), nil, &rotated)
	if rotated.Secret == hook.Secret {
		t.Fatal("the secret did not change")
	}
	addRecords(admin, table, "Ada")
	waitFor(t, s, 0, "a delivery", func() bool { return len(rc.all()) >= 1 })
	g := rc.all()[0]
	for _, secret := range []string{rotated.Secret, hook.Secret} {
		if err := webhooks.Verify(secret, g.header.Get(webhooks.HeaderSignature), g.header.Get(webhooks.HeaderTimestamp),
			g.body, time.Now(), 5*time.Minute); err != nil {
			t.Fatalf("a secret does not verify during the grace period: %v", err)
		}
	}

	// Past the grace period only the new secret signs.
	if _, err := s.pool.Exec(context.Background(), `UPDATE deskdb.webhooks SET previous_secret_until = now() - interval '1 minute' WHERE id = $1`, hook.Webhook.ID); err != nil {
		t.Fatal(err)
	}
	addRecords(admin, table, "Grace")
	waitFor(t, s, 0, "a second delivery", func() bool { return len(rc.all()) >= 2 })
	g = rc.all()[1]
	if webhooks.Verify(hook.Secret, g.header.Get(webhooks.HeaderSignature), g.header.Get(webhooks.HeaderTimestamp),
		g.body, time.Now(), 5*time.Minute) == nil {
		t.Fatal("the old secret still signs after the grace period")
	}
	if err := webhooks.Verify(rotated.Secret, g.header.Get(webhooks.HeaderSignature), g.header.Get(webhooks.HeaderTimestamp),
		g.body, time.Now(), 5*time.Minute); err != nil {
		t.Fatal(err)
	}
}

// A webhook whose owner loses the right to manage webhooks is turned off, as
// an automation fails when its owner loses automations.manage.
func TestWebhookStopsWhenItsOwnerIsDemoted(t *testing.T) {
	s := startWebhooks(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "CRM")
	table := createTable(admin, base.ID, "Leads")
	rc := newReceiver(t)
	owner := s.member(ws.ID, "leaving@example.org", "Lena", authz.RoleAdmin)
	hook := createWebhook(owner, base.ID, api.WebhookCreate{
		Name: "Sync", URL: rc.srv.URL, Events: []string{webhooks.EventRecordCreated},
	})
	addRecords(admin, table, "First")
	waitFor(t, s, 0, "the first request", func() bool { return len(rc.all()) >= 1 })

	admin.ok(http.MethodPatch, url("workspaces", ws.ID.String(), "members", userID(s, "leaving@example.org").String()),
		map[string]string{"role": string(authz.RoleViewer)}, nil)
	addRecords(admin, table, "Second")
	var w api.Webhook
	waitFor(t, s, 0, "the webhook to be disabled", func() bool {
		admin.ok(http.MethodGet, url("webhooks", hook.Webhook.ID.String()), nil, &w)
		return !w.Enabled
	})
	if !strings.Contains(w.DisabledReason, "can no longer manage webhooks") {
		t.Fatalf("reason %q", w.DisabledReason)
	}
	time.Sleep(200 * time.Millisecond)
	if n := len(rc.all()); n != 1 {
		t.Fatalf("%d requests after the demotion", n)
	}
}

// An M2 database is migrated to M3: members become owners, constraints and
// defaults arrive, audit events survive and the instance is marked so that it
// keeps them until the operator chooses a retention.
func TestUpgradeFromM2(t *testing.T) {
	ctx := context.Background()
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	pool = testutil.OwnerPool(t, pool) // the schema is dropped and rebuilt: the owner's job
	all, err := db.LoadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	// Leave the database fully migrated for whoever runs next.
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), `DROP SCHEMA IF EXISTS deskdb CASCADE`); err != nil {
			t.Error(err)
		}
		if _, err := all.Apply(context.Background(), pool); err != nil {
			t.Error(err)
		}
	})

	if _, err := pool.Exec(ctx, `DROP SCHEMA deskdb CASCADE`); err != nil {
		t.Fatal(err)
	}
	if _, err := all.UpTo(8).Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}

	// What an M2 server had written.
	var ws, ada, bob uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO deskdb.workspaces (name) VALUES ('Home') RETURNING id`).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	for email, id := range map[string]*uuid.UUID{"ada@example.org": &ada, "bob@example.org": &bob} {
		if err := pool.QueryRow(ctx, `INSERT INTO deskdb.users (email, name, password_hash) VALUES ($1, 'x', 'x') RETURNING id`, email).Scan(id); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO deskdb.memberships (workspace_id, user_id, role) VALUES ($1, $2, 'member')`, ws, *id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO deskdb.audit_events (workspace_id, actor_id, action, created_at)
		VALUES ($1, $2, 'user.login', now() - interval '500 days'), ($1, $2, 'base.create', now())`, ws, ada); err != nil {
		t.Fatal(err)
	}

	applied, err := all.Apply(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied) == 0 || applied[0] != 9 {
		t.Fatalf("applied %v", applied)
	}
	var owners int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.memberships WHERE role = 'owner'`).Scan(&owners); err != nil || owners != 2 {
		t.Fatalf("%d owners: %v", owners, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE deskdb.memberships SET role = 'member' WHERE user_id = $1`, bob); err == nil {
		t.Fatal("the role constraint is missing")
	}
	var events int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.audit_events`).Scan(&events); err != nil || events != 2 {
		t.Fatalf("%d audit events kept: %v", events, err)
	}
	var marked bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.instance_flags WHERE name = 'audit_keep_until_configured')`).Scan(&marked); err != nil || !marked {
		t.Fatalf("the upgraded instance is not marked to keep its audit events: %v", err)
	}
	if pending, err := all.Status(ctx, pool); err != nil || len(pending) != 0 {
		t.Fatalf("pending %v: %v", pending, err)
	}
}

// A new installation gets no mark and so the default retention.
func TestNewInstallationUsesTheDefaultAuditRetention(t *testing.T) {
	s := start(t)
	var marked bool
	if err := s.pool.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM deskdb.instance_flags)`).Scan(&marked); err != nil || marked {
		t.Fatalf("a new installation is marked: %v", err)
	}
}

// The sweep fails a delivery whose job was lost and removes old finished
// deliveries, also when there are more than one batch of them.
func TestWebhookSweepFailsLostDeliveriesAndPrunesOldOnes(t *testing.T) {
	s := startWebhooks(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "CRM")
	rc := newReceiver(t)
	hook := createWebhook(admin, base.ID, api.WebhookCreate{
		Name: "Sync", URL: rc.srv.URL, Events: []string{webhooks.EventRecordCreated},
	})
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO deskdb.webhook_deliveries (id, webhook_id, event, order_key, seq, body, status, created_at)
		VALUES (gen_random_uuid(), $1, 'record.created', gen_random_uuid(), 1, '{}', 'pending', now() - interval '20 minutes')`, hook.Webhook.ID); err != nil {
		t.Fatal(err)
	}
	// 4500 old finished deliveries: more than two batches.
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO deskdb.webhook_deliveries (id, webhook_id, event, order_key, seq, body, status, created_at, finished_at)
		SELECT gen_random_uuid(), $1, 'record.created', gen_random_uuid(), 100 + g, '{}', 'delivered',
			now() - interval '60 days', now() - interval '60 days'
		FROM generate_series(1, 4500) g`, hook.Webhook.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE deskdb.job_schedules SET next_run_at = now() WHERE name = 'webhooks-sweep'`); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, 0, "the sweep", func() bool {
		return s.count(`SELECT count(*) FROM deskdb.webhook_deliveries WHERE status = 'delivered'`) == 0 &&
			s.count(`SELECT count(*) FROM deskdb.webhook_deliveries WHERE seq = 1 AND status = 'failed'`) == 1
	})
}
