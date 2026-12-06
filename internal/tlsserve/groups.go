package tlsserve

import (
	"crypto/tls"
	"fmt"
	"slices"
	"sync"
	"time"
)

// GroupCount is how many connections negotiated one key exchange group
// ("curve" in crypto/tls) since the process started.
type GroupCount struct {
	ID    tls.CurveID `json:"id"`
	Name  string      `json:"name"`
	Count int64       `json:"count"`
	// Hybrid is true for post-quantum hybrid groups such as X25519MLKEM768.
	Hybrid bool      `json:"hybrid"`
	Last   time.Time `json:"last"`
}

// groupStats counts negotiated groups. It is the source for the
// post-quantum status panel (M5-S15): read it with Groups.
type groupStats struct {
	mu     sync.Mutex
	counts map[tls.CurveID]*GroupCount
}

var stats = &groupStats{counts: map[tls.CurveID]*GroupCount{}}

// GroupName is the IANA name of a group, or its number when unknown.
func GroupName(id tls.CurveID) string {
	switch id {
	case 0:
		return "none (resumed session or TLS 1.2 without ECDHE group)"
	case tls.CurveP256:
		return "secp256r1"
	case tls.CurveP384:
		return "secp384r1"
	case tls.CurveP521:
		return "secp521r1"
	case tls.X25519:
		return "x25519"
	case tls.X25519MLKEM768:
		return "X25519MLKEM768"
	case tls.SecP256r1MLKEM768:
		return "SecP256r1MLKEM768"
	case tls.SecP384r1MLKEM1024:
		return "SecP384r1MLKEM1024"
	case tls.MLKEM1024:
		return "MLKEM1024"
	}
	return fmt.Sprintf("0x%04x", uint16(id))
}

// IsHybrid reports whether the group is a post-quantum hybrid (or pure
// ML-KEM) key exchange.
func IsHybrid(id tls.CurveID) bool {
	switch id {
	case tls.X25519MLKEM768, tls.SecP256r1MLKEM768, tls.SecP384r1MLKEM1024, tls.MLKEM1024:
		return true
	}
	return false
}

func (g *groupStats) observe(cs tls.ConnectionState) {
	if cs.NegotiatedProtocol == "acme-tls/1" {
		return // the CA validating a challenge says nothing about users
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	c := g.counts[cs.CurveID]
	if c == nil {
		c = &GroupCount{ID: cs.CurveID, Name: GroupName(cs.CurveID), Hybrid: IsHybrid(cs.CurveID)}
		g.counts[cs.CurveID] = c
	}
	c.Count++
	c.Last = time.Now()
}

// Groups returns the negotiated groups of connections accepted by the
// built-in HTTPS listener since the process started, most used first. It is
// empty when the listener is off (a reverse proxy terminates TLS then).
func Groups() []GroupCount {
	stats.mu.Lock()
	defer stats.mu.Unlock()
	out := make([]GroupCount, 0, len(stats.counts))
	for _, c := range stats.counts {
		out = append(out, *c)
	}
	slices.SortFunc(out, func(a, b GroupCount) int {
		if a.Count != b.Count {
			return int(b.Count - a.Count)
		}
		return int(a.ID) - int(b.ID)
	})
	return out
}

// resetGroups is for tests.
func resetGroups() {
	stats.mu.Lock()
	defer stats.mu.Unlock()
	stats.counts = map[tls.CurveID]*GroupCount{}
}
