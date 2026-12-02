package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/testutil"
)

// live is one realtime connection of a browser.
type live struct {
	t    *testing.T
	ws   *websocket.Conn
	msgs chan api.RealtimeMessage
}

// openLive opens a connection from the web app's origin and opens it with a
// ticket.
func openLive(t *testing.T, s *server, ticket string) *live {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(s.url, "http")+apiPrefix+"/realtime",
		&websocket.DialOptions{HTTPHeader: http.Header{"Origin": {testutil.PublicOrigin}}})
	if err != nil {
		t.Fatalf("open a realtime connection: %v", err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })

	c := &live{t: t, ws: ws, msgs: make(chan api.RealtimeMessage, 32)}
	go func() {
		defer close(c.msgs)
		for {
			_, data, err := ws.Read(context.Background())
			if err != nil {
				return
			}
			var m api.RealtimeMessage
			if err := json.Unmarshal(data, &m); err != nil {
				t.Errorf("a message from the server is not JSON: %s", data)
				continue
			}
			c.msgs <- m
		}
	}()
	c.send(api.RealtimeRequest{Type: api.MsgTicket, Ticket: ticket})
	return c
}

func (c *live) send(r api.RealtimeRequest) {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	data, _ := json.Marshal(r)
	if err := c.ws.Write(ctx, websocket.MessageText, data); err != nil {
		c.t.Fatalf("send %s: %v", r.Type, err)
	}
}

// expect returns the next message of a kind.
func (c *live) expect(kind string) api.RealtimeMessage {
	c.t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m, ok := <-c.msgs:
			if !ok {
				c.t.Fatalf("the connection ended while waiting for %s", kind)
			}
			if m.Type == kind {
				return m
			}
		case <-deadline:
			c.t.Fatalf("no %s arrived", kind)
		}
	}
}

func ticket(t *testing.T, c *client) api.RealtimeTicket {
	t.Helper()
	var ticket api.RealtimeTicket
	c.ok(http.MethodPost, apiPrefix+"/realtime/tickets", nil, &ticket)
	return ticket
}

func TestARealtimeTicketNeedsASessionAndOpensOneConnection(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := firstTable(admin, base.ID)
	grace := s.stranger("grace@example.org", "Grace")

	// Without a session there is no ticket.
	s.browser().send(http.MethodPost, apiPrefix+"/realtime/tickets", nil).wantStatus(http.StatusUnauthorized)
	first := ticket(t, admin)
	if !strings.HasPrefix(first.Ticket, "rt_") || first.ExpiresIn != 30 {
		t.Fatalf("the ticket is %+v", first)
	}

	// It opens one connection, which follows what its user may see.
	ada := openLive(t, s, first.Ticket)
	if got := ada.expect(api.MsgReady); got.Protocol != api.RealtimeProtocol {
		t.Fatalf("ready names protocol %d", got.Protocol)
	}
	ada.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: api.ResourceTable, ID: table.ID.String()})
	if got := ada.expect(api.MsgSubscribed); got.ID != table.ID.String() {
		t.Fatalf("subscribed to %s", got.ID)
	}
	if got := ada.expect(api.MsgPresence); len(got.Users) != 1 || got.Users[0].Name != adminName {
		t.Fatalf("presence is %+v", got.Users)
	}

	// The ticket is spent.
	again := openLive(t, s, first.Ticket)
	if _, open := <-again.msgs; open {
		t.Fatal("a spent ticket opened a second connection")
	}

	// A stranger's own ticket opens a connection, but not a way in: what the
	// stranger is not a member of looks as if it did not exist.
	mine := openLive(t, s, ticket(t, grace).Ticket)
	mine.expect(api.MsgReady)
	for _, r := range []struct {
		resource string
		id       string
	}{
		{api.ResourceTable, table.ID.String()},
		{api.ResourceBase, base.ID.String()},
		{api.ResourceWorkspace, ws.ID.String()},
	} {
		mine.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: r.resource, ID: r.id})
		if got := mine.expect(api.MsgError); got.Code != api.CodeNotFound || got.Resource != r.resource {
			t.Fatalf("following %s %s was refused with %s %q", r.resource, r.id, got.Code, got.Message)
		}
	}
	// Ada's connection heard nothing of it.
	select {
	case m := <-ada.msgs:
		t.Fatalf("Ada was sent %+v", m)
	default:
	}
}
