package outbound

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/tlsseen"
)

// M5-S15: a client made with ForClass records the key exchange of its
// handshakes under the class, and the class's policy applies.
func TestForClassRecordsAndEnforces(t *testing.T) {
	newServer := func(groups []tls.CurveID) (*httptest.Server, *x509.CertPool) {
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
		srv.TLS = &tls.Config{CurvePreferences: groups, MinVersion: tls.VersionTLS13}
		srv.StartTLS()
		t.Cleanup(srv.Close)
		pool := x509.NewCertPool()
		pool.AddCert(srv.Certificate())
		return srv, pool
	}
	trust := func(c *Client, pool *x509.CertPool) {
		c.Transport.(*limitTransport).next.(*http.Transport).TLSClientConfig.RootCAs = pool
	}
	base := New(Config{Allow: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}})
	hybrid, pool := newServer(nil)
	classical, classicalPool := newServer([]tls.CurveID{tls.X25519})

	wh := base.ForClass(tlsseen.ClassWebhook)
	if wh != base.ForClass(tlsseen.ClassWebhook) || wh == base.ForClass(tlsseen.ClassAutomation) {
		t.Fatal("ForClass must return one client per class")
	}
	if (*Client)(nil).ForClass("x") != nil {
		t.Fatal("a nil client has no classes")
	}
	trust(wh, pool)
	resp, err := wh.Get(hybrid.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	auto := base.ForClass(tlsseen.ClassAutomation)
	trust(auto, classicalPool)
	resp, err = auto.Get(classical.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	seen := map[string]tlsseen.Observation{}
	for _, o := range tlsseen.Default.Snapshot() {
		seen[o.Class] = o
	}
	if o := seen[tlsseen.ClassWebhook]; !o.Hybrid || o.Group != "X25519MLKEM768" {
		t.Fatalf("webhook: %+v", o)
	}
	if o := seen[tlsseen.ClassAutomation]; o.Hybrid || o.Group != "x25519" {
		t.Fatalf("automation: %+v", o)
	}

	tlsseen.Default.SetRequire(tlsseen.ClassAutomation, func() bool { return true })
	t.Cleanup(func() { tlsseen.Default.SetRequire(tlsseen.ClassAutomation, nil) })
	auto.CloseIdleConnections()
	_, err = auto.Get(classical.URL)
	if err == nil || !strings.Contains(err.Error(), `"tls.require_hybrid.automation"`) {
		t.Fatalf("a classical server with the policy on: %v", err)
	}
	// The policy of one class does not touch another.
	resp, err = wh.Get(hybrid.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
}
