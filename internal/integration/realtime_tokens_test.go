package integration

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
)

// tokenTicket asks for a realtime ticket with an API token, as a script does.
func tokenTicket(t *testing.T, s *server, secret string) string {
	t.Helper()
	var tk api.RealtimeTicket
	s.withToken(secret).ok(http.MethodPost, apiPrefix+"/realtime/tickets", nil, &tk)
	return tk.Ticket
}

// expectAnswer returns the next "subscribed", "unsubscribed" or "error".
func (c *live) expectAnswer() api.RealtimeMessage {
	c.t.Helper()
	return c.expectAny(api.MsgSubscribed, api.MsgUnsubscribed, api.MsgError)
}

// expectAny returns the next message of any of the kinds.
func (c *live) expectAny(kinds ...string) api.RealtimeMessage {
	c.t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m, ok := <-c.msgs:
			if !ok {
				c.t.Fatalf("the connection ended while waiting for %v", kinds)
			}
			if slices.Contains(kinds, m.Type) {
				return m
			}
		case <-deadline:
			c.t.Fatalf("none of %v arrived", kinds)
		}
	}
}

func TestTokenFeedKeepsToItsOwnersPermissions(t *testing.T) {
	h := newHRBase(t)
	viewer := h.roles[authz.RoleViewer]
	secret := createToken(viewer, "feed", authz.AccessRead, h.ws.ID).Secret
	conn := openLive(t, h.s, tokenTicket(t, h.s, secret))
	conn.expect(api.MsgReady)
	subscribe := func(tableID string, fields ...string) api.RealtimeMessage {
		conn.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: api.ResourceTable, ID: tableID, Fields: fields})
		return conn.expectAnswer()
	}

	// A hidden table is not found, and a hidden field is not in the table.
	if m := subscribe(h.secret.ID.String()); m.Type != api.MsgError || m.Code != api.CodeNotFound {
		t.Fatalf("subscribing to the hidden table: %+v", m)
	}
	for _, hidden := range []string{h.salary.ID.String(), h.bonus.ID.String()} {
		if m := subscribe(h.people.ID.String(), h.name.ID.String(), hidden); m.Type != api.MsgError || m.Code != api.CodeInvalid {
			t.Fatalf("choosing a hidden field: %+v", m)
		}
	}
	m := subscribe(h.people.ID.String())
	if m.Type != api.MsgSubscribed || !slices.Contains(m.Fields, h.email.ID.String()) || !slices.Contains(m.Fields, h.name.ID.String()) {
		t.Fatalf("subscribing to People: %+v", m)
	}
	h.noSecret(t, "the subscription", mustMarshal(t, m))

	// A change carries the values the viewer may see, and nothing else.
	updateRecords(h.ada, h.people.ID, api.RecordPatch{ID: h.person.ID, Values: map[string]any{
		h.name.ID.String(): "Grace Hopper", h.salary.ID.String(): 987654,
	}})
	m = conn.expect(api.MsgEvent)
	if m.Name != "records.changed" || m.Seq != 1 {
		t.Fatalf("the change arrived as %+v", m)
	}
	h.noSecret(t, "the change", mustMarshal(t, m))
	var changed api.RealtimeRecordsChanged
	if err := json.Unmarshal(m.Payload, &changed); err != nil || len(changed.Records) != 1 {
		t.Fatalf("payload %s", m.Payload)
	}
	if v := changed.Records[0].Values; v[h.name.ID.String()] != "Grace Hopper" || v[h.email.ID.String()] != "grace@example.org" {
		t.Fatalf("values %v", v)
	}

	// Hiding a field narrows the subscription before the next change.
	editAll := api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"}
	hideFromAll := api.RoleFieldAccess{Editor: "hide", Commenter: "hide", Viewer: "hide"}
	h.ada.ok(http.MethodPut, url("tables", h.people.ID.String(), "permissions"), api.TableAccessRequest{
		Access: editAll,
		Fields: []api.FieldAccessRule{{FieldID: h.salary.ID, Access: hideFromAll}, {FieldID: h.email.ID, Access: hideFromAll}},
	}, nil)
	updateRecords(h.ada, h.people.ID, api.RecordPatch{ID: h.person.ID, Values: map[string]any{h.name.ID.String(): "Grace B. Hopper"}})
	m = conn.expectAny(api.MsgSubscribed, api.MsgEvent)
	if m.Type != api.MsgSubscribed || slices.Contains(m.Fields, h.email.ID.String()) || !slices.Contains(m.Fields, h.name.ID.String()) {
		t.Fatalf("after hiding the email: %+v", m)
	}
	m = conn.expect(api.MsgEvent)
	if m.Seq != 2 || strings.Contains(string(m.Payload), h.email.ID.String()) || strings.Contains(string(m.Payload), "grace@example.org") {
		t.Fatalf("after hiding the email the change reads %d %s", m.Seq, m.Payload)
	}

	// Hiding the table ends the subscription before the next change.
	h.ada.ok(http.MethodPut, url("tables", h.people.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "hide"}, Fields: []api.FieldAccessRule{},
	}, nil)
	updateRecords(h.ada, h.people.ID, api.RecordPatch{ID: h.person.ID, Values: map[string]any{h.name.ID.String(): "Unheard"}})
	m = conn.expectAny(api.MsgUnsubscribed, api.MsgEvent)
	if m.Type != api.MsgUnsubscribed || m.Code != api.CodeRevoked || m.ID != h.people.ID.String() {
		t.Fatalf("after hiding the table: %+v", m)
	}

	// The connection stays open, and the other tables can still be followed.
	if m := subscribe(h.teams.ID.String()); m.Type != api.MsgSubscribed {
		t.Fatalf("subscribing to Teams: %+v", m)
	}
}

func TestTokenTicketsAreLimitedPerToken(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	secret := createToken(ada, "feed", authz.AccessRead, ws.ID).Secret
	for range 5 {
		openLive(t, s, tokenTicket(t, s, secret)).expect(api.MsgReady)
	}
	// With every connection of the token open, no ticket is issued.
	s.withToken(secret).send(http.MethodPost, apiPrefix+"/realtime/tickets", nil).wantStatus(http.StatusTooManyRequests)
	// Another token of the same user is counted on its own.
	other := createToken(ada, "another", authz.AccessRead, ws.ID).Secret
	openLive(t, s, tokenTicket(t, s, other)).expect(api.MsgReady)
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
