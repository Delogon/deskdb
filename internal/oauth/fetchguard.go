package oauth

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Bounds of the metadata document fetches (M6 review OA5), beside the four
// fetches at once of Server.fetching.
const (
	// failedFetchTTL is how long a failed fetch of a document address is
	// answered from memory, so an address that fails, or answers slowly,
	// is not fetched again and again.
	failedFetchTTL = 60 * time.Second
	// maxFailedFetches bounds that memory.
	maxFailedFetches = 1000
)

// fetchGuard remembers failed fetches by address and lets one fetch per
// document host run at a time, so one slow host holds at most one of the
// shared fetch slots.
type fetchGuard struct {
	mu     sync.Mutex
	failed map[string]failedFetch
	hosts  map[string]*hostSlot
	now    func() time.Time
}

type failedFetch struct {
	err   *fetchError
	until time.Time
}

type hostSlot struct {
	slot  chan struct{}
	users int
}

func newFetchGuard() *fetchGuard {
	return &fetchGuard{failed: map[string]failedFetch{}, hosts: map[string]*hostSlot{}, now: time.Now}
}

// recent is the failure of a fetch of the address within the last minute.
func (g *fetchGuard) recent(address string) *fetchError {
	g.mu.Lock()
	defer g.mu.Unlock()
	f, ok := g.failed[address]
	if !ok {
		return nil
	}
	if !g.now().Before(f.until) {
		delete(g.failed, address)
		return nil
	}
	return f.err
}

// remember keeps a failed fetch for a minute. Past the bound, expired
// entries go first, then any.
func (g *fetchGuard) remember(address string, err *fetchError) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	if len(g.failed) >= maxFailedFetches {
		for k, f := range g.failed {
			if !now.Before(f.until) {
				delete(g.failed, k)
			}
		}
		for k := range g.failed {
			if len(g.failed) < maxFailedFetches {
				break
			}
			delete(g.failed, k)
		}
	}
	g.failed[address] = failedFetch{err: err, until: now.Add(failedFetchTTL)}
}

// host waits for the document host's one slot. The release function gives
// it back.
func (g *fetchGuard) host(ctx context.Context, address string) (func(), bool) {
	key := address
	if u, err := url.Parse(address); err == nil {
		key = strings.ToLower(u.Hostname())
	}
	g.mu.Lock()
	h := g.hosts[key]
	if h == nil {
		h = &hostSlot{slot: make(chan struct{}, 1)}
		g.hosts[key] = h
	}
	h.users++
	g.mu.Unlock()
	leave := func() {
		g.mu.Lock()
		h.users--
		if h.users == 0 {
			delete(g.hosts, key)
		}
		g.mu.Unlock()
	}
	select {
	case h.slot <- struct{}{}:
		return func() { <-h.slot; leave() }, true
	case <-ctx.Done():
		leave()
		return nil, false
	}
}

// fetchRemembered fetches a document unless a fetch of its address failed
// within the last minute, in which case that failure is the answer. A
// failure that says only that this server was busy is not remembered: it
// says nothing about the address.
func (s *Server) fetchRemembered(ctx context.Context, clientID string) (metadata, string, string, []string, time.Duration, error) {
	if fe := s.guard.recent(clientID); fe != nil {
		return metadata{}, "", "", nil, 0, fe
	}
	m, name, uri, redirects, ttl, err := s.fetchDocument(ctx, clientID)
	var fe *fetchError
	if errors.As(err, &fe) && !fe.local {
		s.guard.remember(clientID, fe)
	}
	return m, name, uri, redirects, ttl, err
}
