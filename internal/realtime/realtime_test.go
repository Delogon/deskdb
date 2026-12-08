package realtime

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/bases"
	"github.com/Delogon/deskdb/internal/collation"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/testutil"
	"github.com/Delogon/deskdb/internal/views"
)

// How long a test waits for something that should arrive at once.
const soon = 5 * time.Second

// fixture is a hub in front of the test database, with the relay feeding it.
type fixture struct {
	t     *testing.T
	s     *Service
	pool  *pgxpool.Pool
	owner testutil.User
	// base and table belong to owner.
	base  api.Base
	table tables.Table
	// URL is where the hub's WebSocket endpoint listens.
	ts *httptest.Server

	// The services the fixture drives directly, without going through HTTP.
	tables  *tables.Service
	views   *views.Service
	bases   *bases.Service
	records *records.Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	cfg := testutil.Config(t, pool)
	log := testutil.Logger(t)

	authzSvc := authz.New(pool)
	tablesSvc := tables.New(pool, authzSvc, fieldtypes.NewRegistry(), tables.Options{})
	recordsSvc := records.New(pool, tablesSvc, records.Options{Collations: collation.NewResolver(pool)})
	viewsSvc := views.New(pool, tablesSvc, recordsSvc)
	tablesSvc.SetViews(viewsSvc)
	basesSvc := bases.New(pool, authzSvc, tablesSvc)

	s := New(cfg, log, pool, authzSvc, tablesSvc, basesSvc)
	s.SetRecords(recordsSvc)
	// Check what normally waits thirty seconds straight away.
	s.revalidateEvery = 40 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	s.Start(ctx)
	t.Cleanup(func() { cancel(); s.Close() })

	relay := outbox.NewRelay(pool)
	unsubscribe := relay.Subscribe(s.Deliver)
	t.Cleanup(unsubscribe)
	go func() { _ = relay.Run(ctx) }()

	f := &fixture{t: t, s: s, pool: pool}
	f.owner = testutil.NewUser(t, pool, "owner@example.org", "Ada")
	actor := f.actor(f.owner)
	var err error
	if f.base, err = basesSvc.Create(ctx, actor, f.owner.WorkspaceID, "Projects", "", "", bases.FirstTableName); err != nil {
		t.Fatalf("create base: %v", err)
	}
	list, err := tablesSvc.List(ctx, actor, f.base.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("list tables: %v (%d tables)", err, len(list))
	}
	if f.table, err = tablesSvc.Get(ctx, actor, list[0].ID, authz.ActionRead); err != nil {
		t.Fatalf("read table: %v", err)
	}
	f.tables, f.views, f.bases, f.records = tablesSvc, viewsSvc, basesSvc, recordsSvc

	server := httpx.NewServer(cfg, log, "test")
	s.Register(server)
	f.ts = httptest.NewServer(server.Build())
	t.Cleanup(f.ts.Close)
	return f
}

func (f *fixture) actor(u testutil.User) auth.Actor {
	return auth.Actor{UserID: u.ID, SessionID: testutil.NewSession(f.t, f.pool, u.ID), Email: u.Email, Name: u.Name}
}

// member adds a second user to the owner's workspace.
func (f *fixture) member(name string) testutil.User {
	f.t.Helper()
	u := testutil.NewUser(f.t, f.pool, strings.ToLower(name)+"@example.org", name)
	testutil.AddMembership(f.t, f.pool, f.owner.WorkspaceID, u.ID, "editor")
	return u
}

// addRecord stores one record in the fixture's table, as actor.
func (f *fixture) addRecord(actor auth.Actor, name string) api.Record {
	f.t.Helper()
	stored, err := f.records.Create(context.Background(), actor, f.table.ID,
		[]api.RecordInput{{Values: map[string]any{f.primaryField(): name}}})
	if err != nil {
		f.t.Fatalf("create record: %v", err)
	}
	return stored[0]
}

func (f *fixture) primaryField() string {
	for _, field := range f.table.Fields {
		if field.IsPrimary {
			return field.ID.String()
		}
	}
	f.t.Fatal("the table has no primary field")
	return ""
}

// ---------------------------------------------------------------- client

// client is one user's connection to the hub.
type client struct {
	t    *testing.T
	ws   *websocket.Conn
	msgs chan api.RealtimeMessage
	// ended is closed when the connection ends; err is why.
	ended chan struct{}
	err   error
}

// dial opens a socket and sends a ticket for the user. origin is the Origin
// header to send; "" sends none, as a client that is not a browser would.
func (f *fixture) dial(u testutil.User, origin string) *client {
	f.t.Helper()
	return f.dialWith(f.s.ticketFor(f.t, f.actor(u)), origin)
}

// dialWith opens a socket and sends token as the ticket.
func (f *fixture) dialWith(token, origin string) *client {
	f.t.Helper()
	c := f.connect(origin)
	c.send(api.RealtimeRequest{Type: api.MsgTicket, Ticket: token})
	return c
}

// connect opens a socket and reads what the server sends, but says nothing.
func (f *fixture) connect(origin string) *client {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), soon)
	defer cancel()

	headers := http.Header{}
	if origin != "" {
		headers.Set("Origin", origin)
	}
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(f.ts.URL, "http")+path,
		&websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		f.t.Fatalf("open socket: %v", err)
	}
	c := &client{t: f.t, ws: ws, msgs: make(chan api.RealtimeMessage, 256), ended: make(chan struct{})}
	f.t.Cleanup(func() { _ = ws.CloseNow() })

	go func() {
		defer close(c.ended)
		for {
			typ, data, err := ws.Read(context.Background())
			if err != nil {
				c.err = err
				close(c.msgs)
				return
			}
			var m api.RealtimeMessage
			if typ != websocket.MessageText || json.Unmarshal(data, &m) != nil {
				c.err = errors.New("a message from the server is not a JSON object")
				close(c.msgs)
				return
			}
			c.msgs <- m
		}
	}()
	return c
}

func (c *client) send(m api.RealtimeRequest) {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), soon)
	defer cancel()
	if err := c.ws.Write(ctx, websocket.MessageText, mustJSON(c.t, m)); err != nil {
		c.t.Fatalf("send %s: %v", m.Type, err)
	}
}

// expect returns the first message match accepts, leaving the others out.
func (c *client) expect(match func(api.RealtimeMessage) bool, what string) api.RealtimeMessage {
	c.t.Helper()
	deadline := time.After(soon)
	for {
		select {
		case m, ok := <-c.msgs:
			if !ok {
				c.t.Fatalf("the connection ended while waiting for %s: %v", what, c.err)
			}
			if match(m) {
				return m
			}
		case <-deadline:
			c.t.Fatalf("no %s arrived within %v", what, soon)
		}
	}
}

// expectNone fails when a message match accepts arrives within d.
func (c *client) expectNone(match func(api.RealtimeMessage) bool, what string, d time.Duration) {
	c.t.Helper()
	deadline := time.After(d)
	for {
		select {
		case m, ok := <-c.msgs:
			if !ok {
				return
			}
			if match(m) {
				c.t.Fatalf("a %s arrived that must not: %+v", what, m)
			}
		case <-deadline:
			return
		}
	}
}

// closed waits for the server to end the connection and returns the close
// code and reason it gave. The reason is empty when none was sent.
func (c *client) closed() (websocket.StatusCode, string) {
	c.t.Helper()
	select {
	case <-c.ended:
	case <-time.After(soon):
		c.t.Fatalf("the server did not close the connection within %v", soon)
	}
	var closeErr websocket.CloseError
	if errors.As(c.err, &closeErr) {
		return closeErr.Code, closeErr.Reason
	}
	return websocket.StatusNoStatusRcvd, c.err.Error()
}

func isKind(kind string) func(api.RealtimeMessage) bool {
	return func(m api.RealtimeMessage) bool { return m.Type == kind }
}

func isEvent(name, resource string, id uuid.UUID) func(api.RealtimeMessage) bool {
	return func(m api.RealtimeMessage) bool {
		return m.Type == api.MsgEvent && m.Name == name && m.Resource == resource && m.ID == id.String()
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return data
}

// handshake sends a WebSocket upgrade as a plain request and returns the
// answer, so that a refusal before the upgrade can be read.
func (f *fixture) handshake(origin string) (*http.Response, []byte) {
	f.t.Helper()
	req, err := http.NewRequest(http.MethodGet, f.ts.URL+path, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef")))
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	resp, err := f.ts.Client().Do(req)
	if err != nil {
		f.t.Fatalf("handshake: %v", err)
	}
	// The body of an upgraded connection is the open socket itself, which has
	// nothing to say here. Closing it ends the connection at once.
	if resp.StatusCode == http.StatusSwitchingProtocols {
		_ = resp.Body.Close()
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	body := make([]byte, 4096)
	n, _ := resp.Body.Read(body)
	return resp, body[:n]
}

// ticketFor issues a ticket for an actor without going through the endpoint,
// which needs the session middleware.
func (s *Service) ticketFor(t *testing.T, actor auth.Actor) string {
	t.Helper()
	ticket, err := s.tickets.issue(actor, nil, s.ticketTTL, time.Now())
	if err != nil {
		t.Fatalf("issue ticket: %v", err)
	}
	return ticket
}
