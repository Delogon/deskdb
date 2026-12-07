package tlsserve

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/acme"

	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/secrets/secretstest"
	"github.com/Delogon/deskdb/internal/testutil"
)

// These tests run against Pebble, Let's Encrypt's ACME test server. It is a
// development tool, not a dependency: install it with
//
//	go install github.com/letsencrypt/pebble/v2/cmd/pebble@latest
//
// or point DESKDB_TEST_PEBBLE at the binary. Without it the tests skip.
//
// Pebble runs with PEBBLE_VA_ALWAYS_VALID: it does not connect back to
// validate the TLS-ALPN-01 challenge, because a test host has no DNS name the
// CA could resolve to itself. The challenge responder is autocert's own code
// (covered by its tests); what is tested here is the account, the order, the
// issued chain, and the sealed cache.
func pebbleBinary(t *testing.T) string {
	t.Helper()
	if p := os.Getenv("DESKDB_TEST_PEBBLE"); p != "" {
		return p
	}
	if p, err := exec.LookPath("pebble"); err == nil {
		return p
	}
	if home, err := os.UserHomeDir(); err == nil {
		p := filepath.Join(home, "go", "bin", "pebble")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	t.Skip("pebble is not installed (go install github.com/letsencrypt/pebble/v2/cmd/pebble@latest); skipping ACME tests")
	return ""
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}

type pebble struct {
	dirURL string
	client *http.Client
	cmd    *exec.Cmd
}

func startPebble(t *testing.T, tlsPort int) *pebble {
	t.Helper()
	bin := pebbleBinary(t)
	dir := t.TempDir()
	// Pebble's own HTTPS certificate, trusted by the test's ACME client only.
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "pebble"},
		DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, IsCA: true,
	}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	keyDER, _ := x509.MarshalECPrivateKey(key)
	certPath, keyPath := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	_ = os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	_ = os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600)

	acmePort, mgmtPort := freePort(t), freePort(t)
	cfg, _ := json.Marshal(map[string]any{"pebble": map[string]any{
		"listenAddress": fmt.Sprintf("127.0.0.1:%d", acmePort), "managementListenAddress": fmt.Sprintf("127.0.0.1:%d", mgmtPort),
		"certificate": certPath, "privateKey": keyPath,
		"httpPort": freePort(t), "tlsPort": tlsPort, "ocspResponderURL": "",
		"externalAccountBindingRequired": false,
	}})
	cfgPath := filepath.Join(dir, "pebble.json")
	_ = os.WriteFile(cfgPath, cfg, 0o600)

	out := &syncBuffer{}
	cmd := exec.Command(bin, "-config", cfgPath)
	cmd.Env = append(os.Environ(), "PEBBLE_VA_NOSLEEP=1", "PEBBLE_VA_ALWAYS_VALID=1", "PEBBLE_WFE_NONCEREJECT=0")
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
		if t.Failed() {
			t.Logf("pebble output:\n%s", out.String())
		}
	})
	pool := x509.NewCertPool()
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool.AddCert(parsed)
	hc := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	p := &pebble{dirURL: fmt.Sprintf("https://localhost:%d/dir", acmePort), client: hc, cmd: cmd}
	testutil.Eventually(t, 5*time.Second, "pebble to answer", func() bool {
		resp, err := hc.Get(p.dirURL)
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == 200
	})
	return p
}

func TestAutoModeObtainsAndCachesACertificateFromPebble(t *testing.T) {
	tlsAddr := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	tlsPort := strings.Split(tlsAddr, ":")[1]
	var port int
	_, _ = fmt.Sscan(tlsPort, &port)
	p := startPebble(t, port)

	dataDir := t.TempDir()
	keyring := secretstest.RandomKeyring(t)
	fa := &fakeAlerts{}
	newServer := func(acmeURL string) *Server {
		s, err := New(Options{
			Config: kernel.TLSConfig{Mode: kernel.TLSAuto, Addr: tlsAddr, Email: "admin@example.org"},
			Origin: "https://db.example.org", DataDir: dataDir, Keyring: keyring, Alerts: fa,
			ACMEClient: &acme.Client{DirectoryURL: acmeURL, HTTPClient: p.client},
			CheckEvery: time.Hour,
		})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}

	s := newServer(p.dirURL)
	ln, err := s.Listen()
	if err != nil {
		t.Fatal(err)
	}
	srv := s.HTTPServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) }))
	go func() { _ = srv.Serve(ln) }()
	ctx, cancel := context.WithCancel(context.Background())
	s.Start(ctx)
	waitFor2(t, 40*time.Second, func() bool { return s.Status(context.Background()).HasCert })
	st := s.Status(context.Background())
	if st.NotAfter.Before(time.Now().Add(24 * time.Hour)) {
		t.Errorf("certificate expires %v", st.NotAfter)
	}
	if !strings.Contains(st.Issuer, "Pebble") {
		t.Errorf("issuer %q", st.Issuer)
	}
	// A browser-like client gets the issued certificate.
	conn, err := (&tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true, ServerName: "db.example.org"}}).DialContext(context.Background(), "tcp", tlsAddr)
	if err != nil {
		t.Fatal(err)
	}
	leaf := conn.(*tls.Conn).ConnectionState().PeerCertificates[0]
	_ = conn.Close()
	if !strings.Contains(leaf.Issuer.CommonName, "Pebble") || !leaf.NotAfter.Equal(st.NotAfter) {
		t.Errorf("served certificate %v / %v", leaf.Issuer, leaf.NotAfter)
	}
	// Nothing is in plain text and every file is 0600.
	cacheDir := joinDir(dataDir)
	entries, _ := os.ReadDir(cacheDir)
	if len(entries) < 2 { // the account key and the certificate
		t.Errorf("cache holds %d entries", len(entries))
	}
	for _, e := range entries {
		info, _ := e.Info()
		raw, _ := os.ReadFile(filepath.Join(cacheDir, e.Name()))
		if info.Mode().Perm() != 0o600 || bytes.Contains(raw, []byte("PRIVATE KEY")) || bytes.Contains(raw, []byte("BEGIN CERTIFICATE")) {
			t.Errorf("%s: mode %v, sealed=%v", e.Name(), info.Mode().Perm(), !bytes.Contains(raw, []byte("PRIVATE KEY")))
		}
	}
	if _, open := fa.raised[AlertKey]; open {
		t.Error("an alert for a fresh certificate")
	}
	cancel()
	_ = srv.Close()

	// A restart takes the certificate from the sealed cache: the CA is not asked.
	s2 := newServer("https://127.0.0.1:1/dir")
	if got := s2.Status(context.Background()); !got.HasCert || !got.NotAfter.Equal(st.NotAfter) {
		t.Errorf("after restart: %+v", got)
	}
	ln2, err := s2.Listen()
	if err != nil {
		t.Fatal(err)
	}
	srv2 := s2.HTTPServer(http.NotFoundHandler())
	go func() { _ = srv2.Serve(ln2) }()
	defer func() { _ = srv2.Close() }()
	conn, err = (&tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true, ServerName: "db.example.org"}}).DialContext(context.Background(), "tcp", tlsAddr)
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	if conn.(*tls.Conn).ConnectionState().PeerCertificates[0].NotAfter.Equal(st.NotAfter) == false {
		t.Error("restart served another certificate")
	}
	_ = conn.Close()
}

func waitFor2(t *testing.T, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("condition not reached in time")
}

// syncBuffer is a bytes.Buffer that the exec package's copying goroutine and
// the test may use at once.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
