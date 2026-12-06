package realtime

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/testutil"
)

type tokenAccess string

const (
	accessRead  tokenAccess = "read"
	accessWrite tokenAccess = "write"
)

// tokenActor stores an API token for the user with one scope and returns the
// actor and grant a request with it would carry.
func (f *fixture) tokenActor(u testutil.User, workspaceID uuid.UUID, access tokenAccess) (auth.Actor, *authz.Grant) {
	f.t.Helper()
	hash := make([]byte, 32)
	if _, err := rand.Read(hash); err != nil {
		f.t.Fatal(err)
	}
	id := uuid.New()
	caps := []authz.Capability{authz.CapRead}
	capNames := []string{"read"}
	if access == accessWrite {
		caps = append(caps, authz.CapRecords, authz.CapSchema, authz.CapDelete)
		capNames = append(capNames, "records", "schema", "delete")
	}
	grants := mustJSON(f.t, []map[string]any{{"workspaceId": workspaceID, "capabilities": capNames}})
	if _, err := f.pool.Exec(context.Background(), `
		INSERT INTO deskdb.api_tokens (id, user_id, name, grants, hash, expires_at)
		VALUES ($1, $2, 'script', $3, $4, now() + interval '1 day')`,
		id, u.ID, grants, hash); err != nil {
		f.t.Fatalf("create token: %v", err)
	}
	return auth.Actor{UserID: u.ID, TokenID: id, Email: u.Email, Name: u.Name},
		&authz.Grant{Entries: map[uuid.UUID]*authz.Entry{workspaceID: {WorkspaceID: workspaceID, Capabilities: capSet(caps)}}}
}

// dialToken opens a connection as a script would: with a token's ticket and
// no Origin header.
func (f *fixture) dialToken(actor auth.Actor, grant *authz.Grant) *client {
	f.t.Helper()
	ticket, err := f.s.tickets.issue(actor, grant, f.s.ticketTTL, time.Now())
	if err != nil {
		f.t.Fatal(err)
	}
	c := f.dialWith(ticket, "")
	c.expect(isKind(api.MsgReady), "ready")
	return c
}

// follow subscribes a token's connection to a table and returns the fields
// the subscription delivers.
func follow(c *client, tableID uuid.UUID, fields ...string) []string {
	c.t.Helper()
	c.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: api.ResourceTable, ID: tableID.String(), Fields: fields})
	m := c.expect(func(m api.RealtimeMessage) bool { return m.Type == api.MsgSubscribed || m.Type == api.MsgError }, "subscribed")
	if m.Type != api.MsgSubscribed {
		c.t.Fatalf("subscribing failed: %s %s", m.Code, m.Message)
	}
	return m.Fields
}

func recordsOf(t *testing.T, m api.RealtimeMessage) api.RealtimeRecordsChanged {
	t.Helper()
	var p api.RealtimeRecordsChanged
	if err := json.Unmarshal(m.Payload, &p); err != nil {
		t.Fatalf("payload is not a records change: %s", m.Payload)
	}
	return p
}

func TestTokenFeedSendsValuesOfTheChosenFields(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner := f.actor(f.owner)
	priority, err := f.tables.AddField(ctx, owner, f.table.ID, tables.NewField{Name: "Priority", Type: fieldtypes.Number})
	if err != nil {
		t.Fatal(err)
	}
	primary := f.primaryField()

	actor, grant := f.tokenActor(f.owner, f.owner.WorkspaceID, accessRead)
	all := f.dialToken(actor, grant)
	if got := follow(all, f.table.ID); !slices.Contains(got, primary) || !slices.Contains(got, priority.ID.String()) {
		t.Fatalf("a subscription without a selection delivers %v", got)
	}
	some := f.dialToken(actor, grant)
	if got := follow(some, f.table.ID, primary); !slices.Equal(got, []string{primary}) {
		t.Fatalf("a subscription to the primary field delivers %v", got)
	}

	stored, err := f.records.Create(ctx, owner, f.table.ID, []api.RecordInput{{Values: map[string]any{primary: "Ship it", priority.ID.String(): 3}}})
	if err != nil {
		t.Fatal(err)
	}
	id := stored[0].ID

	m := all.expect(isEvent(outbox.EventRecordsChanged, api.ResourceTable, f.table.ID), "records.changed")
	p := recordsOf(t, m)
	if m.Seq != 1 || p.Change != outbox.ChangeCreate || !slices.Equal(p.IDs, []string{id.String()}) || len(p.Records) != 1 {
		t.Fatalf("event %d: %+v", m.Seq, p)
	}
	if v := p.Records[0].Values; v[primary] != "Ship it" || v[priority.ID.String()] == nil {
		t.Fatalf("values %v, want the name and the priority", v)
	}

	m = some.expect(isEvent(outbox.EventRecordsChanged, api.ResourceTable, f.table.ID), "records.changed")
	p = recordsOf(t, m)
	if m.Seq != 1 || len(p.Records) != 1 || len(p.Records[0].Values) != 1 || p.Records[0].Values[primary] != "Ship it" {
		t.Fatalf("a subscription to the name got %d %+v", m.Seq, p)
	}

	// Events are numbered per subscription, and a delete carries ids only.
	if _, err := f.records.Update(ctx, owner, f.table.ID, []api.RecordPatch{{ID: id, Values: map[string]any{primary: "Shipped"}}}); err != nil {
		t.Fatal(err)
	}
	m = some.expect(isEvent(outbox.EventRecordsChanged, api.ResourceTable, f.table.ID), "records.changed")
	if p = recordsOf(t, m); m.Seq != 2 || p.Change != outbox.ChangeUpdate || p.Records[0].Values[primary] != "Shipped" {
		t.Fatalf("the update arrived as %d %+v", m.Seq, p)
	}
	if _, err := f.records.Delete(ctx, owner, f.table.ID, []uuid.UUID{id}); err != nil {
		t.Fatal(err)
	}
	m = some.expect(isEvent(outbox.EventRecordsChanged, api.ResourceTable, f.table.ID), "records.changed")
	if p = recordsOf(t, m); m.Seq != 3 || p.Change != outbox.ChangeDelete || len(p.Records) != 0 || !slices.Equal(p.IDs, []string{id.String()}) {
		t.Fatalf("the delete arrived as %d %+v", m.Seq, p)
	}

	// A new field reaches the subscription that asked for every field, and
	// not the one that chose.
	added, err := f.tables.AddField(ctx, owner, f.table.ID, tables.NewField{Name: "Remarks", Type: fieldtypes.Text})
	if err != nil {
		t.Fatal(err)
	}
	if got := all.expect(isKind(api.MsgSubscribed), "the new field list").Fields; !slices.Contains(got, added.ID.String()) {
		t.Fatalf("after adding a field the subscription delivers %v", got)
	}
	all.expect(isEvent(outbox.EventSchemaChanged, api.ResourceTable, f.table.ID), "schema.changed")
	some.expect(isEvent(outbox.EventSchemaChanged, api.ResourceTable, f.table.ID), "schema.changed")
	some.expectNone(isKind(api.MsgSubscribed), "a new field list", 200*time.Millisecond)

	// Nobody sees a script in presence.
	browser := f.dial(f.owner, testutil.PublicOrigin)
	subscribeTo(browser, api.ResourceTable, f.table.ID)
	if got := names(browser.expect(isKind(api.MsgPresence), "presence")); !slices.Equal(got, []string{"Ada"}) {
		t.Fatalf("viewing: %v, want the browser alone", got)
	}
	all.expectNone(isKind(api.MsgPresence), "presence", 200*time.Millisecond)
}

func TestTokenFeedFollowsTablesInScopeOnly(t *testing.T) {
	f := newFixture(t)
	actor, grant := f.tokenActor(f.owner, f.owner.WorkspaceID, accessRead)
	c := f.dialToken(actor, grant)

	for _, req := range []api.RealtimeRequest{
		{Resource: api.ResourceBase, ID: f.base.ID.String()},
		{Resource: api.ResourceWorkspace, ID: f.owner.WorkspaceID.String()},
		{Resource: api.ResourceUser, ID: f.owner.ID.String()},
	} {
		req.Type = api.MsgSubscribe
		c.send(req)
		if m := c.expect(isKind(api.MsgError), "a refusal"); m.Code != api.CodeInvalid {
			t.Fatalf("subscribing to a %s: %s %s", req.Resource, m.Code, m.Message)
		}
	}

	// A field that the table does not have.
	c.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: api.ResourceTable, ID: f.table.ID.String(), Fields: []string{uuid.NewString()}})
	if m := c.expect(isKind(api.MsgError), "a refusal"); m.Code != api.CodeInvalid {
		t.Fatalf("an unknown field: %s %s", m.Code, m.Message)
	}

	// A token for another workspace does not see this table, even though its
	// owner is a member.
	other := testutil.NewUser(t, f.pool, "other@example.org", "Other")
	testutil.AddMembership(t, f.pool, other.WorkspaceID, f.owner.ID, "owner")
	elsewhere, elsewhereGrant := f.tokenActor(f.owner, other.WorkspaceID, accessWrite)
	c = f.dialToken(elsewhere, elsewhereGrant)
	c.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: api.ResourceTable, ID: f.table.ID.String()})
	if m := c.expect(isKind(api.MsgError), "a refusal"); m.Code != api.CodeNotFound {
		t.Fatalf("a table outside the token's scope: %s %s", m.Code, m.Message)
	}
	f.addRecord(f.actor(f.owner), "Unseen")
	c.expectNone(isKind(api.MsgEvent), "an event", 300*time.Millisecond)
}

func TestRevokedTokenEndsItsConnection(t *testing.T) {
	f := newFixture(t)
	actor, grant := f.tokenActor(f.owner, f.owner.WorkspaceID, accessRead)
	c := f.dialToken(actor, grant)
	follow(c, f.table.ID)

	if _, err := f.pool.Exec(context.Background(), `UPDATE deskdb.api_tokens SET revoked_at = now() WHERE id = $1`, actor.TokenID); err != nil {
		t.Fatal(err)
	}
	wantClose(t, c, websocket.StatusPolicyViolation, "The API token was revoked or has expired.")

	// A ticket issued before the revocation opens nothing.
	ticket, err := f.s.tickets.issue(actor, grant, f.s.ticketTTL, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	wantClose(t, f.dialWith(ticket, ""), websocket.StatusPolicyViolation, "The API token was revoked or has expired.")
}

func TestRemovedMemberLosesTheFeed(t *testing.T) {
	f := newFixture(t)
	grace := f.member("Grace")
	actor, grant := f.tokenActor(grace, f.owner.WorkspaceID, accessRead)
	c := f.dialToken(actor, grant)
	follow(c, f.table.ID)

	// Removing a member announces it, as the members endpoint does.
	if _, err := f.pool.Exec(context.Background(), `
		WITH gone AS (DELETE FROM deskdb.memberships WHERE user_id = $1)
		INSERT INTO deskdb.outbox (workspace_id, topic, key, event, payload)
		VALUES ($2, 'workspace', $2, 'workspace.changed', '{}')`, grace.ID, f.owner.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	f.addRecord(f.actor(f.owner), "After she left")

	// The subscription ends before the change is sent, or the periodic check
	// closes the connection first; either way no event arrives.
	deadline := time.After(soon)
	for {
		select {
		case m, ok := <-c.msgs:
			if !ok {
				var closeErr websocket.CloseError
				if !errors.As(c.err, &closeErr) || closeErr.Reason != "Access was revoked." {
					t.Fatalf("the connection ended with %v", c.err)
				}
				return
			}
			switch m.Type {
			case api.MsgEvent:
				t.Fatalf("an event reached a removed member: %+v", m)
			case api.MsgUnsubscribed:
				if m.Code != api.CodeRevoked || m.ID != f.table.ID.String() {
					t.Fatalf("after the member left: %+v", m)
				}
				c.expectNone(isKind(api.MsgEvent), "an event", 300*time.Millisecond)
				return
			}
		case <-deadline:
			t.Fatal("the subscription outlived the membership")
		}
	}
}

func TestConnectionsPerTokenAreLimited(t *testing.T) {
	f := newFixture(t)
	actor, grant := f.tokenActor(f.owner, f.owner.WorkspaceID, accessRead)
	for range maxPerToken {
		f.dialToken(actor, grant)
	}
	ticket, err := f.s.tickets.issue(actor, grant, f.s.ticketTTL, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	wantClose(t, f.dialWith(ticket, ""), websocket.StatusPolicyViolation, errTokenLimit.Error()+".")

	// The token's limit is its own: the owner's browser still connects.
	f.dial(f.owner, testutil.PublicOrigin).expect(isKind(api.MsgReady), "ready")
}

// A schema change in a table nobody follows still reaches the feeds, because
// it can hide a lookup, formula or rollup of a table they do follow.
func TestSchemaChangesOfOtherTablesReachTheFeeds(t *testing.T) {
	followed, other, workspace := uuid.New(), uuid.New(), uuid.New()
	c := &conn{grant: &authz.Grant{}, subs: map[resourceKey]uuid.UUID{{api.ResourceTable, followed}: workspace}}
	s := &Service{
		log:        testutil.Logger(t),
		conns:      map[*conn]struct{}{c: {}},
		byResource: map[resourceKey]map[*conn]struct{}{{api.ResourceTable, followed}: {c: {}}},
		tokenConns: 1,
		feedQueue:  make(chan []outbox.Stored, 1),
	}
	ev := outbox.Stored{WorkspaceID: workspace, Topic: outbox.TopicTable, Key: other, Name: outbox.EventSchemaChanged}
	s.mu.RLock()
	s.queueForFeedsLocked([]outbox.Stored{ev})
	s.mu.RUnlock()
	select {
	case got := <-s.feedQueue:
		if len(got) != 1 || got[0].Key != other {
			t.Fatalf("queued %+v", got)
		}
	default:
		t.Fatal("a schema change of another table was not queued for the feeds")
	}
}

func capSet(caps []authz.Capability) map[authz.Capability]bool {
	out := map[authz.Capability]bool{}
	for _, c := range caps {
		out[c] = true
	}
	return out
}
