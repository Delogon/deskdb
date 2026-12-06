package tlsseen

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// server starts a TLS server offering the given groups (nil: Go's defaults,
// which start with the hybrid group) and returns its address and a client
// config that trusts it.
func server(t *testing.T, groups []tls.CurveID) (addr string, cfg *tls.Config) {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	srv.TLS = &tls.Config{CurvePreferences: groups, MinVersion: tls.VersionTLS13}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return srv.Listener.Addr().String(), &tls.Config{RootCAs: pool, ServerName: "example.com", MinVersion: tls.VersionTLS12}
}

func dial(t *testing.T, addr string, cfg *tls.Config) error {
	t.Helper()
	d := tls.Dialer{Config: cfg, NetDialer: &net.Dialer{Timeout: 5 * time.Second}}
	c, err := d.DialContext(context.Background(), "tcp", addr)
	if err != nil {
		return err
	}
	return c.Close()
}

// The test certificate of httptest is for example.com.

func TestRecordsHybridAndClassical(t *testing.T) {
	r := New()
	hybridAddr, hybridCfg := server(t, nil)
	classicAddr, classicCfg := server(t, []tls.CurveID{tls.X25519})

	if err := dial(t, hybridAddr, r.Config(ClassSMTP, hybridCfg)); err != nil {
		t.Fatal(err)
	}
	if err := dial(t, classicAddr, r.Config(ClassBackupS3, classicCfg)); err != nil {
		t.Fatal(err)
	}
	got := map[string]Observation{}
	for _, o := range r.Snapshot() {
		got[o.Class] = o
	}
	if o := got[ClassSMTP]; !o.Hybrid || o.Group != "X25519MLKEM768" || o.Transport != TransportTLS || o.Destination != "example.com" {
		t.Fatalf("hybrid server: %+v", o)
	}
	if o := got[ClassBackupS3]; o.Hybrid || o.Group != "x25519" {
		t.Fatalf("classical server: %+v", o)
	}
}

func TestRequireHybridFailsClosed(t *testing.T) {
	r := New()
	hybridAddr, hybridCfg := server(t, nil)
	classicAddr, classicCfg := server(t, []tls.CurveID{tls.X25519})
	r.SetRequire(ClassSMTP, func() bool { return true })

	if err := dial(t, hybridAddr, r.Config(ClassSMTP, hybridCfg)); err != nil {
		t.Fatalf("a hybrid server must pass: %v", err)
	}
	err := dial(t, classicAddr, r.Config(ClassSMTP, classicCfg))
	if err == nil {
		t.Fatal("a classical server was accepted with require_hybrid on")
	}
	if !IsRequireError(err) || !strings.Contains(err.Error(), `"tls.require_hybrid.smtp"`) {
		t.Fatalf("the error does not name the setting: %v", err)
	}
	// Another class is not affected, and the refusal is remembered.
	if err := dial(t, classicAddr, r.Config(ClassBackupS3, classicCfg)); err != nil {
		t.Fatalf("a class without the policy: %v", err)
	}
	for _, o := range r.Snapshot() {
		if o.Class == ClassSMTP && (o.RefusedAt == nil || o.RefusedGroup != "x25519") {
			t.Fatalf("the refusal was not recorded: %+v", o)
		}
	}
	// Turned off, the same server passes.
	r.SetRequire(ClassSMTP, nil)
	if err := dial(t, classicAddr, r.Config(ClassSMTP, classicCfg)); err != nil {
		t.Fatalf("with the policy off: %v", err)
	}
}

func TestConfigKeepsBaseVerifyAndCurves(t *testing.T) {
	r := New()
	addr, cfg := server(t, nil)
	boom := errors.New("base check failed")
	cfg.VerifyConnection = func(tls.ConnectionState) error { return boom }
	if err := dial(t, addr, r.Config(ClassSSO, cfg)); !errors.Is(err, boom) {
		t.Fatalf("the base VerifyConnection did not run first: %v", err)
	}
	out := r.Config(ClassSSO, nil)
	if out.CurvePreferences != nil {
		t.Fatal("Config must not restrict the groups")
	}
}

type memStore struct {
	mu    sync.Mutex
	saved []Observation
}

func (m *memStore) Save(_ context.Context, o Observation, _ bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.saved = append(m.saved, o)
	return nil
}

func (m *memStore) n() int { m.mu.Lock(); defer m.mu.Unlock(); return len(m.saved) }

func TestPersistenceIsThrottled(t *testing.T) {
	r := New()
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	r.SetClock(func() time.Time { return now })
	st := &memStore{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.Start(ctx, st, nil)
	addr, cfg := server(t, nil)
	c := r.Config(ClassUpdate, cfg)
	for range 20 {
		if err := dial(t, addr, c); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(want int) {
		t.Helper()
		for range 200 {
			if st.n() == want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("saved %d, want %d", st.n(), want)
	}
	wait(1) // twenty connections, one write
	now = now.Add(30 * time.Minute)
	_ = dial(t, addr, c)
	time.Sleep(50 * time.Millisecond)
	if st.n() != 1 {
		t.Fatalf("a write within the hour: %d", st.n())
	}
	now = now.Add(31 * time.Minute)
	_ = dial(t, addr, c)
	wait(2)
}

func TestSSHAndLocalTransports(t *testing.T) {
	r := New()
	r.SetRequire(ClassBackupSFTP, func() bool { return true })
	if err := r.RecordSSH(ClassBackupSFTP, "host", "mlkem768x25519-sha256"); err != nil {
		t.Fatal(err)
	}
	err := r.RecordSSH(ClassBackupSFTP, "other", "curve25519-sha256")
	if !IsRequireError(err) || !strings.Contains(err.Error(), "tls.require_hybrid.backup_sftp") {
		t.Fatalf("classical ssh kex: %v", err)
	}
	r.RecordUnix(ClassDatabase, "/var/run/postgresql")
	var unix bool
	for _, o := range r.Snapshot() {
		if o.Class == ClassDatabase && o.Transport == TransportUnix && !o.Hybrid {
			unix = true
		}
	}
	if !unix {
		t.Fatal("unix socket not recorded")
	}
}

func TestTraceCapturesGroupOfDelivery(t *testing.T) {
	addr, cfg := server(t, []tls.CurveID{tls.X25519})
	ctx, cap := Trace(context.Background())
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: cfg}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+addr+"/", nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if cap.Group() != "x25519" {
		t.Fatalf("group = %q", cap.Group())
	}
	var none *Capture
	if none.Group() != "" {
		t.Fatal("nil capture")
	}
}
