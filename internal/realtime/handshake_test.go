package realtime

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/testutil"
)

// ---------------------------------------------------------------- tickets

func TestTicketWorksOnceAndExpires(t *testing.T) {
	store := ticketStore{items: map[[32]byte]ticket{}}
	actor := auth.Actor{UserID: uuid.New(), SessionID: uuid.New()}
	now := time.Now()

	token, err := store.issue(actor, nil, time.Minute, now)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if !strings.HasPrefix(token, ticketPrefix) {
		t.Fatalf("a ticket starts with %q: %q", ticketPrefix, token)
	}
	if got, ok := store.redeem(token, now.Add(time.Second)); !ok || got.actor != actor {
		t.Fatalf("a current ticket is redeemed for its user: %v %v", ok, got)
	}
	if _, ok := store.redeem(token, now); ok {
		t.Fatal("a ticket was accepted twice")
	}

	// Only the ticket itself is accepted, and only in full.
	for _, bad := range []string{"", "sess_" + token, token + "A", token[:len(token)-2], "rt_###"} {
		if _, ok := store.redeem(bad, now); ok {
			t.Fatalf("%q was accepted as a ticket", bad)
		}
	}

	expired, _ := store.issue(actor, nil, time.Minute, now)
	if _, ok := store.redeem(expired, now.Add(2*time.Minute)); ok {
		t.Fatal("an expired ticket was accepted")
	}
	if len(store.items) != 0 {
		t.Fatalf("%d used or expired tickets linger", len(store.items))
	}
}

func TestTicketStoreStopsAtItsCap(t *testing.T) {
	store := ticketStore{items: map[[32]byte]ticket{}}
	actor := auth.Actor{UserID: uuid.New()}
	now := time.Now()
	for range maxPendingTickets {
		if _, err := store.issue(actor, nil, time.Hour, now); err != nil {
			t.Fatalf("issue: %v", err)
		}
	}
	_, err := store.issue(actor, nil, time.Hour, now)
	var tooMany *kernel.TooManyError
	if !errors.As(err, &tooMany) {
		t.Fatalf("a full store refuses a ticket with a rate limit error, got %v", err)
	}
}

// ------------------------------------------------------------- handshake

func wantStatus(t *testing.T, resp *http.Response, body []byte, status int) {
	t.Helper()
	if resp.StatusCode != status {
		t.Fatalf("status %d, want %d: %s", resp.StatusCode, status, body)
	}
}

func TestHandshakeChecksTheOrigin(t *testing.T) {
	f := newFixture(t)

	for _, origin := range []string{"https://evil.example", "null", "http://localhost:5173.evil.example"} {
		resp, body := f.handshake(origin)
		wantStatus(t, resp, body, http.StatusForbidden)
	}
	// The configured origin passes, whatever its case.
	resp, _ := f.handshake("HTTP://LOCALHOST:5173")
	wantStatus(t, resp, nil, http.StatusSwitchingProtocols)

	// The scheme is part of an origin. With an https public origin, a page
	// loaded over plain http cannot open a socket: that is what keeps realtime
	// traffic on TLS.
	f.s.cfg.AllowedOrigins = []string{"https://localhost:5173"}
	resp, body := f.handshake("http://localhost:5173")
	wantStatus(t, resp, body, http.StatusForbidden)
	resp, _ = f.handshake("https://localhost:5173")
	wantStatus(t, resp, nil, http.StatusSwitchingProtocols)
}

func TestHandshakeRefusesMoreConnectionsThanAllowed(t *testing.T) {
	f := newFixture(t)
	f.s.cfg.Limits.Connections = 1

	// An open connection that has not authenticated yet holds the only place.
	idle := f.connect(testutil.PublicOrigin)
	resp, body := f.handshake(testutil.PublicOrigin)
	wantStatus(t, resp, body, http.StatusServiceUnavailable)
	if resp.Header.Get("Retry-After") == "" {
		t.Fatal("a refused connection says nothing about when to try again")
	}

	// The place comes free when a connection ends. The server may need a
	// moment to notice, so this is polled.
	_ = idle.ws.CloseNow()
	deadline := time.Now().Add(soon)
	for {
		resp, _ = f.handshake(testutil.PublicOrigin)
		if resp.StatusCode == http.StatusSwitchingProtocols {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("a closed connection's place did not come free: %d", resp.StatusCode)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
