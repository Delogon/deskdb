package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/testutil"
	"github.com/Delogon/deskdb/internal/webhooks"
)

// Alerts without SMTP (M5-S05): the store, the banner's live push, the
// channels and their daily deduplication.

func getAlerts(c *client, lang string) admin.AlertOverview {
	c.t.Helper()
	var out admin.AlertOverview
	r := c.sendWith(http.MethodGet, adminURL("alerts"), nil, http.Header{
		"Origin": {testutil.PublicOrigin}, "Sec-Fetch-Site": {"same-origin"}, "Accept-Language": {lang},
	})
	r.wantStatus(http.StatusOK)
	r.into(&out)
	return out
}

func raiseBackupFailed(t *testing.T, s *server, msg string) {
	t.Helper()
	if err := s.app.Alerts.Raise(context.Background(), alerts.KeyBackupFailed, alerts.SeverityCritical, map[string]any{
		"trigger": "scheduled", "started": "2026-12-05 03:00 UTC", "attempts": 3, "target": "/data/backups", "error": msg,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestTheAlertBannerReachesAdminsLiveAndOnlyAdmins(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	grace := s.stranger("grace@example.org", "Grace")

	// Ada follows her own user, as the app shell does.
	live := openLive(t, s, ticket(t, ada).Ticket)
	live.expect(api.MsgReady)
	live.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: api.ResourceUser, ID: ada.session().User.ID.String()})
	live.expect(api.MsgSubscribed)

	raiseBackupFailed(t, s, "disk full")
	if got := live.expect(api.MsgEvent); got.Name != "alerts.changed" {
		t.Fatalf("the event is %+v", got)
	}
	out := getAlerts(ada, "en")
	if len(out.Open) != 1 || out.Open[0].Key != "backup.failed" || out.Open[0].Title != "A backup failed" ||
		out.Open[0].Path != "/admin/backups" || !strings.Contains(out.Open[0].Message, "Error: disk full") ||
		out.Open[0].Severity != alerts.SeverityCritical {
		t.Fatalf("open alerts: %+v", out.Open)
	}
	de := getAlerts(ada, "de")
	if de.Open[0].Title != "Ein Backup ist fehlgeschlagen" || !strings.Contains(de.Open[0].Message, "Fehler: disk full") {
		t.Fatalf("German alert: %+v", de.Open[0])
	}
	// The same condition again changes nothing and announces nothing.
	raiseBackupFailed(t, s, "disk full")
	if n := s.count(`SELECT count(*) FROM deskdb.instance_alerts`); n != 1 {
		t.Fatalf("%d alert rows after a repeated raise, want 1", n)
	}

	// Somebody who is not an admin does not even learn that the route exists.
	grace.send(http.MethodGet, adminURL("alerts"), nil).refused(http.StatusNotFound, "not found")

	// Acknowledging announces too, and takes it off the banner but not out of the list.
	ada.ok(http.MethodPost, adminURL("alerts", out.Open[0].ID.String(), "acknowledge"), nil, nil)
	live.expect(api.MsgEvent)
	after := getAlerts(ada, "en")
	if len(after.Open) != 1 || after.Open[0].AcknowledgedAt == nil || after.Open[0].AcknowledgedBy == nil {
		t.Fatalf("after acknowledging: %+v", after.Open)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'admin.alert_acknowledge'`); n != 1 {
		t.Fatalf("%d acknowledge events", n)
	}

	// Clearing moves it to the history and announces it.
	if err := s.app.Alerts.Clear(context.Background(), alerts.KeyBackupFailed); err != nil {
		t.Fatal(err)
	}
	live.expect(api.MsgEvent)
	cleared := getAlerts(ada, "en")
	if len(cleared.Open) != 0 || len(cleared.History) != 1 || cleared.History[0].ClearedAt == nil {
		t.Fatalf("after clearing: open %d, history %+v", len(cleared.Open), cleared.History)
	}
	// Clearing what is not open is no event and no error.
	if err := s.app.Alerts.Clear(context.Background(), "nothing.here"); err != nil {
		t.Fatal(err)
	}
}

func TestAlertsAreNotifiedOncePerKeyChannelAndDay(t *testing.T) {
	s := startWebhooks(t)
	ada, _ := s.admin()
	rc := newReceiver(t)
	push := newReceiver(t)

	// Out of the box only e-mail is on, and the heartbeat is off.
	var ch alerts.ChannelSettings
	ada.ok(http.MethodGet, adminURL("alerts", "channels"), nil, &ch)
	if !ch.EmailEnabled || ch.WebhookURL != "" || ch.NtfySet || ch.HeartbeatSet || !ch.CanStoreSecrets {
		t.Fatalf("default channels: %+v", ch)
	}
	var saved admin.ChannelsSaved
	ada.ok(http.MethodPut, adminURL("alerts", "channels"), map[string]any{
		"emailEnabled": true, "webhookUrl": rc.srv.URL + "/hook", "ntfyUrl": push.srv.URL + "/my-topic", "language": "en",
	}, &saved)
	if !strings.HasPrefix(saved.WebhookSecret, "whsec_") || !saved.Settings.WebhookSecretSet || !saved.Settings.NtfySet ||
		saved.Settings.NtfyHost != push.srv.URL {
		t.Fatalf("saved: %+v", saved)
	}
	// The secret is shown once: reading the settings or saving again does not return it.
	var again admin.ChannelsSaved
	ada.ok(http.MethodPut, adminURL("alerts", "channels"), map[string]any{
		"emailEnabled": true, "webhookUrl": rc.srv.URL + "/hook", "language": "en",
	}, &again)
	if again.WebhookSecret != "" || !again.Settings.NtfySet {
		t.Fatalf("saved again: %+v", again)
	}
	// The audit trail names what changed, never a URL or a secret.
	events := s.rows(`SELECT details::text FROM deskdb.audit_events WHERE action = 'admin.alert_channels_update' ORDER BY id`)
	if len(events) != 2 || !strings.Contains(events[0], "webhookSecret") || strings.Contains(strings.Join(events, ""), saved.WebhookSecret) ||
		strings.Contains(strings.Join(events, ""), "my-topic") || strings.Contains(strings.Join(events, ""), "/hook") {
		t.Fatalf("audit events: %v", events)
	}
	raw := string(ada.send(http.MethodGet, adminURL("alerts", "channels"), nil).body)
	if strings.Contains(raw, saved.WebhookSecret) || strings.Contains(raw, "my-topic") {
		t.Fatalf("the channel settings give away a secret: %s", raw)
	}

	raiseBackupFailed(t, s, "disk full")
	waitFor(t, s, 0, "the webhook and the push", func() bool { return len(rc.all()) >= 1 && len(push.all()) >= 1 })
	mails := func() int {
		return s.count(`SELECT count(*) FROM deskdb.jobs WHERE kind = 'mail.send' AND payload->>'template' = 'instance_alert'`)
	}
	if n := mails(); n != 1 {
		t.Fatalf("%d mails, want one for the one admin", n)
	}

	// The webhook is signed like DeskDB's own, and says what happened.
	got := rc.all()[0]
	if err := webhooks.Verify(saved.WebhookSecret, got.header.Get(webhooks.HeaderSignature),
		got.header.Get(webhooks.HeaderTimestamp), got.body, time.Now(), time.Minute); err != nil {
		t.Fatalf("signature: %v", err)
	}
	if got.event() != "instance.alert" || got.doc["key"] != "backup.failed" || got.doc["severity"] != "critical" ||
		got.doc["title"] != "A backup failed" {
		t.Fatalf("webhook body: %s", got.body)
	}
	p := push.all()[0]
	if p.header.Get("Title") != "A backup failed" || p.header.Get("Priority") != "5" || !strings.Contains(string(p.body), "disk full") {
		t.Fatalf("push: %v %s", p.header, p.body)
	}

	// Raised again, changed, cleared and raised again the same day: nobody is told twice.
	raiseBackupFailed(t, s, "disk still full")
	if err := s.app.Alerts.Clear(context.Background(), alerts.KeyBackupFailed); err != nil {
		t.Fatal(err)
	}
	raiseBackupFailed(t, s, "disk full again")
	time.Sleep(300 * time.Millisecond)
	if len(rc.all()) != 1 || len(push.all()) != 1 || mails() != 1 {
		t.Fatalf("notifications the same day: webhook %d, push %d, mail %d, want 1 each", len(rc.all()), len(push.all()), mails())
	}
	// Another key has its own allowance; the next day brings a new one.
	if err := s.app.Alerts.Raise(context.Background(), alerts.KeyJobsDead, alerts.SeverityWarning, map[string]any{"count": 2}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, 0, "the second key", func() bool { return len(rc.all()) >= 2 })
	s.exec(`UPDATE deskdb.alert_notifications SET day = day - 1`)
	raiseBackupFailed(t, s, "disk full again")
	waitFor(t, s, 0, "the next day", func() bool { return len(rc.all()) >= 3 && len(push.all()) >= 3 })
	if mails() != 3 {
		t.Fatalf("%d mails after the next day, want 3", mails())
	}

	// An acknowledged alert stops notifying.
	open := getAlerts(ada, "en").Open
	for _, a := range open {
		ada.ok(http.MethodPost, adminURL("alerts", a.ID.String(), "acknowledge"), nil, nil)
	}
	s.exec(`UPDATE deskdb.alert_notifications SET day = day - 1`)
	raiseBackupFailed(t, s, "disk full again")
	time.Sleep(300 * time.Millisecond)
	if len(rc.all()) != 3 {
		t.Fatalf("%d webhook calls after acknowledging, want 3", len(rc.all()))
	}

	// Turning e-mail off keeps the other channels.
	ada.ok(http.MethodPut, adminURL("alerts", "channels"), map[string]any{
		"emailEnabled": false, "webhookUrl": rc.srv.URL + "/hook", "language": "de",
	}, nil)
	if err := s.app.Alerts.Raise(context.Background(), "disk.low", alerts.SeverityInfo, map[string]any{"free": 1}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, 0, "the German webhook", func() bool { return len(rc.all()) >= 4 })
	if mails() != 3 {
		t.Fatalf("%d mails with e-mail off, want 3", mails())
	}
	if last := rc.all()[3]; last.doc["key"] != "disk.low" || last.doc["title"] != "disk.low" {
		t.Fatalf("a key nobody defined shows as itself: %s", last.body)
	}
}

func TestAlertChannelTestHeartbeatAndTheOutboundGuard(t *testing.T) {
	s := startWebhooks(t)
	ada, _ := s.admin()
	rc := newReceiver(t)
	beat := newReceiver(t)

	// No heartbeat is sent until one is set.
	s.app.Alerts.Heartbeat(context.Background())
	if len(beat.all()) != 0 {
		t.Fatal("a heartbeat went out without a URL")
	}
	ada.ok(http.MethodPut, adminURL("alerts", "channels"), map[string]any{
		"emailEnabled": true, "webhookUrl": rc.srv.URL + "/hook", "heartbeatUrl": beat.srv.URL + "/ping/abc", "language": "en",
	}, nil)
	s.app.Alerts.Heartbeat(context.Background())
	if got := beat.all(); len(got) != 1 {
		t.Fatalf("%d heartbeats, want 1", len(got))
	}
	var res admin.ChannelTest
	ada.ok(http.MethodPost, adminURL("alerts", "channels", "test"), nil, &res)
	if len(res.Results) != 2 || !res.Results[0].OK || !res.Results[1].OK || len(rc.all()) != 1 || rc.all()[0].event() != "instance.alert.test" {
		t.Fatalf("test: %+v, webhook calls %d", res, len(rc.all()))
	}
	// A receiver that fails shows in the test.
	rc.setReply(func(int, received) int { return http.StatusInternalServerError })
	ada.ok(http.MethodPost, adminURL("alerts", "channels", "test"), nil, &res)
	if res.Results[0].OK || !strings.Contains(res.Results[0].Error, "500") {
		t.Fatalf("a failing receiver: %+v", res)
	}
	// Turning things off.
	ada.ok(http.MethodPut, adminURL("alerts", "channels"), map[string]any{
		"emailEnabled": true, "webhookUrl": "", "heartbeatUrl": "", "language": "en",
	}, nil)
	var ch alerts.ChannelSettings
	ada.ok(http.MethodGet, adminURL("alerts", "channels"), nil, &ch)
	if ch.WebhookSecretSet || ch.HeartbeatSet || s.count(`SELECT count(*) FROM deskdb.alert_secrets`) != 0 {
		t.Fatalf("channels after turning off: %+v", ch)
	}
}

func TestAlertChannelsAreHeldToTheOutboundGuard(t *testing.T) {
	s := start(t) // loopback is not allowed here
	ada, _ := s.admin()
	for _, u := range []string{"http://127.0.0.1:9000/hook", "http://169.254.169.254/latest", "ftp://example.org/x", "https://user:pw@example.org/x", "https://example.org:25/x", "not a url"} {
		ada.send(http.MethodPut, adminURL("alerts", "channels"), map[string]any{
			"emailEnabled": true, "webhookUrl": u, "language": "en",
		}).wantStatus(http.StatusUnprocessableEntity)
	}
	for _, field := range []string{"ntfyUrl", "heartbeatUrl"} {
		ada.send(http.MethodPut, adminURL("alerts", "channels"), map[string]any{
			"emailEnabled": true, "webhookUrl": "", "language": "en", field: "http://10.0.0.5/x",
		}).wantStatus(http.StatusUnprocessableEntity)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.alert_secrets`); n != 0 {
		t.Fatalf("%d secrets stored after refused URLs", n)
	}
}

func TestAlertSecretsNeedASecretKey(t *testing.T) {
	s := startWithKeys(t, func(cfg *kernel.Config) { cfg.Outbound.AllowedNetworks = loopback }, nil)
	ada, _ := s.admin()
	ada.send(http.MethodPut, adminURL("alerts", "channels"), map[string]any{
		"emailEnabled": true, "webhookUrl": "https://example.org/hook", "language": "en",
	}).wantStatus(http.StatusConflict)
	// E-mail and the in-app banner need no key.
	ada.ok(http.MethodPut, adminURL("alerts", "channels"), map[string]any{
		"emailEnabled": false, "webhookUrl": "", "language": "de",
	}, nil)
	raiseBackupFailed(t, s, "x")
	if got := getAlerts(ada, "en"); len(got.Open) != 1 {
		t.Fatalf("open alerts without a key: %+v", got.Open)
	}
}
