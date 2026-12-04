// Package realtime pushes changes to signed-in browsers over a WebSocket.
//
// # Opening a connection
//
// A client asks for a ticket with POST /api/v1/realtime/tickets, opens a
// WebSocket to /api/v1/realtime and sends the ticket as its first message. No
// credential ever appears in a URL, where proxies and logs would keep a copy.
// A ticket is 256 random bits, works once, expires after thirty seconds and
// belongs to the session that asked for it.
//
// The Origin header of the handshake must name an origin the server allows.
// Browsers always send it, and an origin includes its scheme, so a page loaded
// over plain http cannot open a socket when the public origin is https.
//
// # The protocol
//
// Both sides exchange JSON objects as text messages. The client sends:
//
//	{"type":"ticket","ticket":"rt_..."}
//	{"type":"subscribe","resource":"table","id":"<uuid>"}
//	{"type":"unsubscribe","resource":"table","id":"<uuid>"}
//
// A resource is a table, a base, a workspace or the user's own id ("user"),
// which delivers notifications.changed when the user's inbox changes. The
// server answers:
//
//	{"type":"ready","protocol":1}
//	{"type":"subscribed","resource":"table","id":"<uuid>"}
//	{"type":"unsubscribed","resource":"table","id":"<uuid>"}
//	{"type":"event","name":"records.changed","resource":"table","id":"<uuid>","payload":{}}
//	{"type":"presence","resource":"table","id":"<uuid>","users":[{"id":"<uuid>","name":"Ada"}]}
//	{"type":"error","code":"notFound","message":"...","resource":"table","id":"<uuid>"}
//
// An event's payload is passed on as it was recorded. For records.changed it
// says which records of the table were created or updated ("upsert") or moved
// to the trash ("delete"), by id. A client that reconnects fetches fresh data
// first, because whatever was sent while it was away is gone.
//
// Presence lists who is viewing a table, meaning everyone subscribed to it.
//
// # Connections made with an API token
//
// A script asks for a ticket with its API token in the Authorization header;
// the ticket keeps the token's grant. Its connection follows tables only, in
// the workspaces of the token's scopes, and may name the fields it wants:
//
//	{"type":"subscribe","resource":"table","id":"<uuid>","fields":["<uuid>"]}
//
// It never receives a payload as recorded. Its events are built for it by one
// goroutine (feed.go), in the relay's order: a records.changed event carries
// the records' current values, limited to the fields the owner may see and the
// subscription chose, and every event a per-subscription sequence number.
// permissions.changed, workspace.changed and schema.changed make that
// goroutine check the owner's access before it sends anything that follows, so
// a hidden table ends its subscription ("unsubscribed", code "revoked") and a
// hidden field narrows it (a new "subscribed" listing the fields). A revoked
// token closes the connection at the next recheck. docs/API.md describes it
// for clients.
//
// # What keeps a connection honest
//
// Membership is checked when a client subscribes, and again every thirty
// seconds along with the session, so a user who signs out or loses access
// does not keep receiving events. A client message may be 4 KiB, and a
// connection accepts ten messages per second, fifty subscriptions and a place
// among ten per session, or five per API token. A client that falls behind is
// disconnected rather than allowed to hold up the others.
package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/bases"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/ratelimit"
	"github.com/Delogon/deskdb/internal/tables"
)

// Limits of one connection and of the hub.
const (
	// maxMessageBytes bounds one message from a client. A request is a few
	// dozen bytes and the ticket under sixty.
	maxMessageBytes = 4096
	// messagesPerSecond is how many messages a connection may send, in bursts
	// of messageBurst.
	messagesPerSecond = 10.0
	messageBurst      = 30
	// sendQueue is how many messages may wait for one client. A client that
	// lets more pile up is not keeping up and is disconnected.
	sendQueue = 64
	// maxSubscriptions is how many resources one connection may follow.
	maxSubscriptions = 50
	// maxPerSession is how many connections one session may have open, which
	// bounds the tabs and windows of one user.
	maxPerSession = 10
	// maxPerToken is how many connections one API token may have open. A
	// script needs one; a few allow a restart to overlap the old connection.
	maxPerToken = 5
	// maxPendingTickets bounds the tickets waiting to be used, so a burst of
	// requests cannot fill the memory.
	maxPendingTickets = 10_000

	defaultTicketTTL       = 30 * time.Second
	defaultAuthTimeout     = 10 * time.Second
	defaultRevalidateEvery = 30 * time.Second
	defaultPingEvery       = 30 * time.Second
	defaultPongWait        = 10 * time.Second
	writeTimeout           = 10 * time.Second

	// path is where the WebSocket endpoint lives.
	path = httpx.APIPrefix + "/realtime"
)

var (
	errFull         = errors.New("too many open connections")
	errShuttingDown = errors.New("the server is shutting down")
	errSessionLimit = errors.New("too many open connections for this session")
	errTokenLimit   = errors.New("too many open connections for this API token")
	errSubLimit     = errors.New("too many subscriptions on this connection")
)

// resourceKey names what a subscription is about.
type resourceKey struct {
	kind string
	id   uuid.UUID
}

// Service issues tickets and runs the hub that serves the open connections.
//
// The hub lives in memory. PostgreSQL remains the source of truth through the
// outbox, so a restart costs each client a reconnect and a fresh page of data,
// and never a lost change.
type Service struct {
	cfg    *kernel.Config
	log    *slog.Logger
	pool   *pgxpool.Pool
	authz  *authz.Service
	tables *tables.Service
	bases  *bases.Service

	// mu guards the indexes below. Handing out events takes the read lock;
	// joining, leaving and subscribing take the write lock. Nothing that can
	// block runs while it is held.
	mu         sync.RWMutex
	ctx        context.Context
	conns      map[*conn]struct{}
	byResource map[resourceKey]map[*conn]struct{}
	// perOwner counts the connections of each session or API token.
	perOwner map[uuid.UUID]int
	// pending counts connections that are open but not yet authenticated.
	pending int
	// tokenConns counts the open connections made with an API token, so
	// that events are only queued for feeds while someone reads them.
	tokenConns int

	// records reads the values a token's feed sends. SetRecords sets it.
	records RecordLoader
	// feedQueue carries events to the goroutine that serves the feeds of
	// connections made with an API token, in order; feedRecheck asks it to
	// check every feed's access again.
	feedQueue   chan []outbox.Stored
	feedRecheck chan struct{}

	// handshakes limits connection attempts per address; issues limits ticket
	// requests per address.
	handshakes *ratelimit.Limiter
	issues     *ratelimit.Limiter
	tickets    ticketStore

	cancel    context.CancelFunc
	closeOnce sync.Once
	// stop ends the periodic checks. Start makes it.
	stop chan struct{}
	// recheck asks for a check of every connection now, rather than at the
	// next tick: permissions changed somewhere.
	recheck chan struct{}
	// wg waits for the service's own goroutines; connsWG for open connections.
	wg      sync.WaitGroup
	connsWG sync.WaitGroup

	// The intervals are fields so that tests can shorten them.
	ticketTTL       time.Duration
	authTimeout     time.Duration
	revalidateEvery time.Duration
	pingEvery       time.Duration
	pongWait        time.Duration
}

// New creates the service. It also works without a database, when only the API
// description is built and no connection is ever served.
func New(cfg *kernel.Config, log *slog.Logger, pool *pgxpool.Pool, authzSvc *authz.Service, tablesSvc *tables.Service, basesSvc *bases.Service) *Service {
	return &Service{
		cfg: cfg, log: log, pool: pool, authz: authzSvc, tables: tablesSvc, bases: basesSvc,
		conns:           map[*conn]struct{}{},
		byResource:      map[resourceKey]map[*conn]struct{}{},
		perOwner:        map[uuid.UUID]int{},
		feedQueue:       make(chan []outbox.Stored, feedQueueSize),
		feedRecheck:     make(chan struct{}, 1),
		handshakes:      ratelimit.New(60, 20),
		issues:          ratelimit.New(120, 30),
		tickets:         ticketStore{items: map[[32]byte]ticket{}},
		recheck:         make(chan struct{}, 1),
		ticketTTL:       defaultTicketTTL,
		authTimeout:     defaultAuthTimeout,
		revalidateEvery: defaultRevalidateEvery,
		pingEvery:       defaultPingEvery,
		pongWait:        defaultPongWait,
	}
}

// Register mounts the ticket endpoint and the WebSocket endpoint. Call it
// before the server is built.
func (s *Service) Register(srv *httpx.Server) {
	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPost, httpx.APIPrefix+"/realtime/tickets", "createRealtimeTicket",
			"Get a single-use ticket that opens one realtime connection"),
		auth.Protected(s.createTicket))

	// The connection stays open for minutes, so it sits outside the request
	// timeout and the JSON API's other wrappers.
	srv.Handle(path, http.HandlerFunc(s.socket))
}

// Start runs the periodic checks on open connections until Close is called.
// Call it before any connection can arrive.
//
// Once parent ends or Close is called, no further connection is taken, but the
// open ones stay whole until Close tells them why they end. Their reads, writes
// and pings are therefore not bound to any context here: a cancelled read would
// drop a connection without a close frame.
func (s *Service) Start(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	s.mu.Lock()
	s.ctx = ctx
	s.mu.Unlock()
	s.cancel = cancel
	stop := make(chan struct{})
	s.stop = stop

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(s.revalidateEvery)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.revalidate(ctx)
			case <-s.recheck:
				s.revalidate(ctx)
			}
		}
	}()

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.serveFeeds(ctx, stop)
	}()
}

// Close stops the periodic checks, refuses new connections and closes the open
// ones with a reason each client can act on. It waits a bounded time for them
// to finish. Calling it again does nothing.
func (s *Service) Close() {
	s.closeOnce.Do(func() {
		if s.cancel == nil {
			return
		}
		close(s.stop)
		// Refusing connections first keeps a client that is being closed out
		// from simply opening a new one while the old ones are still closed.
		s.cancel()
		s.wg.Wait()

		s.mu.RLock()
		conns := make([]*conn, 0, len(s.conns))
		for c := range s.conns {
			conns = append(conns, c)
		}
		s.mu.RUnlock()
		for _, c := range conns {
			c.shutdown(websocket.StatusGoingAway, "The server is shutting down.")
		}

		drained := make(chan struct{})
		go func() {
			s.connsWG.Wait()
			close(drained)
		}()
		select {
		case <-drained:
		case <-time.After(5 * time.Second):
		}
	})
}

// Deliver hands recorded events to everyone who subscribes to what they are
// about. It is the relay's subscriber and never blocks: writing to a socket
// happens on the connection's own goroutine.
func (s *Service) Deliver(_ context.Context, events []outbox.Stored) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	s.queueForFeedsLocked(events)
	for _, ev := range events {
		if ev.Name == outbox.EventPermissionsChanged || ev.Name == outbox.EventWorkspaceChanged {
			// A table may have been hidden from someone who follows it, or
			// the workspace may now require two-factor authentication.
			// Check now rather than at the next tick; one pending check is
			// enough for any number of changes.
			select {
			case s.recheck <- struct{}{}:
			default:
			}
		}
		resource, known := resourceOf(ev.Topic)
		if !known {
			continue
		}
		subs := s.byResource[resourceKey{resource, ev.Key}]
		if len(subs) == 0 {
			continue
		}
		data, err := json.Marshal(api.RealtimeMessage{
			Type: api.MsgEvent, Name: ev.Name,
			Resource: resource, ID: ev.Key.String(), Payload: ev.Payload,
		})
		if err != nil {
			s.log.Error("realtime: could not encode an event", "event", ev.Name, "err", err)
			continue
		}
		for c := range subs {
			// A connection made with a token gets its events from its
			// feed, filtered for what its owner may see.
			if c.grant == nil {
				c.trySend(data)
			}
		}
	}
}

// resourceOf names the kind of resource an event's key refers to.
func resourceOf(topic string) (string, bool) {
	switch topic {
	case outbox.TopicWorkspace:
		return api.ResourceWorkspace, true
	case outbox.TopicBase:
		return api.ResourceBase, true
	case outbox.TopicTable, outbox.TopicRecords:
		// Both are keyed by table.
		return api.ResourceTable, true
	case outbox.TopicUser:
		// Keyed by user; only that user may subscribe.
		return api.ResourceUser, true
	}
	return "", false
}

// originAllowed reports whether a browser may open a socket from this origin.
// The comparison is exact, scheme included.
func (s *Service) originAllowed(origin string) bool {
	for _, allowed := range s.cfg.AllowedOrigins {
		if strings.EqualFold(origin, allowed) {
			return true
		}
	}
	return false
}

// clientIP is the address a request came from, or "".
func clientIP(ctx context.Context) string {
	if info := httpx.InfoFromContext(ctx); info != nil {
		return auth.CleanIP(info.ClientIP)
	}
	return ""
}
