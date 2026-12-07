package tlsserve

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/acme/autocert"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/secrets/secretstest"
	"github.com/Delogon/deskdb/internal/testutil"
)

func TestSealedCacheSealsAndRestricts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "acme")
	k := secretstest.RandomKeyring(t)
	c, err := NewSealedCache(dir, k)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := c.Get(ctx, "db.example.org"); !errors.Is(err, autocert.ErrCacheMiss) {
		t.Fatalf("empty cache: %v", err)
	}
	secret := []byte("-----BEGIN EC PRIVATE KEY-----\nverysecret")
	for _, key := range []string{"db.example.org", "db.example.org+rsa", "acme_account+key", "../../evil"} {
		if err := c.Put(ctx, key, secret); err != nil {
			t.Fatal(err)
		}
		got, err := c.Get(ctx, key)
		if err != nil || string(got) != string(secret) {
			t.Fatalf("%s: %q %v", key, got, err)
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 4 {
		t.Fatalf("expected 4 files inside the directory, got %d", len(entries))
	}
	for _, e := range entries {
		info, _ := e.Info()
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %v, want 0600", e.Name(), info.Mode().Perm())
		}
		raw, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		if strings.Contains(string(raw), "verysecret") {
			t.Errorf("%s holds the key in plain text", e.Name())
		}
	}
	if st, _ := os.Stat(dir); st.Mode().Perm() != 0o700 {
		t.Errorf("directory mode %v, want 0700", st.Mode().Perm())
	}
	// A different instance key cannot open it: a miss, so the CA is asked again.
	other, _ := NewSealedCache(dir, secretstest.RandomKeyring(t))
	if _, err := other.Get(ctx, "db.example.org"); !errors.Is(err, autocert.ErrCacheMiss) {
		t.Errorf("wrong key: %v", err)
	}
	// An entry is bound to its name: a copied file is not accepted under another.
	raw, _ := os.ReadFile(filepath.Join(dir, fileName("db.example.org")))
	_ = os.WriteFile(filepath.Join(dir, fileName("other.example.org")), raw, 0o600)
	if _, err := c.Get(ctx, "other.example.org"); !errors.Is(err, autocert.ErrCacheMiss) {
		t.Errorf("moved entry: %v", err)
	}
	if err := c.Delete(ctx, "db.example.org"); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, "db.example.org"); err != nil {
		t.Fatalf("deleting twice: %v", err)
	}
	if _, err := c.Get(ctx, "db.example.org"); !errors.Is(err, autocert.ErrCacheMiss) {
		t.Errorf("after delete: %v", err)
	}
	if _, err := NewSealedCache(dir, nil); err == nil {
		t.Error("a cache without the instance key must be refused")
	}
	if _, err := os.Stat(filepath.Join(dir, "..", "evil")); !errors.Is(err, fs.ErrNotExist) {
		t.Error("a key escaped the directory")
	}
}

type fileServer struct {
	srv    *Server
	addr   string
	dir    string
	cert   string
	key    string
	alerts *fakeAlerts
}

// startFileServer serves a handler over file-mode HTTPS on a random port.
func startFileServer(t *testing.T, notAfter time.Time, h http.Handler, mut func(*Options)) *fileServer {
	t.Helper()
	dir := t.TempDir()
	cert, key, _ := writeCert(t, dir, "db.example.org", notAfter)
	fa := &fakeAlerts{}
	o := Options{
		Config: kernel.TLSConfig{Mode: kernel.TLSFile, Addr: "127.0.0.1:0", CertFile: cert, KeyFile: key},
		Origin: "https://db.example.org", DataDir: dir, Alerts: fa,
		ReloadEvery: 20 * time.Millisecond, CheckEvery: 50 * time.Millisecond,
	}
	if mut != nil {
		mut(&o)
	}
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := s.Listen()
	if err != nil {
		t.Fatal(err)
	}
	srv := s.HTTPServer(h)
	go func() { _ = srv.Serve(ln) }()
	ctx, cancel := context.WithCancel(context.Background())
	s.Start(ctx)
	t.Cleanup(func() { cancel(); _ = srv.Close() })
	return &fileServer{srv: s, addr: ln.Addr().String(), dir: dir, cert: cert, key: key, alerts: fa}
}

func (f *fileServer) dial(t *testing.T, cfg *tls.Config) (*tls.Conn, error) {
	t.Helper()
	cfg.InsecureSkipVerify = true // a self-signed test certificate; the tests compare it themselves
	cfg.ServerName = "db.example.org"
	d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: 3 * time.Second}, Config: cfg}
	c, err := d.DialContext(context.Background(), "tcp", f.addr)
	if err != nil {
		return nil, err
	}
	return c.(*tls.Conn), nil
}

func TestFileModeServesHTTPSWithTLS12Minimum(t *testing.T) {
	resetGroups()
	f := startFileServer(t, time.Now().Add(90*24*time.Hour), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "hello "+r.Proto)
	}), nil)
	// TLS 1.2 works, 1.1 does not.
	c, err := f.dial(t, &tls.Config{MaxVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatalf("TLS 1.2 client refused: %v", err)
	}
	if c.ConnectionState().Version != tls.VersionTLS12 {
		t.Errorf("version %x", c.ConnectionState().Version)
	}
	_ = c.Close()
	if _, err := f.dial(t, &tls.Config{MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS11}); err == nil {
		t.Error("a TLS 1.1 client was accepted")
	}
	// A normal HTTP client gets the page over HTTP/2.
	client := &http.Client{Transport: &http.Transport{
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: true, ServerName: "db.example.org"},
		ForceAttemptHTTP2: true,
	}}
	resp, err := client.Get("https://" + f.addr + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "hello HTTP/2.0" {
		t.Errorf("body %q", body)
	}
}

func TestNegotiatedGroupsAreCounted(t *testing.T) {
	resetGroups()
	f := startFileServer(t, time.Now().Add(90*24*time.Hour), http.NotFoundHandler(), nil)

	c, err := f.dial(t, &tls.Config{}) // Go's defaults offer the hybrid group first
	if err != nil {
		t.Fatal(err)
	}
	if got := c.ConnectionState().CurveID; got != tls.X25519MLKEM768 {
		t.Errorf("default client negotiated %s, want X25519MLKEM768", GroupName(got))
	}
	_ = c.Close()
	for i := 0; i < 2; i++ {
		c, err = f.dial(t, &tls.Config{CurvePreferences: []tls.CurveID{tls.X25519}})
		if err != nil {
			t.Fatal(err)
		}
		_ = c.Close()
	}
	// A client that offers only classical curves is not locked out; P-256 too.
	c, err = f.dial(t, &tls.Config{CurvePreferences: []tls.CurveID{tls.CurveP256}})
	if err != nil {
		t.Fatalf("P-256-only client: %v", err)
	}
	_ = c.Close()

	// The server may count after the client returns.
	deadline := time.Now().Add(2 * time.Second)
	var got map[string]GroupCount
	for time.Now().Before(deadline) {
		got = map[string]GroupCount{}
		var total int64
		for _, g := range Groups() {
			got[g.Name] = g
			total += g.Count
		}
		// All four handshakes, not just the three groups: the second
		// x25519 one may be counted after the others.
		if total == 4 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got["X25519MLKEM768"].Count != 1 || !got["X25519MLKEM768"].Hybrid {
		t.Errorf("hybrid: %+v", got)
	}
	if got["x25519"].Count != 2 || got["x25519"].Hybrid {
		t.Errorf("x25519: %+v", got)
	}
	if got["secp256r1"].Count != 1 {
		t.Errorf("p256: %+v", got)
	}
	if g := Groups(); len(g) == 0 || g[0].Name != "x25519" {
		t.Errorf("most used first: %+v", g)
	}
}

func TestFileModeReloadsChangedFilesAndKeepsOldOnError(t *testing.T) {
	f := startFileServer(t, time.Now().Add(90*24*time.Hour), http.NotFoundHandler(), nil)
	serial := func() string {
		c, err := f.dial(t, &tls.Config{})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		return c.ConnectionState().PeerCertificates[0].SerialNumber.String()
	}
	first := serial()
	_, _, want := writeCert(t, f.dir, "db.example.org", time.Now().Add(120*24*time.Hour))
	testutil.Eventually(t, 5*time.Second, "the new certificate", func() bool { return serial() != first })
	if got := serial(); got != itoa(want) {
		t.Errorf("serving serial %s, want %d", got, want)
	}
	// Garbage in the files: the previous certificate stays.
	current := serial()
	if err := os.WriteFile(f.cert, []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, 5*time.Second, "the broken file to be reported", func() bool { return f.srv.Status(context.Background()).LastError != "" })
	if got := serial(); got != current {
		t.Errorf("a broken file replaced the certificate: %s", got)
	}
	// And a good renewal afterwards recovers.
	_, _, want = writeCert(t, f.dir, "db.example.org", time.Now().Add(150*24*time.Hour))
	testutil.Eventually(t, 5*time.Second, "the renewed certificate", func() bool { return serial() == itoa(want) })
	if e := f.srv.Status(context.Background()).LastError; e != "" {
		t.Errorf("error stayed: %s", e)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestFileModeRefusesBrokenFilesAtStart(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "c"), []byte("x"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "k"), []byte("x"), 0o600)
	_, err := New(Options{Config: kernel.TLSConfig{Mode: kernel.TLSFile, Addr: ":0", CertFile: filepath.Join(dir, "c"), KeyFile: filepath.Join(dir, "k")},
		Origin: "https://db.example.org"})
	if err == nil {
		t.Fatal("broken certificate files must stop the start")
	}
	if _, err := New(Options{Config: kernel.TLSConfig{Mode: kernel.TLSOff}, Origin: "https://x.example"}); err == nil {
		t.Error("New with TLS off must fail")
	}
	if _, err := New(Options{Config: kernel.TLSConfig{Mode: kernel.TLSAuto}, Origin: "http://x.example", DataDir: dir, Keyring: secretstest.RandomKeyring(t)}); err == nil {
		t.Error("an http origin must be refused")
	}
	if _, err := New(Options{Config: kernel.TLSConfig{Mode: kernel.TLSAuto}, Origin: "https://x.example.org", DataDir: dir}); err == nil {
		t.Error("auto mode without the instance key must be refused")
	}
}

func TestExpiryAlert(t *testing.T) {
	// 10 days left: raised, and critical only under 7.
	f := startFileServer(t, time.Now().Add(10*24*time.Hour), http.NotFoundHandler(), nil)
	testutil.Eventually(t, 5*time.Second, "the expiry warning", func() bool {
		f.alerts.mu.Lock()
		defer f.alerts.mu.Unlock()
		return f.alerts.raised[AlertKey] == alerts.SeverityWarning
	})
	// Replaced by a good one: cleared.
	writeCert(t, f.dir, "db.example.org", time.Now().Add(80*24*time.Hour))
	testutil.Eventually(t, 5*time.Second, "the alert to clear", func() bool {
		f.alerts.mu.Lock()
		defer f.alerts.mu.Unlock()
		_, open := f.alerts.raised[AlertKey]
		return !open && f.alerts.clears > 0
	})
	// 30 days left: no alert.
	g := startFileServer(t, time.Now().Add(30*24*time.Hour), http.NotFoundHandler(), nil)
	time.Sleep(200 * time.Millisecond)
	g.alerts.mu.Lock()
	defer g.alerts.mu.Unlock()
	if _, open := g.alerts.raised[AlertKey]; open {
		t.Error("an alert for a certificate with 30 days left")
	}
	// 3 days left: critical.
	h := startFileServer(t, time.Now().Add(3*24*time.Hour), http.NotFoundHandler(), nil)
	testutil.Eventually(t, 5*time.Second, "the critical alert", func() bool {
		h.alerts.mu.Lock()
		defer h.alerts.mu.Unlock()
		return h.alerts.raised[AlertKey] == alerts.SeverityCritical
	})
}

func TestPlainListenerRedirectsAndKeepsHealthEndpoints(t *testing.T) {
	s, err := New(Options{Config: kernel.TLSConfig{Mode: kernel.TLSAuto, Addr: ":0"}, Origin: "https://db.example.org:8443",
		DataDir: t.TempDir(), Keyring: secretstest.RandomKeyring(t)})
	if err != nil {
		t.Fatal(err)
	}
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "app:"+r.URL.Path) })
	h := s.PlainHandler(app)
	cases := []struct {
		method, target, host string
		status               int
		location, body       string
	}{
		{"GET", "/", "evil.example", 308, "https://db.example.org:8443/", ""},
		{"GET", "/tables/1?x=a%20b", "db.example.org", 308, "https://db.example.org:8443/tables/1?x=a%20b", ""},
		{"POST", "/api/v1/sessions", "db.example.org", 308, "https://db.example.org:8443/api/v1/sessions", ""},
		{"GET", "//evil.example/x", "db.example.org", 308, "https://db.example.org:8443//evil.example/x", ""},
		{"GET", "/metrics", "db.example.org", 308, "https://db.example.org:8443/metrics", ""},
		{"GET", "/healthz", "localhost", 200, "", "app:/healthz"},
		{"GET", "/readyz", "localhost", 200, "", "app:/readyz"},
	}
	for _, c := range cases {
		req := httptest.NewRequest(c.method, "http://"+c.host+c.target, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.status || rec.Header().Get("Location") != strings.SplitN(c.location, "#", 2)[0] || (c.body != "" && rec.Body.String() != c.body) {
			t.Errorf("%s %s: %d %q %q", c.method, c.target, rec.Code, rec.Header().Get("Location"), rec.Body.String())
		}
		if rec.Header().Get("Strict-Transport-Security") != "" {
			t.Errorf("%s: HSTS must not be sent over plain HTTP", c.target)
		}
	}
}

func TestProxyHeadersAreIgnoredWithoutTrustedProxies(t *testing.T) {
	var gotIP string
	app := httpx.RequestID(httpx.ClientIP(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotIP = httpx.Info(r).ClientIP
	})))
	f := startFileServer(t, time.Now().Add(90*24*time.Hour), app, nil)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: "db.example.org"}}}
	req, _ := http.NewRequest("GET", "https://"+f.addr+"/", nil)
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	req.Header.Set("X-Forwarded-Proto", "http")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if gotIP != "127.0.0.1" {
		t.Errorf("client address %q: X-Forwarded-For was believed", gotIP)
	}
}

func TestAutoModeRaisesTheAlertWhenRenewalDoesNotHappen(t *testing.T) {
	dir := t.TempDir()
	certPath, keyPath, _ := writeCert(t, dir, "db.example.org", time.Now().Add(10*24*time.Hour))
	certPEM, _ := os.ReadFile(certPath)
	keyPEM, _ := os.ReadFile(keyPath)
	keyring := secretstest.RandomKeyring(t)
	cache, err := NewSealedCache(joinDir(dir), keyring)
	if err != nil {
		t.Fatal(err)
	}
	// autocert's cache entry: the private key, then the chain.
	if err := cache.Put(context.Background(), "db.example.org", append(keyPEM, certPEM...)); err != nil {
		t.Fatal(err)
	}
	fa := &fakeAlerts{}
	s, err := New(Options{
		Config: kernel.TLSConfig{Mode: kernel.TLSAuto, Addr: "127.0.0.1:0", ACMEURL: "https://127.0.0.1:1/dir"},
		Origin: "https://db.example.org", DataDir: dir, Keyring: keyring, Alerts: fa,
	})
	if err != nil {
		t.Fatal(err)
	}
	s.CheckNow(context.Background())
	fa.mu.Lock()
	defer fa.mu.Unlock()
	if fa.raised[AlertKey] != alerts.SeverityWarning {
		t.Fatalf("raised: %v", fa.raised)
	}
	if fa.args[AlertKey]["days"] != 9 && fa.args[AlertKey]["days"] != 10 {
		t.Errorf("args %v", fa.args[AlertKey])
	}
	st := s.Status(context.Background())
	if !st.HasCert || st.Host != "db.example.org" {
		t.Errorf("status %+v", st)
	}
}
