package integration

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/webhooks"
)

// receiver is a webhook endpoint that records what it is sent and answers
// with the status its reply function picks.
type receiver struct {
	t   *testing.T
	srv *httptest.Server

	mu    sync.Mutex
	got   []received
	reply func(n int, r received) int
}

type received struct {
	header http.Header
	body   []byte
	doc    map[string]any
}

func (r received) event() string { return r.header.Get(webhooks.HeaderEvent) }

func newReceiver(t *testing.T) *receiver {
	rc := &receiver{t: t, reply: func(int, received) int { return http.StatusOK }}
	rc.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		got := received{header: req.Header.Clone(), body: body}
		_ = json.Unmarshal(body, &got.doc)
		rc.mu.Lock()
		rc.got = append(rc.got, got)
		n := len(rc.got)
		reply := rc.reply
		rc.mu.Unlock()
		status := reply(n, got)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(strings.Repeat("x", 3000)))
	}))
	t.Cleanup(rc.srv.Close)
	return rc
}

func (rc *receiver) setReply(f func(n int, r received) int) {
	rc.mu.Lock()
	rc.reply = f
	rc.mu.Unlock()
}

func (rc *receiver) all() []received {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return append([]received(nil), rc.got...)
}

// waitFor polls until cond holds, hurrying the webhook jobs along: a failed
// delivery runs again at once instead of after its backoff, and with
// maxAttempts set, no job gets more attempts than that.
func waitFor(t *testing.T, s *server, maxAttempts int, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		_, err := s.pool.Exec(context.Background(), `
			UPDATE deskdb.jobs SET run_at = now(),
				max_attempts = CASE WHEN $1 > 0 THEN LEAST(max_attempts, GREATEST($1, attempts + 1)) ELSE max_attempts END
			WHERE kind LIKE 'webhooks.%' AND state IN ('queued', 'failed')`, maxAttempts)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// startWebhooks starts a server that may call loopback receivers.
func startWebhooks(t *testing.T) *server {
	return startConfigured(t, func(cfg *kernel.Config) {
		cfg.Outbound.AllowedNetworks = loopback
	})
}

func createWebhook(c *client, baseID uuid.UUID, in api.WebhookCreate) api.WebhookSecret {
	c.t.Helper()
	var out api.WebhookSecret
	r := c.send(http.MethodPost, url("bases", baseID.String(), "webhooks"), in)
	r.wantStatus(http.StatusCreated)
	r.into(&out)
	return out
}

func deliveries(c *client, webhookID uuid.UUID) []api.WebhookDelivery {
	c.t.Helper()
	var page api.WebhookDeliveryPage
	c.ok(http.MethodGet, url("webhooks", webhookID.String(), "deliveries"), nil, &page)
	return page.Items
}

func TestWebhooksSendSignedRecordEventsInOrder(t *testing.T) {
	s := startWebhooks(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "CRM")
	table := createTable(admin, base.ID, "Leads")
	name := primary(admin, table)
	rc := newReceiver(t)

	created := createWebhook(admin, base.ID, api.WebhookCreate{
		Name: "CRM sync", URL: rc.srv.URL + "/hook?token=abc",
		Events: []string{webhooks.EventRecordCreated, webhooks.EventRecordUpdated, webhooks.EventRecordDeleted},
	})
	if !strings.HasPrefix(created.Secret, "whsec_") || created.Webhook.SecretHint != created.Secret[len(created.Secret)-4:] {
		t.Fatalf("secret %q, hint %q", created.Secret, created.Webhook.SecretHint)
	}
	// The secret is shown once: reading the webhook does not return it.
	r := admin.ok(http.MethodGet, url("webhooks", created.Webhook.ID.String()), nil, nil)
	if strings.Contains(string(r.body), created.Secret) {
		t.Fatal("reading a webhook returns its secret")
	}
	var stored []byte
	if err := s.pool.QueryRow(context.Background(), `SELECT secret FROM deskdb.webhooks WHERE id = $1`, created.Webhook.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stored), created.Secret) {
		t.Fatal("the secret is stored in the clear")
	}

	// The first delivery fails twice; the update behind it must wait.
	rc.setReply(func(n int, _ received) int {
		if n <= 2 {
			return http.StatusServiceUnavailable
		}
		return http.StatusOK
	})
	rec := addRecords(admin, table, "Ada")[0]
	admin.ok(http.MethodPatch, url("tables", table.ID.String(), "records"),
		api.RecordsUpdate{Records: []api.RecordPatch{{ID: rec.ID, Values: map[string]any{name.ID.String(): "Ada L."}}}}, nil)
	// The update is read when its event is processed; wait for that before
	// the record goes.
	waitFor(t, s, 0, "two deliveries", func() bool { return len(deliveries(admin, created.Webhook.ID)) >= 2 })
	deleteRecords(admin, table.ID, rec.ID)

	waitFor(t, s, 0, "five requests", func() bool { return len(rc.all()) >= 5 })
	got := rc.all()
	var events []string
	for _, g := range got {
		events = append(events, g.event())
	}
	want := []string{"record.created", "record.created", "record.created", "record.updated", "record.deleted"}
	if strings.Join(events, ",") != strings.Join(want, ",") {
		t.Fatalf("events arrived as %v, want %v", events, want)
	}

	for i, g := range got {
		if err := webhooks.Verify(created.Secret, g.header.Get(webhooks.HeaderSignature), g.header.Get(webhooks.HeaderTimestamp),
			g.body, time.Now(), 5*time.Minute); err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		if g.header.Get(webhooks.HeaderDelivery) != g.doc["id"] || g.header.Get(webhooks.HeaderIdempotency) != g.doc["id"] {
			t.Fatalf("request %d: delivery header %q, body id %v", i, g.header.Get(webhooks.HeaderDelivery), g.doc["id"])
		}
	}
	// A retry carries the same idempotency id.
	if got[0].doc["id"] != got[2].doc["id"] {
		t.Fatal("a retry changed the idempotency id")
	}
	// A tampered body does not verify.
	if webhooks.Verify(created.Secret, got[3].header.Get(webhooks.HeaderSignature), got[3].header.Get(webhooks.HeaderTimestamp),
		append([]byte(" "), got[3].body...), time.Now(), 5*time.Minute) == nil {
		t.Fatal("a changed body verified")
	}
	record := got[3].doc["record"].(map[string]any)
	if record["id"] != rec.ID.String() || record["fields"].(map[string]any)["Name"] != "Ada L." {
		t.Fatalf("update payload %s", got[3].body)
	}
	if got[4].doc["record"].(map[string]any)["id"] != rec.ID.String() {
		t.Fatalf("delete payload %s", got[4].body)
	}

	// The log shows each attempt with its status and a truncated response.
	log := deliveries(admin, created.Webhook.ID)
	if len(log) != 3 {
		t.Fatalf("log has %d deliveries", len(log))
	}
	first := log[2]
	if first.Status != "delivered" || first.Attempts != 3 || first.LastStatusCode == nil || *first.LastStatusCode != 200 {
		t.Fatalf("first delivery %+v", first)
	}
	var detail api.WebhookDeliveryDetail
	admin.ok(http.MethodGet, url("webhooks", created.Webhook.ID.String(), "deliveries", first.ID.String()), nil, &detail)
	if len(detail.AttemptsList) != 3 || *detail.AttemptsList[0].StatusCode != 503 || detail.AttemptsList[0].Success ||
		!detail.AttemptsList[2].Success || len(detail.AttemptsList[0].Response) != 2048 {
		t.Fatalf("attempts %+v", detail.AttemptsList)
	}

	// Rotating the secret signs later deliveries with the new one, and for a
	// grace period with the old one too.
	var rotated api.WebhookSecret
	admin.ok(http.MethodPost, url("webhooks", created.Webhook.ID.String(), "rotate-secret"), nil, &rotated)
	if rotated.Secret == created.Secret {
		t.Fatal("rotation kept the secret")
	}
	addRecords(admin, table, "Grace")
	waitFor(t, s, 0, "the sixth request", func() bool { return len(rc.all()) >= 6 })
	last := rc.all()[5]
	if webhooks.Verify(rotated.Secret, last.header.Get(webhooks.HeaderSignature), last.header.Get(webhooks.HeaderTimestamp), last.body, time.Now(), time.Minute) != nil ||
		webhooks.Verify(created.Secret, last.header.Get(webhooks.HeaderSignature), last.header.Get(webhooks.HeaderTimestamp), last.body, time.Now(), time.Minute) != nil {
		t.Fatal("during the grace period the new and the old secret both sign")
	}

	// Every change to the webhook is audited.
	for _, action := range []string{"webhook.create", "webhook.secret_rotate"} {
		if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = $1 AND object_id = $2`, action, created.Webhook.ID.String()); n != 1 {
			t.Fatalf("%d audit events %s", n, action)
		}
	}
	// The audit log keeps the host, never the URL with its query.
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE details::text LIKE '%token=abc%'`); n != 0 {
		t.Fatal("the audit log holds the webhook's URL query")
	}
}

func TestWebhooksRefusePrivateAddressesAndBadSettings(t *testing.T) {
	s := start(t) // no allow-list: only public addresses
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "CRM")
	other := createBase(admin, ws.ID, "Other")
	otherTable := firstTable(admin, other.ID)
	events := []string{webhooks.EventRecordCreated}

	for _, u := range []string{
		"http://127.0.0.1:8080/hook",
		"http://169.254.169.254/latest/meta-data",
		"http://[::1]/hook",
		"http://10.1.2.3/hook",
		"http://localhost/hook",
	} {
		admin.send(http.MethodPost, url("bases", base.ID.String(), "webhooks"),
			api.WebhookCreate{Name: "x", URL: u, Events: events}).refused(http.StatusUnprocessableEntity, "may not send requests")
	}
	for u, about := range map[string]string{
		"ftp://example.org/x":         "https://",
		"https://user:pw@example.org": "user name or password",
		"not a url":                   "https://",
	} {
		admin.send(http.MethodPost, url("bases", base.ID.String(), "webhooks"),
			api.WebhookCreate{Name: "x", URL: u, Events: events}).refused(http.StatusUnprocessableEntity, about)
	}
	// A table of another base cannot be the filter.
	admin.send(http.MethodPost, url("bases", base.ID.String(), "webhooks"),
		api.WebhookCreate{Name: "x", URL: "https://1.1.1.1/hook", Events: events, TableID: &otherTable.ID}).
		refused(http.StatusUnprocessableEntity, "not part of this base")
	if n := s.count(`SELECT count(*) FROM deskdb.webhooks`); n != 0 {
		t.Fatalf("%d webhooks were made", n)
	}
}

func TestWebhookPayloadTemplates(t *testing.T) {
	s := startWebhooks(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "CRM")
	table := createTable(admin, base.ID, "Leads")
	name := primary(admin, table)
	score := addField(admin, table.ID, "Score", "number", nil)
	rc := newReceiver(t)
	events := []string{webhooks.EventRecordCreated}
	path := url("bases", base.ID.String(), "webhooks")

	for tmpl, about := range map[string]string{
		`{"a": `:            "not valid JSON",
		`{"a": "{{nope}}"}`: "unknown placeholder",
		`{"a": "{{fields.` + uuid.NewString() + `}}"}`: "does not have",
		`{"a": "{{event"}`: "incomplete placeholder",
	} {
		admin.send(http.MethodPost, path, api.WebhookCreate{Name: "x", URL: rc.srv.URL, Events: events, TableID: &table.ID, PayloadTemplate: tmpl}).
			refused(http.StatusUnprocessableEntity, about)
	}
	// Field placeholders need a table filter.
	admin.send(http.MethodPost, path, api.WebhookCreate{Name: "x", URL: rc.srv.URL, Events: events,
		PayloadTemplate: `{"n": "{{fields.` + name.ID.String() + `}}"}`}).refused(http.StatusUnprocessableEntity, "Choose a table")

	tmpl := `{"text": "New lead {{fields.` + name.ID.String() + `}} ({{event}})", "score": "{{fields.` + score.ID.String() + `}}", "id": "{{record.id}}", "fixed": [1, true]}`
	hook := createWebhook(admin, base.ID, api.WebhookCreate{Name: "Chat", URL: rc.srv.URL, Events: events, TableID: &table.ID, PayloadTemplate: tmpl})
	other := createTable(admin, base.ID, "Other")
	addRecords(admin, other, "Ignored") // outside the table filter
	rec := addRecordsWith(admin, table.ID, []api.RecordInput{{Values: map[string]any{name.ID.String(): "Ada", score.ID.String(): 7}}})[0]

	waitFor(t, s, 0, "the request", func() bool { return len(rc.all()) >= 1 })
	time.Sleep(300 * time.Millisecond)
	got := rc.all()
	if len(got) != 1 {
		t.Fatalf("%d requests, want 1", len(got))
	}
	var doc map[string]any
	if err := json.Unmarshal(got[0].body, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["text"] != "New lead Ada (record.created)" || doc["score"] != float64(7) || doc["id"] != rec.ID.String() {
		t.Fatalf("rendered %s", got[0].body)
	}
	if webhooks.Verify(hook.Secret, got[0].header.Get(webhooks.HeaderSignature), got[0].header.Get(webhooks.HeaderTimestamp), got[0].body, time.Now(), time.Minute) != nil {
		t.Fatal("a templated body is not signed")
	}
}

// The delivery log is read by workspace admins: a failed connection must not
// store the receiver's URL, which can carry a token in its query.
func TestWebhookDeliveryLogNeverHoldsTheURL(t *testing.T) {
	s := startWebhooks(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "CRM")
	table := createTable(admin, base.ID, "Leads")
	rc := newReceiver(t)
	target := rc.srv.URL + "/hook?token=s3cret-token"
	rc.srv.Close() // nothing listens: the connection is refused
	hook := createWebhook(admin, base.ID, api.WebhookCreate{
		Name: "Gone", URL: target, Events: []string{webhooks.EventRecordCreated},
	})
	addRecords(admin, table, "Lead")
	id := hook.Webhook.ID.String()
	var detail api.WebhookDeliveryDetail
	waitFor(t, s, 1, "a failed attempt", func() bool {
		log := deliveries(admin, hook.Webhook.ID)
		if len(log) == 0 {
			return false
		}
		admin.ok(http.MethodGet, url("webhooks", id, "deliveries", log[0].ID.String()), nil, &detail)
		return len(detail.AttemptsList) > 0
	})
	for _, a := range detail.AttemptsList {
		if a.Error == "" || strings.Contains(a.Error, "s3cret-token") || strings.Contains(a.Error, "/hook") {
			t.Errorf("attempt error %q", a.Error)
		}
	}
}

func TestWebhooksAreDisabledAfterFailuresAndRedeliver(t *testing.T) {
	s := startWebhooks(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "CRM")
	table := createTable(admin, base.ID, "Leads")
	rc := newReceiver(t)
	rc.setReply(func(int, received) int { return http.StatusInternalServerError })
	hook := createWebhook(admin, base.ID, api.WebhookCreate{
		Name: "Flaky", URL: rc.srv.URL, Events: []string{webhooks.EventRecordCreated},
	})
	id := hook.Webhook.ID.String()

	for i := range webhooks.DisableAfter {
		addRecords(admin, table, "Lead "+string(rune('A'+i)))
	}
	var w api.Webhook
	waitFor(t, s, 2, "the webhook to be disabled", func() bool {
		admin.ok(http.MethodGet, url("webhooks", id), nil, &w)
		return !w.Enabled
	})
	if !strings.Contains(w.DisabledReason, "in a row failed") || w.DisabledAt == nil {
		t.Fatalf("disabled webhook %+v", w)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'webhook.disable' AND object_id = $1`, id); n != 1 {
		t.Fatalf("%d disable audit events", n)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.jobs WHERE kind = 'mail.send' AND payload->>'template' = 'webhook_disabled'`); n != 1 {
		t.Fatalf("%d notices sent", n)
	}
	// Nothing goes out while it is disabled.
	before := len(rc.all())
	addRecords(admin, table, "Quiet")
	time.Sleep(500 * time.Millisecond)
	if len(rc.all()) != before {
		t.Fatal("a disabled webhook sent a request")
	}

	// A failed delivery cannot be redelivered while the webhook is off.
	log := deliveries(admin, hook.Webhook.ID)
	var failed api.WebhookDelivery
	for _, d := range log {
		if d.Status == "failed" {
			failed = d
		}
	}
	if failed.ID == uuid.Nil {
		t.Fatalf("no failed delivery in %+v", log)
	}
	redeliver := url("webhooks", id, "deliveries", failed.ID.String(), "redeliver")
	admin.send(http.MethodPost, redeliver, nil).refused(http.StatusConflict, "Turn the webhook on")

	// Turned on again, its failures are forgotten, and a redelivery goes out
	// once with the same id.
	rc.setReply(func(int, received) int { return http.StatusNoContent })
	enabled := true
	admin.ok(http.MethodPatch, url("webhooks", id), api.WebhookUpdate{Enabled: &enabled}, &w)
	if !w.Enabled || w.DisabledReason != "" || w.ConsecutiveFailures != 0 {
		t.Fatalf("re-enabled webhook %+v", w)
	}
	admin.send(http.MethodPost, redeliver, nil).wantStatus(http.StatusAccepted)
	var detail api.WebhookDeliveryDetail
	waitFor(t, s, 0, "the redelivery", func() bool {
		admin.ok(http.MethodGet, url("webhooks", id, "deliveries", failed.ID.String()), nil, &detail)
		return detail.Status == "delivered"
	})
	lastAttempt := detail.AttemptsList[len(detail.AttemptsList)-1]
	if !lastAttempt.Manual || !lastAttempt.Success {
		t.Fatalf("redelivery attempt %+v", lastAttempt)
	}
	all := rc.all()
	if all[len(all)-1].header.Get(webhooks.HeaderDelivery) != failed.ID.String() {
		t.Fatal("the redelivery has another idempotency id")
	}
	admin.send(http.MethodPost, redeliver, nil).wantStatus(http.StatusAccepted)
}

func TestWebhookPayloadsFollowTheOwnersAccess(t *testing.T) {
	s := startWebhooks(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "CRM")
	table := createTable(admin, base.ID, "Leads")
	rc := newReceiver(t)

	owner := s.member(ws.ID, "owner2@example.org", "Olga", authz.RoleAdmin)
	hook := createWebhook(owner, base.ID, api.WebhookCreate{
		Name: "Sync", URL: rc.srv.URL, Events: []string{webhooks.EventRecordCreated, webhooks.EventFieldChanged},
	})
	addRecords(admin, table, "First")
	waitFor(t, s, 0, "the first request", func() bool { return len(rc.all()) >= 1 })

	// Once the owner leaves, the webhook sends nothing more on their behalf
	// and is turned off.
	admin.ok(http.MethodDelete, url("workspaces", ws.ID.String(), "members", userID(s, "owner2@example.org").String()), nil, nil)
	addRecords(admin, table, "Second")
	var w api.Webhook
	waitFor(t, s, 0, "the webhook to be disabled", func() bool {
		admin.ok(http.MethodGet, url("webhooks", hook.Webhook.ID.String()), nil, &w)
		return !w.Enabled
	})
	if !strings.Contains(w.DisabledReason, "can no longer read") {
		t.Fatalf("reason %q", w.DisabledReason)
	}
	if n := len(rc.all()); n != 1 {
		t.Fatalf("%d requests after the owner left", n)
	}
	// The former owner cannot see or change it.
	owner.send(http.MethodGet, url("webhooks", hook.Webhook.ID.String()), nil).wantStatus(http.StatusNotFound)

	// Whoever turns it back on becomes its owner.
	enabled := true
	admin.ok(http.MethodPatch, url("webhooks", hook.Webhook.ID.String()), api.WebhookUpdate{Enabled: &enabled}, &w)
	if w.CreatedBy == nil || *w.CreatedBy != userID(s, adminEmail) {
		t.Fatalf("owner after re-enabling %v", w.CreatedBy)
	}
	addField(admin, table.ID, "Score", "number", nil)
	waitFor(t, s, 0, "the field event", func() bool { return len(rc.all()) >= 2 })
	got := rc.all()[1]
	fields := got.doc["table"].(map[string]any)["fields"].([]any)
	if got.event() != webhooks.EventFieldChanged || fields[len(fields)-1].(map[string]any)["name"] != "Score" {
		t.Fatalf("field event %s", got.body)
	}
}

// loopback admits receivers on this machine.
var loopback = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}

// sinkURL is a receiver that accepts everything, shared by the role matrix.
var sinkURL = sync.OnceValue(func() string {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})).URL
})

// clearWebhooks removes the fixture base's webhooks, so the matrix, which
// makes many, stays below the limit per base.
func (f *roleFixture) clearWebhooks() {
	if _, err := f.s.pool.Exec(context.Background(), `DELETE FROM deskdb.webhooks WHERE base_id = $1`, f.base.ID); err != nil {
		f.s.t.Fatal(err)
	}
}

// webhook makes a webhook of the fixture base as its first owner.
func (f *roleFixture) webhook(enabled bool) api.Webhook {
	f.clearWebhooks()
	return createWebhook(f.ada, f.base.ID, api.WebhookCreate{
		Name: f.name("Hook"), URL: sinkURL(), Events: []string{webhooks.EventViewChanged}, Enabled: &enabled,
	}).Webhook
}

// finishedDelivery adds a delivered delivery to a webhook.
func (f *roleFixture) finishedDelivery(webhookID uuid.UUID) uuid.UUID {
	id := uuid.New()
	if _, err := f.s.pool.Exec(context.Background(), `
		INSERT INTO deskdb.webhook_deliveries (id, webhook_id, event, order_key, seq, body, status, attempts, finished_at)
		VALUES ($1, $2, 'view.changed', $3, 1, '{}', 'delivered', 1, now())`, id, webhookID, uuid.New()); err != nil {
		f.s.t.Fatal(err)
	}
	return id
}

// The webhook endpoints join the role matrix of roles_test.go.
func init() {
	roleCases = append(roleCases, webhookRoleCases...)
}

var webhookRoleCases = []roleCase{
	{"listWebhooks", authz.ActionWebhooksManage, send(http.MethodGet,
		func(f *roleFixture) string { return url("bases", f.base.ID.String(), "webhooks") }, nil)},
	{"createWebhook", authz.ActionWebhooksManage, func(f *roleFixture, c *client) response {
		off := false
		f.clearWebhooks()
		return c.send(http.MethodPost, url("bases", f.base.ID.String(), "webhooks"), api.WebhookCreate{
			Name: f.name("Hook"), URL: sinkURL(), Events: []string{webhooks.EventRecordCreated}, Enabled: &off,
		})
	}},
	{"getWebhook", authz.ActionWebhooksManage, func(f *roleFixture, c *client) response {
		return c.send(http.MethodGet, url("webhooks", f.webhook(false).ID.String()), nil)
	}},
	{"updateWebhook", authz.ActionWebhooksManage, func(f *roleFixture, c *client) response {
		name := f.name("Renamed")
		return c.send(http.MethodPatch, url("webhooks", f.webhook(false).ID.String()), api.WebhookUpdate{Name: &name})
	}},
	{"deleteWebhook", authz.ActionWebhooksManage, func(f *roleFixture, c *client) response {
		return c.send(http.MethodDelete, url("webhooks", f.webhook(false).ID.String()), nil)
	}},
	{"rotateWebhookSecret", authz.ActionWebhooksManage, func(f *roleFixture, c *client) response {
		return c.send(http.MethodPost, url("webhooks", f.webhook(false).ID.String(), "rotate-secret"), nil)
	}},
	{"listWebhookDeliveries", authz.ActionWebhooksManage, func(f *roleFixture, c *client) response {
		return c.send(http.MethodGet, url("webhooks", f.webhook(false).ID.String(), "deliveries"), nil)
	}},
	{"getWebhookDelivery", authz.ActionWebhooksManage, func(f *roleFixture, c *client) response {
		w := f.webhook(false)
		return c.send(http.MethodGet, url("webhooks", w.ID.String(), "deliveries", f.finishedDelivery(w.ID).String()), nil)
	}},
	{"redeliverWebhookDelivery", authz.ActionWebhooksManage, func(f *roleFixture, c *client) response {
		w := f.webhook(true)
		return c.send(http.MethodPost, url("webhooks", w.ID.String(), "deliveries", f.finishedDelivery(w.ID).String(), "redeliver"), nil)
	}},
}
