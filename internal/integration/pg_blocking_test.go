package integration

// What a database login can hold up without any right: PostgreSQL's queue for
// NOTIFY, which the whole server shares, and the tables it reads.

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/pgconn"
	"github.com/Delogon/deskdb/internal/testutil"
)

// One login listens and keeps a transaction open, another notifies without
// end. The test server's queue is shared, so the threshold is far down: some
// fifty of its pages of 8 kB.
func TestLoginsCannotFillTheNotificationQueue(t *testing.T) {
	f := startLogins(t)
	ctx := context.Background()
	reader, _ := f.newRead()
	writer, _ := f.newApp()

	holder := f.mustConnect(reader, "")
	idle := f.mustConnect(reader, "")
	young := f.mustConnect(writer, writer.Database)
	// In the holder's database: since PostgreSQL 19, a session is only behind on
	// notifications of a channel of its own database that it listens to.
	flood := f.mustConnect(reader, "")
	for _, sql := range []string{`SET statement_timeout = 0`, `SET idle_in_transaction_session_timeout = 0`, `LISTEN x`, `BEGIN`, `SELECT 1`} {
		if err := run(holder, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	notify := func(c *pgx.Conn) error {
		return run(c, `SELECT pg_notify('x', repeat(g::text, 7000 / length(g::text))) FROM generate_series(1, 50) g`)
	}
	usage := func() (part float64) {
		t.Helper()
		if err := f.pool.QueryRow(ctx, `SELECT pg_notification_queue_usage()`).Scan(&part); err != nil {
			t.Fatal(err)
		}
		return part
	}
	w := f.manager.PgConn.NewQueueWatch()
	if w.Threshold != 0.10 {
		t.Errorf("sessions are ended from %v on", w.Threshold)
	}
	w.Threshold, w.MinAge = 5e-5, 700*time.Millisecond
	for round := 0; usage() < 2*w.Threshold; round++ {
		if round == 100 {
			t.Fatalf("the queue does not fill: %g", usage())
		}
		if err := notify(flood); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(w.MinAge)
	if err := run(young, `BEGIN`); err != nil {
		t.Fatal(err)
	}
	var stop atomic.Bool
	// Several at once: they wait for each other's commits, which is what shows them.
	flooding := []*pgx.Conn{flood}
	for range 3 {
		flooding = append(flooding, f.mustConnect(writer, writer.Database))
	}
	var flooded sync.WaitGroup
	for _, c := range flooding {
		flooded.Go(func() {
			// Bounded, whatever happens: 400 kB in each round.
			for range 200 {
				if stop.Load() || notify(c) != nil {
					return
				}
			}
		})
	}
	if err := w.Check(ctx); err != nil {
		t.Errorf("check: %v", err)
	}
	stop.Store(true)
	flooded.Wait()
	for i, c := range flooding {
		if c.Ping(ctx) == nil {
			t.Errorf("session %d that notifies goes on", i)
		}
	}
	if holder.Ping(ctx) == nil {
		t.Error("the session that holds the queue goes on")
	}
	if got := usage(); got >= w.Threshold {
		t.Errorf("the queue is still %g full", got)
	}
	if err := idle.Ping(ctx); err != nil {
		t.Errorf("an idle session was ended: %v", err)
	}
	if err := young.Ping(ctx); err != nil {
		t.Errorf("a short transaction was ended: %v", err)
	}
	if f.get(reader.ID).State != pgconn.StateActive || f.get(writer.ID).State != pgconn.StateActive {
		t.Error("a login was switched off")
	}

	o, err := f.server.Alerts.List(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	var said string
	for _, a := range o.Open {
		if a.Key == pgconn.KeyNotifyQueue {
			said = fmt.Sprint(a.Severity, a.Args["logins"])
		}
	}
	if !strings.Contains(said, "warning") || !strings.Contains(said, reader.Role) || !strings.Contains(said, writer.Database) {
		t.Errorf("the alert says %q", said)
	}
}

// An event that nobody was notified of still goes out, a few seconds later.
func TestTheRelayFindsEventsWithoutANotification(t *testing.T) {
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	relay := outbox.NewRelay(pool)
	got := make(chan string, 10)
	relay.Subscribe(func(_ context.Context, events []outbox.Stored) {
		for _, ev := range events {
			got <- ev.Name
		}
	})
	done := make(chan error, 1)
	go func() { done <- relay.Run(ctx) }()
	testutil.Eventually(t, 10*time.Second, "the relay listens", func() bool {
		var n int
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND query LIKE 'LISTEN deskdb_outbox%'`).Scan(&n)
		return n > 0
	})
	admin, err := pgx.Connect(ctx, testutil.AdminURL(t, pool))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(context.Background()) }()
	if _, err := admin.Exec(ctx, `SET session_replication_role = replica`); err != nil { // no trigger, no NOTIFY
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, admin, func(tx pgx.Tx) error {
		return outbox.Add(ctx, tx, outbox.Event{Topic: outbox.TopicUser, Name: "quiet"})
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case name := <-got:
		if name != "quiet" {
			t.Errorf("event %q", name)
		}
	case <-time.After(15 * time.Second):
		t.Error("the event was not delivered")
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("the relay ended with %v", err)
	}
}

// A read connection that keeps a transaction open must not stop a change of
// the table it read, and the change must not stop the table for the others
// while it waits.
func TestAReaderDoesNotBlockChangesOfItsTable(t *testing.T) {
	h := startPgBase(t, func(cfg *kernel.Config) { cfg.BackfillThreshold = 1 })
	ctx := context.Background()
	number := addField(h.ada, h.people.ID, "Number", "text", nil)
	addRecords(h.ada, h.people, "Ada", "Edsger")
	ts := createSeries(h.ada, h.server, h.base.ID, "Readings", map[string]any{"partitionWidth": "month"})
	addRecordsWith(h.ada, ts.table.ID, []api.RecordInput{ts.reading(monthStart(4).Add(time.Hour), "a", 1), ts.reading(time.Now(), "a", 2)})
	h.ada.ok(http.MethodPut, retentionURL(ts.table.ID, h.base.ID, "/retention"), map[string]any{"days": 30, "confirm": "Readings"}, nil)
	c := h.connection(h.ada, api.PgConnectionCreate{}).Connection
	background, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := h.manager.StartMaintenance(background); err != nil {
		t.Fatal(err)
	}

	during := func(what string, table api.Table, change func()) {
		t.Helper()
		testutil.EventuallyState(t, 40*time.Second, "the views before: "+what, func() (bool, string) {
			got := h.find(c.ID)
			return got.State == "active" && !got.Updating, fmt.Sprintf("%+v", got)
		})
		conn := h.open(c)
		for _, sql := range []string{
			`SET statement_timeout = 0`, `SET idle_in_transaction_session_timeout = 0`, `BEGIN`, `SELECT * FROM "` + table.Name + `"`,
		} {
			if _, err := conn.Exec(ctx, sql); err != nil {
				t.Fatalf("%s: %s: %v", what, sql, err)
			}
		}
		// Somebody else reads the table all the time.
		schema, physical := h.physical(table.ID)
		var stop atomic.Bool
		longest := make(chan time.Duration, 1)
		go func() {
			var most time.Duration
			for !stop.Load() {
				at := time.Now()
				if _, err := h.pool.Exec(ctx, `SELECT count(*) FROM `+pgx.Identifier{schema, physical}.Sanitize()); err != nil {
					t.Errorf("%s: read the table: %v", what, err)
					break
				}
				most = max(most, time.Since(at))
				time.Sleep(20 * time.Millisecond)
			}
			longest <- most
		}()
		at := time.Now()
		change()
		took := time.Since(at)
		stop.Store(true)
		most := <-longest
		t.Logf("%s took %s, others waited %s at most", what, took.Round(time.Millisecond), most.Round(time.Millisecond))
		if took < time.Second {
			t.Errorf("%s: the reader was not in the way, so this proves nothing", what)
		}
		if took > 20*time.Second || most > 4*time.Second {
			t.Errorf("%s: took %s, and others waited %s", what, took, most)
		}
		if conn.Ping(ctx) == nil {
			t.Errorf("%s: the session in the way goes on", what)
		}
	}

	during("adding a field", h.people, func() { addField(h.ada, h.people.ID, "Added", "text", nil) })
	h.ada.ok(http.MethodPatch, url("fields", number.ID.String()), map[string]any{"unique": true}, nil)
	during("ending a unique rule", h.people, func() {
		h.ada.ok(http.MethodPatch, url("fields", number.ID.String()), map[string]any{"unique": false}, nil)
	})
	conversion := map[string]any{"type": "number", "options": integerOptions}
	var preview api.FieldConversionPreview
	h.ada.ok(http.MethodPost, url("fields", number.ID.String(), "conversion", "preview"), conversion, &preview)
	if !preview.Background || preview.BlockedReason != "" {
		t.Fatalf("preview %+v", preview)
	}
	conversion["token"] = preview.Token
	during("starting a conversion", h.people, func() {
		h.ada.ok(http.MethodPost, url("fields", number.ID.String(), "conversion"), conversion, nil)
	})
	during("cancelling a conversion", h.people, func() {
		h.ada.ok(http.MethodPost, url("fields", number.ID.String(), "conversion", "cancel"), nil, nil)
	})
	during("retention", ts.table, func() {
		if skips, err := h.app.Retention.RunAll(ctx); err != nil || len(skips) != 0 {
			t.Errorf("retention: %v %v", skips, err)
		}
	})
	if n := h.count(`SELECT count(*) FROM ` + pgx.Identifier{ts.schema, ts.physical}.Sanitize()); n != 1 {
		t.Errorf("%d readings after the retention", n)
	}
}
