package realtime

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/bases"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/testutil"
	"github.com/Delogon/deskdb/internal/views"
)

func names(m api.RealtimeMessage) []string {
	out := make([]string, 0, len(m.Users))
	for _, u := range m.Users {
		out = append(out, u.Name)
	}
	return out
}

// subscribeTo subscribes a client to a resource and waits for the confirmation.
func subscribeTo(c *client, resource string, id uuid.UUID) {
	c.t.Helper()
	c.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: resource, ID: id.String()})
	m := c.expect(isKind(api.MsgSubscribed), "a confirmation of the subscription")
	if m.Resource != resource || m.ID != id.String() {
		c.t.Fatalf("the confirmation names %s %s, want %s %s", m.Resource, m.ID, resource, id)
	}
}

// write sends one raw frame, as a client that ignores the protocol would.
func (c *client) write(typ websocket.MessageType, data []byte) error {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), soon)
	defer cancel()
	return c.ws.Write(ctx, typ, data)
}

// wantClose fails unless the server ended the connection with code and, when
// reason is not empty, exactly that reason.
func wantClose(t *testing.T, c *client, code websocket.StatusCode, reason string) {
	t.Helper()
	gotCode, gotReason := c.closed()
	if gotCode != code || (reason != "" && gotReason != reason) {
		t.Fatalf("the connection ended with %d %q, want %d %q", gotCode, gotReason, code, reason)
	}
}

// ------------------------------------------------------------ the ticket

func TestConnectionNeedsATicket(t *testing.T) {
	f := newFixture(t)

	// Anything else as the first message is refused.
	c := f.connect("")
	c.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: api.ResourceTable, ID: f.table.ID.String()})
	wantClose(t, c, websocket.StatusPolicyViolation, "The first message must be the ticket.")

	// A ticket message with a token that is no ticket is refused as such.
	c = f.dialWith("sess_not-a-ticket", "")
	wantClose(t, c, websocket.StatusPolicyViolation, "The ticket is not valid. Request a new one.")

	// Nor does a ticket of a session that has ended in the meantime.
	ended := f.actor(f.owner)
	if _, err := f.pool.Exec(context.Background(), `UPDATE deskdb.sessions SET revoked_at = now() WHERE id = $1`, ended.SessionID); err != nil {
		t.Fatal(err)
	}
	c = f.dialWith(f.s.ticketFor(t, ended), "")
	wantClose(t, c, websocket.StatusPolicyViolation, "The session has ended.")

	// A ticket opens exactly one connection.
	ticket := f.s.ticketFor(t, f.actor(f.owner))
	c = f.dialWith(ticket, "")
	if m := c.expect(isKind(api.MsgReady), "ready"); m.Protocol != api.RealtimeProtocol {
		t.Fatalf("ready names protocol %d, want %d", m.Protocol, api.RealtimeProtocol)
	}
	c = f.dialWith(ticket, "")
	if code, reason := c.closed(); code != websocket.StatusPolicyViolation || !strings.Contains(reason, "ticket") {
		t.Fatalf("a used ticket ended with %d %q, want a refusal that names the ticket", code, reason)
	}
}

func TestConnectionWithoutTicketTimesOut(t *testing.T) {
	f := newFixture(t)
	f.s.authTimeout = 300 * time.Millisecond

	start := time.Now()
	f.connect(testutil.PublicOrigin).closed()
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("a silent connection stayed open for %v", elapsed)
	}
}

// --------------------------------------------------------- subscriptions

func TestSubscribeChecksMembership(t *testing.T) {
	f := newFixture(t)
	outsider := testutil.NewUser(t, f.pool, "outsider@example.org", "Mallory")
	c := f.dial(outsider, testutil.PublicOrigin)
	c.expect(isKind(api.MsgReady), "ready")

	// A table, its base and its workspace all look the same to an outsider:
	// as if they did not exist.
	for _, r := range []struct {
		resource string
		id       uuid.UUID
	}{
		{api.ResourceTable, f.table.ID},
		{api.ResourceBase, f.base.ID},
		{api.ResourceWorkspace, f.owner.WorkspaceID},
		{api.ResourceTable, uuid.New()},
	} {
		c.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: r.resource, ID: r.id.String()})
		m := c.expect(isKind(api.MsgError), "a refusal")
		if m.Code != api.CodeNotFound || m.Resource != r.resource || m.ID != r.id.String() {
			t.Fatalf("refused with %s %q about %s %s, want notFound about %s %s",
				m.Code, m.Message, m.Resource, m.ID, r.resource, r.id)
		}
	}

	// A malformed request is refused as such, and the connection stays up.
	for _, req := range []api.RealtimeRequest{
		{Type: api.MsgSubscribe, Resource: api.ResourceTable, ID: "not-an-id"},
		{Type: api.MsgSubscribe, Resource: "galaxy", ID: f.table.ID.String()},
		{Type: api.MsgSubscribe},
	} {
		c.send(req)
		if m := c.expect(isKind(api.MsgError), "a refusal"); m.Code != api.CodeInvalid {
			t.Fatalf("%+v was refused as %s, want %s", req, m.Code, api.CodeInvalid)
		}
	}
	// So is a kind of message this server does not know.
	c.send(api.RealtimeRequest{Type: "dance"})
	if m := c.expect(isKind(api.MsgError), "a refusal"); m.Code != api.CodeUnknown {
		t.Fatalf("an unknown message was refused as %s, want %s", m.Code, api.CodeUnknown)
	}

	// A client without an Origin header is not a browser and may connect.
	bare := f.dial(f.owner, "")
	bare.expect(isKind(api.MsgReady), "ready")
}

func TestOutsiderHearsNothing(t *testing.T) {
	f := newFixture(t)
	origin := testutil.PublicOrigin
	owner := f.dial(f.owner, origin)
	subscribeTo(owner, api.ResourceTable, f.table.ID)

	// The outsider knows the table's id and is refused, so a change to the
	// table is not something it can learn about.
	spy := f.dial(testutil.NewUser(t, f.pool, "outsider@example.org", "Mallory"), origin)
	spy.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: api.ResourceTable, ID: f.table.ID.String()})
	spy.expect(isKind(api.MsgError), "a refusal")

	f.addRecord(f.actor(f.owner), "Secret")
	owner.expect(isEvent(outbox.EventRecordsChanged, api.ResourceTable, f.table.ID), "the change to the table")
	anything := func(api.RealtimeMessage) bool { return true }
	spy.expectNone(anything, "message", 300*time.Millisecond)
}

func TestEventsReachSubscribers(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	actor := f.actor(f.owner)
	table, base, workspace := f.table.ID, f.base.ID, f.owner.WorkspaceID

	c := f.dial(f.owner, testutil.PublicOrigin)
	c.expect(isKind(api.MsgReady), "ready")
	// Subscribing to a table twice changes nothing.
	subscribeTo(c, api.ResourceTable, table)
	subscribeTo(c, api.ResourceTable, table)
	subscribeTo(c, api.ResourceBase, base)
	subscribeTo(c, api.ResourceWorkspace, workspace)

	// records.changed names the records that were stored.
	record := f.addRecord(actor, "Write tests")
	m := c.expect(isEvent(outbox.EventRecordsChanged, api.ResourceTable, table), "records.changed")
	var changed outbox.RecordsChanged
	if err := json.Unmarshal(m.Payload, &changed); err != nil {
		t.Fatalf("payload is not a records change: %s", m.Payload)
	}
	if changed.TableID != table || changed.Kind != "upsert" || !slices.Equal(changed.IDs, []uuid.UUID{record.ID}) {
		t.Fatalf("payload says %+v, want an upsert of %s in %s", changed, record.ID, table)
	}

	// A base listener receives only the invalidated table, without record IDs.
	m = c.expect(isEvent(outbox.EventTableDataChanged, api.ResourceBase, base), "table.data.changed")
	var invalidation map[string]uuid.UUID
	if err := json.Unmarshal(m.Payload, &invalidation); err != nil || len(invalidation) != 1 || invalidation["tableId"] != table {
		t.Fatalf("base invalidation payload is %s, want only tableId %s", m.Payload, table)
	}

	// schema.changed: a field was added, and later renamed.
	if _, err := f.tables.AddField(ctx, actor, table, tables.NewField{Name: "Priority", Type: fieldtypes.Number}); err != nil {
		t.Fatal(err)
	}
	c.expect(isEvent(outbox.EventSchemaChanged, api.ResourceTable, table), "schema.changed")
	c.expect(isEvent(outbox.EventTableDataChanged, api.ResourceBase, base), "schema invalidated linked values")

	// views.changed: a view was added.
	if _, err := f.views.Create(ctx, actor, table, views.CreateOptions{Name: "By status"}); err != nil {
		t.Fatal(err)
	}
	c.expect(isEvent(outbox.EventViewsChanged, api.ResourceTable, table), "views.changed")

	// base.changed: a table was renamed.
	if _, err := f.tables.Rename(ctx, actor, table, "Tasks"); err != nil {
		t.Fatal(err)
	}
	c.expect(isEvent(outbox.EventBaseChanged, api.ResourceBase, base), "base.changed")

	// workspace.changed: the base itself changed.
	name := "Work"
	if _, err := f.bases.Update(ctx, actor, base, bases.Changes{Name: &name}); err != nil {
		t.Fatal(err)
	}
	c.expect(isEvent(outbox.EventWorkspaceChanged, api.ResourceWorkspace, workspace), "workspace.changed")

	// Each event went once, to the subscription it belongs to. Someone who
	// follows only the workspace hears about the workspace and nothing else.
	workspaceOnly := f.dial(f.owner, testutil.PublicOrigin)
	workspaceOnly.expect(isKind(api.MsgReady), "ready")
	subscribeTo(workspaceOnly, api.ResourceWorkspace, workspace)
	f.addRecord(actor, "Once more")
	if _, err := f.tables.Rename(ctx, actor, table, "Tasks!"); err != nil {
		t.Fatal(err)
	}
	name = "Work, too"
	if _, err := f.bases.Update(ctx, actor, base, bases.Changes{Name: &name}); err != nil {
		t.Fatal(err)
	}
	workspaceOnly.expect(isEvent(outbox.EventWorkspaceChanged, api.ResourceWorkspace, workspace), "workspace.changed")

	event := func(name string) func(api.RealtimeMessage) bool {
		return func(m api.RealtimeMessage) bool { return m.Type == api.MsgEvent && m.Name == name }
	}
	// c has all three subscriptions, so it sees the second round as well.
	c.expect(event(outbox.EventRecordsChanged), "records.changed")
	c.expect(event(outbox.EventBaseChanged), "base.changed")
	for _, name := range []string{outbox.EventRecordsChanged, outbox.EventBaseChanged} {
		workspaceOnly.expectNone(event(name), name, 300*time.Millisecond)
	}

	// Backing out of a table ends its events, and of nothing else.
	c.send(api.RealtimeRequest{Type: api.MsgUnsubscribe, Resource: api.ResourceTable, ID: table.String()})
	c.expect(isKind(api.MsgUnsubscribed), "the confirmation of the unsubscribe")
	f.addRecord(actor, "Unheard")
	c.expectNone(event(outbox.EventRecordsChanged), "records.changed after unsubscribing", 300*time.Millisecond)
	if _, err := f.tables.Rename(ctx, actor, table, "Still followed"); err != nil {
		t.Fatalf("rename table: %v", err)
	}
	c.expect(event(outbox.EventBaseChanged), "base.changed after unsubscribing from the table")
}

// --------------------------------------------------------------- presence

func TestPresenceShowsWhoIsViewing(t *testing.T) {
	f := newFixture(t)
	origin := testutil.PublicOrigin
	table := f.table.ID

	ada := f.dial(f.owner, origin)
	subscribeTo(ada, api.ResourceTable, table)
	if got := names(ada.expect(isKind(api.MsgPresence), "presence")); !slices.Equal(got, []string{"Ada"}) {
		t.Fatalf("viewing: %v, want [Ada]", got)
	}

	// A second person arrives, and both learn it.
	grace := f.dial(f.member("Grace"), origin)
	grace.expect(isKind(api.MsgReady), "ready")
	subscribeTo(grace, api.ResourceTable, table)
	for _, c := range []*client{ada, grace} {
		if got := names(c.expect(isKind(api.MsgPresence), "presence")); !slices.Equal(got, []string{"Ada", "Grace"}) {
			t.Fatalf("viewing: %v, want [Ada Grace]", got)
		}
	}

	// A second window of the same person is not a second person.
	second := f.dial(f.owner, origin)
	subscribeTo(second, api.ResourceTable, table)
	for _, c := range []*client{ada, grace} {
		if got := names(c.expect(isKind(api.MsgPresence), "presence")); !slices.Equal(got, []string{"Ada", "Grace"}) {
			t.Fatalf("viewing with a second window: %v, want [Ada Grace]", got)
		}
	}

	// Leaving the table takes the person out of the list.
	grace.send(api.RealtimeRequest{Type: api.MsgUnsubscribe, Resource: api.ResourceTable, ID: table.String()})
	grace.expect(isKind(api.MsgUnsubscribed), "the confirmation of the unsubscribe")
	if got := names(ada.expect(isKind(api.MsgPresence), "presence")); !slices.Equal(got, []string{"Ada"}) {
		t.Fatalf("viewing after Grace left: %v, want [Ada]", got)
	}
}

func TestSignOutEndsTheConnection(t *testing.T) {
	f := newFixture(t)
	actor := f.actor(f.owner)
	c := f.dialWith(f.s.ticketFor(t, actor), testutil.PublicOrigin)
	subscribeTo(c, api.ResourceTable, f.table.ID)

	if _, err := f.pool.Exec(context.Background(), `UPDATE deskdb.sessions SET revoked_at = now() WHERE id = $1`, actor.SessionID); err != nil {
		t.Fatal(err)
	}
	wantClose(t, c, websocket.StatusPolicyViolation, "The session has ended.")

	// The hub forgot the connection: whoever comes next does not see it.
	next := f.dial(f.member("Grace"), testutil.PublicOrigin)
	subscribeTo(next, api.ResourceTable, f.table.ID)
	if got := names(next.expect(isKind(api.MsgPresence), "presence")); !slices.Equal(got, []string{"Grace"}) {
		t.Fatalf("viewing: %v, want [Grace]", got)
	}
}

func TestRevokedMembershipEndsTheConnection(t *testing.T) {
	f := newFixture(t)
	grace := f.member("Grace")
	c := f.dial(grace, testutil.PublicOrigin)
	subscribeTo(c, api.ResourceTable, f.table.ID)

	if _, err := f.pool.Exec(context.Background(), `DELETE FROM deskdb.memberships WHERE user_id = $1`, grace.ID); err != nil {
		t.Fatal(err)
	}
	wantClose(t, c, websocket.StatusPolicyViolation, "Access was revoked.")

	// Back in the workspace, the same client is welcome again.
	testutil.AddMembership(t, f.pool, f.owner.WorkspaceID, grace.ID, "viewer")
	again := f.dial(grace, testutil.PublicOrigin)
	subscribeTo(again, api.ResourceTable, f.table.ID)
}

// ---------------------------------------------------------------- limits

func TestClientMessagesHaveLimits(t *testing.T) {
	f := newFixture(t)
	origin := testutil.PublicOrigin

	// A frame that is not text.
	c := f.dial(f.owner, origin)
	c.expect(isKind(api.MsgReady), "ready")
	if err := c.write(websocket.MessageBinary, []byte("x")); err != nil {
		t.Fatal(err)
	}
	wantClose(t, c, websocket.StatusUnsupportedData, "Messages must be text.")

	// Text that is not JSON.
	c = f.dial(f.owner, origin)
	c.expect(isKind(api.MsgReady), "ready")
	if err := c.write(websocket.MessageText, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	wantClose(t, c, websocket.StatusProtocolError, "Messages must be JSON objects.")

	// A message over the size limit.
	c = f.dial(f.owner, origin)
	c.expect(isKind(api.MsgReady), "ready")
	if err := c.write(websocket.MessageText, bytes.Repeat([]byte(" "), maxMessageBytes+1)); err != nil {
		t.Fatal(err)
	}
	wantClose(t, c, websocket.StatusMessageTooBig, "")

	// More messages per second than allowed.
	c = f.dial(f.owner, origin)
	c.expect(isKind(api.MsgReady), "ready")
	for range messageBurst + 10 {
		if err := c.write(websocket.MessageText, []byte(`{"type":"x"}`)); err != nil {
			break
		}
	}
	wantClose(t, c, websocket.StatusPolicyViolation, "Too many messages.")
}

func TestConnectionsPerSessionAreLimited(t *testing.T) {
	f := newFixture(t)
	actor := f.actor(f.owner)
	for range maxPerSession {
		f.dialWith(f.s.ticketFor(t, actor), testutil.PublicOrigin).expect(isKind(api.MsgReady), "ready")
	}
	extra := f.dialWith(f.s.ticketFor(t, actor), testutil.PublicOrigin)
	wantClose(t, extra, websocket.StatusPolicyViolation, errSessionLimit.Error()+".")
}

func TestShutdownTellsClientsWhy(t *testing.T) {
	f := newFixture(t)
	c := f.dial(f.owner, testutil.PublicOrigin)
	c.expect(isKind(api.MsgReady), "ready")

	f.s.Close()
	wantClose(t, c, websocket.StatusGoingAway, "The server is shutting down.")

	// A client that reconnects at once is asked to wait.
	resp, body := f.handshake(testutil.PublicOrigin)
	wantStatus(t, resp, body, http.StatusServiceUnavailable)
}

func TestPingsKeepTheConnectionQuietly(t *testing.T) {
	f := newFixture(t)
	f.s.pingEvery = 50 * time.Millisecond
	c := f.dial(f.owner, testutil.PublicOrigin)
	c.expect(isKind(api.MsgReady), "ready")

	// The pings are answered by the library, so nothing reaches the client.
	anything := func(api.RealtimeMessage) bool { return true }
	c.expectNone(anything, "message", 500*time.Millisecond)

	// and the connection is as good as before.
	subscribeTo(c, api.ResourceTable, f.table.ID)
}
