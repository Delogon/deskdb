package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/httpx"
)

// socket accepts a WebSocket connection and serves it until it closes.
func (s *Service) socket(w http.ResponseWriter, r *http.Request) {
	// Browsers send an Origin header with every WebSocket handshake, so a
	// request without one is not a browser and cannot be a cross-site attack.
	if origin := r.Header.Get("Origin"); origin != "" && !s.originAllowed(origin) {
		httpx.WriteProblem(w, r, http.StatusForbidden, "Forbidden", "This origin may not open a realtime connection.")
		return
	}

	ip := ""
	if info := httpx.Info(r); info != nil {
		ip = info.ClientIP
	}
	if ok, wait := s.handshakes.Allow(ip); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(seconds(wait)))
		httpx.WriteProblem(w, r, http.StatusTooManyRequests, "Too Many Requests",
			"Too many connection attempts. Try again later.")
		return
	}
	if err := s.reserve(); err != nil {
		if errors.Is(err, errFull) {
			w.Header().Set("Retry-After", "5")
		}
		httpx.WriteProblem(w, r, http.StatusServiceUnavailable, "Service Unavailable",
			"The server cannot take another realtime connection right now.")
		return
	}
	defer s.release()

	// The origin was checked above against the server's allow-list, which is
	// stricter than the library's own rule: it includes the scheme, and it
	// does not let every origin through that shares the host.
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	ws.SetReadLimit(maxMessageBytes)
	s.serve(ws)
}

func seconds(d time.Duration) int {
	return max(1, int(d.Round(time.Second)/time.Second))
}

// authenticate waits for the ticket that opens the connection and returns the
// user it was issued for, with the grant of the API token that asked for it
// (nil for a session). Until then the connection is unknown to the hub.
func (s *Service) authenticate(ws *websocket.Conn) (auth.Actor, *authz.Grant, bool) {
	// A connection that does not present a ticket promptly is closed, so
	// opening many and leaving them open costs an attacker more than the server.
	//
	// Nothing on a connection is bound to a context of the service, as Start
	// explains: each operation bounds only itself.
	ctx, cancel := context.WithTimeout(context.Background(), s.authTimeout)
	defer cancel()

	typ, data, err := ws.Read(ctx)
	if err != nil {
		return auth.Actor{}, nil, false
	}
	var req api.RealtimeRequest
	if typ != websocket.MessageText || json.Unmarshal(data, &req) != nil || req.Type != api.MsgTicket {
		_ = ws.Close(websocket.StatusPolicyViolation, "The first message must be the ticket.")
		return auth.Actor{}, nil, false
	}

	tk, ok := s.tickets.redeem(req.Ticket, time.Now())
	if !ok {
		_ = ws.Close(websocket.StatusPolicyViolation, "The ticket is not valid. Request a new one.")
		return auth.Actor{}, nil, false
	}

	// The session or token may have ended between the ticket being issued
	// and used.
	if tk.grant != nil {
		live, err := auth.LiveTokens(ctx, s.pool, []uuid.UUID{tk.actor.TokenID})
		if err != nil {
			s.log.Error("realtime: could not check the API token of a new connection", "err", err)
			_ = ws.Close(websocket.StatusInternalError, "The API token could not be checked.")
			return auth.Actor{}, nil, false
		}
		fresh, ok := live[tk.actor.TokenID]
		if !ok {
			_ = ws.Close(websocket.StatusPolicyViolation, "The API token was revoked or has expired.")
			return auth.Actor{}, nil, false
		}
		return fresh.Actor, fresh.Grant, true
	}
	live, err := auth.LiveSessions(ctx, s.pool, []uuid.UUID{tk.actor.SessionID})
	if err != nil {
		s.log.Error("realtime: could not check the session of a new connection", "err", err)
		_ = ws.Close(websocket.StatusInternalError, "The session could not be checked.")
		return auth.Actor{}, nil, false
	}
	fresh, ok := live[tk.actor.SessionID]
	if !ok {
		_ = ws.Close(websocket.StatusPolicyViolation, "The session has ended.")
		return auth.Actor{}, nil, false
	}
	return fresh, nil, true
}

// serve runs an authenticated connection until either side closes it.
func (s *Service) serve(ws *websocket.Conn) {
	actor, grant, ok := s.authenticate(ws)
	if !ok {
		return
	}
	c := &conn{
		ws: ws, actor: actor, grant: grant,
		send:      make(chan []byte, sendQueue),
		subs:      map[resourceKey]uuid.UUID{},
		feeds:     map[uuid.UUID]*feed{},
		allowance: allowance{tokens: messageBurst, last: time.Now()},
	}
	if err := s.join(c); err != nil {
		_ = ws.Close(websocket.StatusPolicyViolation, err.Error()+".")
		return
	}

	// From here on the hub knows the connection, so it is taken out again
	// however this function ends.
	done := make(chan struct{})
	go s.keepAlive(c, done)
	go s.writePump(c)
	defer func() {
		s.leave(c)
		close(done)
		close(c.send)
		// A close the server asked for carries its own code and reason and
		// is already on its way. This only finishes off a connection that
		// ended some other way, such as the client going away.
		if !c.closing.Load() {
			_ = ws.Close(websocket.StatusNormalClosure, "")
		}
	}()

	c.reply(api.RealtimeMessage{Type: api.MsgReady, Protocol: api.RealtimeProtocol})
	s.readLoop(c)
}

// readLoop carries out the client's requests until the connection closes.
func (s *Service) readLoop(c *conn) {
	for {
		typ, data, err := c.ws.Read(context.Background())
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			c.shutdown(websocket.StatusUnsupportedData, "Messages must be text.")
			return
		}
		if !c.allowance.take(time.Now()) {
			c.shutdown(websocket.StatusPolicyViolation, "Too many messages.")
			return
		}

		var req api.RealtimeRequest
		if err := json.Unmarshal(data, &req); err != nil {
			c.shutdown(websocket.StatusProtocolError, "Messages must be JSON objects.")
			return
		}
		switch req.Type {
		case api.MsgSubscribe:
			s.subscribe(c, req)
		case api.MsgUnsubscribe:
			s.unsubscribe(c, req)
		case api.MsgTicket:
			c.reply(api.RealtimeMessage{
				Type: api.MsgError, Code: api.CodeInvalid,
				Message: "The ticket must be the first message of a connection.",
			})
		default:
			// An unknown message is not fatal: it may come from a client
			// that is newer than this server.
			c.reply(api.RealtimeMessage{
				Type: api.MsgError, Code: api.CodeUnknown,
				Message: "The server does not know this kind of message.",
			})
		}
	}
}

// writePump sends the connection's messages one at a time, in order, until the
// connection ends. It runs on its own goroutine, so one slow client never
// holds up the hub or anyone else.
func (s *Service) writePump(c *conn) {
	for data := range c.send {
		writeCtx, cancel := context.WithTimeout(context.Background(), writeTimeout)
		err := c.ws.Write(writeCtx, websocket.MessageText, data)
		cancel()
		if err != nil {
			c.drop()
			return
		}
	}
}

// keepAlive pings the client now and then. A client that does not answer is
// gone, perhaps behind a proxy that dropped the connection without saying so,
// and is disconnected. The library answers the client's own pings.
func (s *Service) keepAlive(c *conn, done <-chan struct{}) {
	ticker := time.NewTicker(s.pingEvery)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
		}

		// The pong is read by readLoop, which is what the library expects.
		ctx, cancel := context.WithTimeout(context.Background(), s.pongWait)
		err := c.ws.Ping(ctx)
		cancel()
		if err != nil {
			c.drop()
			return
		}
	}
}

// conn is one open, authenticated connection.
type conn struct {
	ws *websocket.Conn
	// actor is the user the ticket was issued for. It is set when the
	// connection is made and never changes, so it can be read without a lock.
	actor auth.Actor
	// grant limits a connection made with an API token to the token's
	// scopes. It is nil for a session, and like actor never changes.
	grant *authz.Grant
	// send carries messages to writePump. It is closed when the connection
	// leaves the hub, after which nothing sends on it.
	send chan []byte
	// subs holds what the connection subscribes to, with the workspace each
	// resource belongs to. Service.mu guards it.
	subs map[resourceKey]uuid.UUID
	// feeds holds, for a connection made with an API token, what each table
	// subscription delivers, by table id. Service.mu guards it.
	feeds map[uuid.UUID]*feed

	allowance allowance
	// closing is set once the connection is on its way out, so that nothing
	// is queued for it any more.
	closing   atomic.Bool
	closeOnce sync.Once
}

// trySend queues a message. A client whose queue is full is not keeping up
// and is disconnected: it reconnects and reads fresh data, which is safer than
// dropping a change it would never hear about.
func (c *conn) trySend(data []byte) {
	if c.closing.Load() {
		return
	}
	select {
	case c.send <- data:
	default:
		c.shutdown(websocket.StatusPolicyViolation, "The connection is not keeping up.")
	}
}

// reply is trySend for one message.
func (c *conn) reply(m api.RealtimeMessage) {
	// The message holds only strings, numbers and a fixed structure, so
	// encoding it cannot fail.
	data, _ := json.Marshal(m)
	c.trySend(data)
}

// shutdown closes the connection with a close frame carrying code and reason.
// It returns at once; the handshake runs on its own goroutine.
func (c *conn) shutdown(code websocket.StatusCode, reason string) {
	c.closing.Store(true)
	c.closeOnce.Do(func() {
		go func() { _ = c.ws.Close(code, reason) }()
	})
}

// drop closes the connection without a handshake, for a peer that is gone.
func (c *conn) drop() {
	c.closing.Store(true)
	c.closeOnce.Do(func() {
		go func() { _ = c.ws.CloseNow() }()
	})
}

// allowance is a small token bucket for one connection: messagesPerSecond
// tokens, in bursts of messageBurst.
type allowance struct {
	tokens float64
	last   time.Time
}

func (a *allowance) take(now time.Time) bool {
	a.tokens = min(messageBurst, a.tokens+now.Sub(a.last).Seconds()*messagesPerSecond)
	a.last = now
	if a.tokens < 1 {
		return false
	}
	a.tokens--
	return true
}
