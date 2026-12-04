package realtime

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"sync"
	"time"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// ticketPrefix namespaces realtime tickets, so a token of another kind is
// never accepted as one.
const ticketPrefix = "rt_"

// ticket is a ticket waiting to be used.
type ticket struct {
	actor auth.Actor
	// grant is the token's grant when an API token asked for the ticket, and
	// nil for a session.
	grant   *authz.Grant
	expires time.Time
}

// ticketStore holds the tickets that were issued and not yet used. It lives in
// memory on purpose: a ticket is a credential for the next thirty seconds and
// nothing else, so a restart only makes a client ask for a new one.
type ticketStore struct {
	mu        sync.Mutex
	items     map[[32]byte]ticket
	lastSweep time.Time
}

// issue stores a new ticket for the actor and returns it.
func (t *ticketStore) issue(actor auth.Actor, grant *authz.Grant, ttl time.Duration, now time.Time) (string, error) {
	token, raw, err := kernel.NewToken()
	if err != nil {
		return "", err
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	// Expired tickets are swept once enough time has passed for some to
	// expire, and again when the store is full.
	if now.Sub(t.lastSweep) >= ttl || len(t.items) >= maxPendingTickets {
		for key, tk := range t.items {
			if now.After(tk.expires) {
				delete(t.items, key)
			}
		}
		t.lastSweep = now
	}
	if len(t.items) >= maxPendingTickets {
		return "", kernel.TooMany(ttl)
	}

	t.items[sha256.Sum256(raw)] = ticket{actor: actor, grant: grant, expires: now.Add(ttl)}
	return ticketPrefix + token, nil
}

// redeem takes a ticket out of the store and returns it. A ticket works once,
// and only while it is current. An expired one is removed all the same, so
// nothing lingers.
func (t *ticketStore) redeem(token string, now time.Time) (ticket, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(token, ticketPrefix))
	if err != nil || len(raw) != 32 {
		return ticket{}, false
	}
	key := sha256.Sum256(raw)

	t.mu.Lock()
	defer t.mu.Unlock()
	tk, ok := t.items[key]
	if !ok {
		return ticket{}, false
	}
	delete(t.items, key)
	if now.After(tk.expires) {
		return ticket{}, false
	}
	return tk, true
}

// ticketOutput is the answer of the ticket endpoint.
type ticketOutput struct {
	Body api.RealtimeTicket
}

// createTicket issues a ticket for the signed-in user's session, or for the
// API token the request carries. A token's ticket keeps the token's grant, so
// the connection it opens reaches no further than the token.
func (s *Service) createTicket(ctx context.Context, _ *auth.Empty, actor auth.Actor) (*ticketOutput, error) {
	// A ticket leads to a connection, so both are limited per address.
	if ok, wait := s.issues.Allow(clientIP(ctx)); !ok {
		return nil, kernel.TooMany(wait)
	}
	s.mu.RLock()
	open := s.perOwner[ownerOf(actor)]
	s.mu.RUnlock()
	if open >= maxPerOwner(actor) {
		return nil, kernel.TooMany(time.Minute)
	}

	var grant *authz.Grant
	if actor.ViaToken() {
		// A token always arrives with its grant. Without one, refuse rather
		// than open a connection that nothing limits.
		if grant = authz.GrantFrom(ctx); grant == nil {
			return nil, httpx.Err(kernel.Unauthorized())
		}
	}
	ticket, err := s.tickets.issue(actor, grant, s.ticketTTL, time.Now())
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &ticketOutput{Body: api.RealtimeTicket{Ticket: ticket, ExpiresIn: int(s.ticketTTL.Seconds())}}, nil
}
