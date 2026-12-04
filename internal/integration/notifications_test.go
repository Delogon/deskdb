package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/notifications"
)

// notifyFixture is a workspace with a table and a record, its owner Ada and
// an editor Grace who receives the notifications.
type notifyFixture struct {
	s      *server
	ada    *client
	grace  *client
	ws     api.WorkspaceInfo
	base   api.Base
	table  api.Table
	record api.Record
	adaID  uuid.UUID
	userID uuid.UUID // Grace
}

func newNotifyFixture(t *testing.T) *notifyFixture {
	s := start(t)
	ada, ws := s.admin()
	f := &notifyFixture{s: s, ada: ada, ws: ws}
	f.base = createBase(ada, ws.ID, "Projects")
	f.table = createTable(ada, f.base.ID, "Tasks")
	f.record = addRecords(ada, f.table, "Launch")[0]
	f.grace = s.member(ws.ID, "grace@example.org", "Grace", authz.RoleEditor)
	f.adaID = userID(s, adminEmail)
	f.userID = userID(s, "grace@example.org")
	return f
}

// mention is a mention of Grace by Ada on the record.
func (f *notifyFixture) mention(excerpt string) notifications.Notification {
	return notifications.Notification{
		Recipient: f.userID, Kind: notifications.KindMention, Actor: f.adaID,
		Target: notifications.Target{WorkspaceID: f.ws.ID, TableID: f.table.ID, RecordID: f.record.ID},
		Title:  "Launch", Excerpt: excerpt,
	}
}

// notify sends a notification the way another module does: inside a
// transaction.
func (f *notifyFixture) notify(n notifications.Notification) uuid.UUID {
	f.s.t.Helper()
	var id uuid.UUID
	err := pgx.BeginFunc(context.Background(), f.s.pool, func(tx pgx.Tx) error {
		var err error
		id, err = f.s.app.Notifications.Notify(context.Background(), tx, n)
		return err
	})
	if err != nil {
		f.s.t.Fatalf("notify: %v", err)
	}
	return id
}

func inbox(c *client, query string) api.NotificationsPage {
	c.t.Helper()
	var page api.NotificationsPage
	c.ok(http.MethodGet, url("notifications")+query, nil, &page)
	return page
}

func TestNotificationsReachTheInboxLive(t *testing.T) {
	f := newNotifyFixture(t)

	// Grace follows her own inbox; nobody else's can be followed.
	live := openLive(t, f.s, ticket(t, f.grace).Ticket)
	live.expect(api.MsgReady)
	live.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: api.ResourceUser, ID: f.adaID.String()})
	if got := live.expect(api.MsgError); got.Code != api.CodeNotFound {
		t.Fatalf("following someone else's inbox: %+v", got)
	}
	live.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: api.ResourceUser, ID: f.userID.String()})
	live.expect(api.MsgSubscribed)

	id := f.notify(f.mention("Can you look at this?"))
	if id == uuid.Nil {
		t.Fatal("the mention was not created")
	}
	if got := live.expect(api.MsgEvent); got.Name != "notifications.changed" || got.ID != f.userID.String() {
		t.Fatalf("the event is %+v", got)
	}

	page := inbox(f.grace, "")
	if page.UnreadCount != 1 || len(page.Items) != 1 {
		t.Fatalf("the inbox is %+v", page)
	}
	n := page.Items[0]
	wantLink := "/bases/" + f.base.ID.String() + "/tables/" + f.table.ID.String() + "?record=" + f.record.ID.String()
	if !n.Available || n.Kind != "mention" || n.Title != "Launch" || n.Excerpt != "Can you look at this?" ||
		n.Link != wantLink || n.Actor == nil || n.Actor.Name != adminName || n.Workspace == nil ||
		n.Group != "record:"+f.record.ID.String() || n.Read {
		t.Fatalf("the entry is %+v", n)
	}

	// Ada's inbox is empty, and Grace's entry is not hers to mark.
	if page := inbox(f.ada, ""); len(page.Items) != 0 || page.UnreadCount != 0 {
		t.Fatalf("Ada's inbox is %+v", page)
	}
	f.ada.send(http.MethodPatch, url("notifications", id.String()), map[string]bool{"read": true}).
		wantStatus(http.StatusNotFound)

	// Reading it is announced too, so other tabs update their count.
	f.grace.send(http.MethodPatch, url("notifications", id.String()), map[string]bool{"read": true}).
		wantStatus(http.StatusNoContent)
	live.expect(api.MsgEvent)
	var unread api.NotificationUnread
	f.grace.ok(http.MethodGet, url("notifications", "unread-count"), nil, &unread)
	if unread.UnreadCount != 0 {
		t.Fatalf("unread after reading: %d", unread.UnreadCount)
	}
	if page := inbox(f.grace, "?unread=true"); len(page.Items) != 0 {
		t.Fatalf("unread entries: %+v", page.Items)
	}
	f.grace.send(http.MethodPatch, url("notifications", id.String()), map[string]bool{"read": false}).
		wantStatus(http.StatusNoContent)
	f.notify(f.mention("And this one"))
	var all api.NotificationsReadAll
	f.grace.ok(http.MethodPost, url("notifications", "read-all"), nil, &all)
	if all.Updated != 2 {
		t.Fatalf("read-all marked %d", all.Updated)
	}

	// Pages continue where the last one ended.
	f.notify(f.mention("Third"))
	first := inbox(f.grace, "?limit=2")
	if len(first.Items) != 2 || first.NextCursor == "" || first.Items[0].Excerpt != "Third" {
		t.Fatalf("the first page is %+v", first)
	}
	rest := inbox(f.grace, "?limit=2&cursor="+first.NextCursor)
	if len(rest.Items) != 1 || rest.NextCursor != "" || rest.Items[0].Excerpt != "Can you look at this?" {
		t.Fatalf("the second page is %+v", rest)
	}

	// A token cannot read the inbox, and nobody can without signing in.
	f.s.browser().send(http.MethodGet, url("notifications"), nil).wantStatus(http.StatusUnauthorized)
}

func TestNotificationsGoOnlyToWhoMaySeeThem(t *testing.T) {
	f := newNotifyFixture(t)
	stranger := f.s.stranger("eve@example.org", "Eve")

	// Nobody is told about their own action.
	self := f.mention("me")
	self.Recipient = f.adaID
	if id := f.notify(self); id != uuid.Nil {
		t.Fatal("Ada was notified of her own mention")
	}
	// Someone outside the workspace is told nothing.
	outside := f.mention("psst")
	outside.Recipient = userID(f.s, "eve@example.org")
	if id := f.notify(outside); id != uuid.Nil {
		t.Fatal("a stranger was notified about a workspace they cannot see")
	}
	if page := inbox(stranger, ""); len(page.Items) != 0 {
		t.Fatalf("the stranger's inbox is %+v", page)
	}

	// A target in another workspace is a programming error.
	other := f.mention("x")
	other.Target.WorkspaceID = uuid.New()
	err := pgx.BeginFunc(context.Background(), f.s.pool, func(tx pgx.Tx) error {
		_, err := f.s.app.Notifications.Notify(context.Background(), tx, other)
		return err
	})
	if err == nil {
		t.Fatal("a table was placed in a workspace it is not in")
	}

	// Losing access hides the content of what was already received.
	f.notify(f.mention("secret plans"))
	trashed := createTable(f.ada, f.base.ID, "Doomed")
	doomed := f.mention("in a table that goes")
	doomed.Target.TableID, doomed.Target.RecordID = trashed.ID, uuid.Nil
	f.notify(doomed)
	f.ada.send(http.MethodDelete, url("tables", trashed.ID.String()), nil).wantStatus(http.StatusNoContent)

	page := inbox(f.grace, "")
	if len(page.Items) != 2 || page.Items[0].Available || !page.Items[1].Available {
		t.Fatalf("after the table went: %+v", page.Items)
	}
	if gone := page.Items[0]; gone.Title != "" || gone.Excerpt != "" || gone.Link != "" || gone.Target != nil {
		t.Fatalf("an entry about a trashed table shows %+v", gone)
	}

	if _, err := f.s.pool.Exec(context.Background(),
		`DELETE FROM deskdb.memberships WHERE workspace_id = $1 AND user_id = $2`, f.ws.ID, f.userID); err != nil {
		t.Fatal(err)
	}
	page = inbox(f.grace, "")
	if len(page.Items) != 2 || page.UnreadCount != 2 {
		t.Fatalf("after leaving: %+v", page)
	}
	raw, _ := json.Marshal(page)
	for _, secret := range []string{"secret plans", "Launch", "Projects", "Home", adminName, f.record.ID.String(), f.ws.ID.String()} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("the inbox of a former member reveals %q: %s", secret, raw)
		}
	}
	for _, n := range page.Items {
		if n.Available || n.Workspace != nil || n.Actor != nil {
			t.Fatalf("an entry of a former member shows %+v", n)
		}
	}
}

func TestNotificationPreferences(t *testing.T) {
	f := newNotifyFixture(t)

	var prefs api.NotificationPreferences
	f.grace.ok(http.MethodGet, url("notifications", "preferences"), nil, &prefs)
	if len(prefs.Preferences) != len(notifications.Kinds) || prefs.Preferences[0].Kind != "mention" ||
		prefs.Preferences[0].Channel != "email" || prefs.Preferences[0].Default != "email" {
		t.Fatalf("the defaults are %+v", prefs)
	}

	set := func(kind, channel string) {
		t.Helper()
		f.grace.ok(http.MethodPut, url("notifications", "preferences"),
			api.NotificationPreferencesUpdate{Preferences: []api.NotificationPreference{{Kind: kind, Channel: channel}}}, &prefs)
	}
	digests := func() int {
		return f.s.count(`SELECT count(*) FROM deskdb.jobs WHERE kind = 'notifications.digest'`)
	}

	set("mention", "off")
	if prefs.Preferences[0].Channel != "off" || prefs.Preferences[0].Default != "email" {
		t.Fatalf("after turning mentions off: %+v", prefs.Preferences[0])
	}
	if id := f.notify(f.mention("ignored")); id != uuid.Nil {
		t.Fatal("a mention arrived although mentions are off")
	}

	set("mention", "inApp")
	if id := f.notify(f.mention("inbox only")); id == uuid.Nil {
		t.Fatal("an in-app mention was not created")
	}
	if n := digests(); n != 0 {
		t.Fatalf("an in-app mention scheduled %d digests", n)
	}

	set("mention", "email")
	f.notify(f.mention("by mail"))
	if n := digests(); n != 1 {
		t.Fatalf("a mention by e-mail scheduled %d digests, want 1", n)
	}

	f.grace.send(http.MethodPut, url("notifications", "preferences"),
		map[string]any{"preferences": []map[string]string{{"kind": "gossip", "channel": "email"}}}).
		wantStatus(http.StatusUnprocessableEntity)
	f.grace.send(http.MethodPut, url("notifications", "preferences"),
		map[string]any{"preferences": []map[string]string{{"kind": "mention", "channel": "pigeon"}}}).
		wantStatus(http.StatusUnprocessableEntity)
}

// sentMail is a message the mailer was asked to send, as stored in its job.
type sentMail struct {
	To      string `json:"to"`
	Subject string `json:"subject"`
	Text    string `json:"text"`
	HTML    string `json:"html"`
}

// waitForMail waits until n notification messages are queued and returns them.
func waitForMail(t *testing.T, s *server, n int) []sentMail {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		rows, err := s.pool.Query(context.Background(), `
			SELECT payload FROM deskdb.jobs WHERE kind = 'mail.send' AND payload->>'template' = 'notifications'
			ORDER BY created_at`)
		if err != nil {
			t.Fatal(err)
		}
		var out []sentMail
		for rows.Next() {
			var raw []byte
			var m sentMail
			if err := rows.Scan(&raw); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &m); err != nil {
				t.Fatal(err)
			}
			out = append(out, m)
		}
		rows.Close()
		if len(out) >= n {
			return out
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d notification e-mails were queued, want %d", len(out), n)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// waitForDigests waits until no digest job is waiting or running.
func waitForDigests(t *testing.T, s *server) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for s.count(`SELECT count(*) FROM deskdb.jobs WHERE kind = 'notifications.digest' AND state IN ('queued', 'running', 'failed')`) > 0 {
		if time.Now().After(deadline) {
			t.Fatal("the digest did not run")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

var unsubscribeLink = regexp.MustCompile(`/unsubscribe/([A-Za-z0-9_-]{43})`)

func TestNotificationEmailIsBatchedIntoADigest(t *testing.T) {
	f := newNotifyFixture(t)
	f.s.app.Notifications.SetDigestDelay(2 * time.Second)

	// Four mentions close together; one is read before the digest goes out.
	f.notify(f.mention("one"))
	f.notify(f.mention("two"))
	read := f.notify(f.mention("already seen"))
	f.notify(f.mention("three"))
	f.grace.send(http.MethodPatch, url("notifications", read.String()), map[string]bool{"read": true}).
		wantStatus(http.StatusNoContent)
	if n := f.s.count(`SELECT count(*) FROM deskdb.jobs WHERE kind = 'notifications.digest'`); n != 1 {
		t.Fatalf("%d digests were scheduled for one burst, want 1", n)
	}

	mails := waitForMail(t, f.s, 1)
	waitForDigests(t, f.s)
	if len(waitForMail(t, f.s, 1)) != 1 {
		t.Fatal("more than one digest was sent")
	}
	m := mails[0]
	if !strings.Contains(m.To, "grace@example.org") || m.Subject != "3 new notifications" {
		t.Fatalf("the digest is to %q about %q", m.To, m.Subject)
	}
	for _, want := range []string{"one", "two", "three", "Ada mentioned you", "?record=" + f.record.ID.String()} {
		if !strings.Contains(m.Text, want) || !strings.Contains(m.HTML, want) {
			t.Fatalf("the digest does not mention %q:\n%s", want, m.Text)
		}
	}
	if strings.Contains(m.Text, "already seen") {
		t.Fatal("the digest repeats what was already read")
	}
	if n := f.s.count(`SELECT count(*) FROM deskdb.notifications WHERE email_state = 'pending'`); n != 0 {
		t.Fatalf("%d notifications still wait for e-mail", n)
	}

	// A later notification starts the next digest.
	f.s.app.Notifications.SetDigestDelay(0)
	f.notify(f.mention("later"))
	second := waitForMail(t, f.s, 2)[1]
	if !strings.HasPrefix(second.Subject, "Ada mentioned you: Launch") {
		t.Fatalf("a digest of one is about %q", second.Subject)
	}

	// The link in it turns mention e-mail off without signing in.
	match := unsubscribeLink.FindStringSubmatch(second.Text)
	if match == nil {
		t.Fatalf("no unsubscribe link in:\n%s", second.Text)
	}
	anonymous := f.s.browser()
	anonymous.send(http.MethodPost, url("notifications", "unsubscribe"), map[string]string{"token": "nope"}).
		wantStatus(http.StatusNotFound)
	var gone api.NotificationUnsubscribed
	anonymous.ok(http.MethodPost, url("notifications", "unsubscribe"), map[string]string{"token": match[1]}, &gone)
	if len(gone.Kinds) != 1 || gone.Kinds[0] != "mention" {
		t.Fatalf("unsubscribed from %v", gone.Kinds)
	}
	var prefs api.NotificationPreferences
	f.grace.ok(http.MethodGet, url("notifications", "preferences"), nil, &prefs)
	if prefs.Preferences[0].Channel != "inApp" {
		t.Fatalf("after unsubscribing, mentions are %s", prefs.Preferences[0].Channel)
	}
	if id := f.notify(f.mention("quiet")); id == uuid.Nil {
		t.Fatal("unsubscribing from e-mail also emptied the inbox")
	}
	if n := f.s.count(`SELECT count(*) FROM deskdb.notifications WHERE email_state = 'pending'`); n != 0 {
		t.Fatal("a mention is waiting for e-mail after unsubscribing")
	}
	// All of them, from the same link.
	anonymous.ok(http.MethodPost, url("notifications", "unsubscribe"), map[string]any{"token": match[1], "all": true}, &gone)
	f.grace.ok(http.MethodGet, url("notifications", "preferences"), nil, &prefs)
	for _, p := range prefs.Preferences {
		if p.Channel == "email" {
			t.Fatalf("%s still sends e-mail", p.Kind)
		}
	}
}

func TestDigestLeavesOutWhatTheRecipientLostAccessTo(t *testing.T) {
	f := newNotifyFixture(t)
	f.s.app.Notifications.SetDigestDelay(2 * time.Second)

	f.notify(f.mention("secret plans"))
	if _, err := f.s.pool.Exec(context.Background(),
		`DELETE FROM deskdb.memberships WHERE workspace_id = $1 AND user_id = $2`, f.ws.ID, f.userID); err != nil {
		t.Fatal(err)
	}
	waitForDigests(t, f.s)
	if n := f.s.count(`SELECT count(*) FROM deskdb.jobs WHERE kind = 'mail.send'`); n != 0 {
		t.Fatalf("%d e-mails were sent about a workspace the recipient left", n)
	}
	if n := f.s.count(`SELECT count(*) FROM deskdb.jobs WHERE kind = 'notifications.digest' AND state = 'skipped'`); n != 1 {
		t.Fatal("the empty digest was not recorded as skipped")
	}
	if n := f.s.count(`SELECT count(*) FROM deskdb.notifications WHERE email_state = 'dropped'`); n != 1 {
		t.Fatal("the notification was not dropped from e-mail")
	}
}

func TestInboxHidesTwoFactorWorkspacesFromOneFactorSessions(t *testing.T) {
	f := newNotifyFixture(t)
	f.notify(f.mention("Salary talk at noon"))
	enrolTOTP(f.s, f.ada)
	f.ada.ok(http.MethodPut, url("workspaces", f.ws.ID.String(), "security"), api.WorkspaceSecurity{RequireTwoFactor: true}, nil)

	page := inbox(f.grace, "")
	if len(page.Items) != 1 || page.Items[0].Available || page.Items[0].Title != "" || page.Items[0].Excerpt != "" ||
		page.Items[0].Link != "" || page.Items[0].Workspace != nil || page.TwoFactorHidden != 1 {
		t.Fatalf("a one-factor session reads %+v", page)
	}

	// With a second factor the same entry is readable.
	secret, _ := enrolTOTP(f.s, f.grace)
	c, _ := passwordSignIn(f.s, "grace@example.org")
	c.ok(http.MethodPost, apiPrefix+"/auth/sign-in/second-factor",
		api.SecondFactorInput{Code: freshCode(f.s, "grace@example.org", secret)}, nil)
	page = inbox(c, "")
	if len(page.Items) != 1 || !page.Items[0].Available || page.Items[0].Excerpt != "Salary talk at noon" || page.TwoFactorHidden != 0 {
		t.Fatalf("a two-factor session reads %+v", page)
	}
}
