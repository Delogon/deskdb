package httpx

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"
)

// SchemeStats counts how requests arrived, as the server sees them after
// proxy handling (#88): over TLS directly, or announced as HTTPS by a trusted
// proxy's X-Forwarded-Proto, versus plain HTTP. The setup scorecard reads it
// to tell whether the proxy is configured correctly instead of guessing.
// The counters are in memory and start at zero with the process.
type SchemeStats struct {
	https, http         atomic.Int64
	lastHTTPS, lastHTTP atomic.Int64 // unix seconds of the latest request
}

// SchemeSnapshot is a read of SchemeStats.
type SchemeSnapshot struct {
	HTTPS, HTTP         int64
	LastHTTPS, LastHTTP time.Time
}

// Snapshot returns the counters.
func (s *SchemeStats) Snapshot() SchemeSnapshot {
	at := func(v int64) time.Time {
		if v == 0 {
			return time.Time{}
		}
		return time.Unix(v, 0)
	}
	return SchemeSnapshot{
		HTTPS: s.https.Load(), HTTP: s.http.Load(),
		LastHTTPS: at(s.lastHTTPS.Load()), LastHTTP: at(s.lastHTTP.Load()),
	}
}

// Record counts one request. The probe endpoints are skipped: they are called from the machine itself and
// say nothing about the public path.
func (s *SchemeStats) Record(r *http.Request, trusted []netip.Prefix) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, perr := netip.ParseAddr(host)
	if perr == nil {
		peer = peer.Unmap()
	}
	switch r.URL.Path {
	case "/healthz", "/readyz", "/metrics":
		return
	}
	secure := r.TLS != nil
	if !secure && perr == nil && isTrusted(peer, trusted) {
		values := r.Header.Values("X-Forwarded-Proto")
		if len(values) > 0 {
			last := values[len(values)-1]
			if i := strings.LastIndex(last, ","); i >= 0 {
				last = last[i+1:]
			}
			secure = strings.EqualFold(strings.TrimSpace(last), "https")
		}
	}
	now := time.Now().Unix()
	if secure {
		s.https.Add(1)
		s.lastHTTPS.Store(now)
		return
	}
	s.http.Add(1)
	s.lastHTTP.Store(now)
}

// Observe is the middleware that records every request.
func (s *SchemeStats) Observe(trusted []netip.Prefix) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.Record(r, trusted)
			next.ServeHTTP(w, r)
		})
	}
}
