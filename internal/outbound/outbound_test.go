package outbound

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var loopback = []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}

// fakeResolver answers from a function, so a test controls each answer.
type fakeResolver struct {
	calls  atomic.Int32
	answer func(call int) []netip.Addr
}

func (r *fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	n := int(r.calls.Add(1))
	if !strings.HasSuffix(host, ".example") {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	return r.answer(n), nil
}

func addrs(s ...string) []netip.Addr {
	out := make([]netip.Addr, len(s))
	for i, a := range s {
		out[i] = netip.MustParseAddr(a)
	}
	return out
}

func serverPort(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Port()
}

func TestPublic(t *testing.T) {
	cases := map[string]bool{
		"8.8.8.8":                true,
		"1.1.1.1":                true,
		"2606:4700::1111":        true,
		"::ffff:8.8.8.8":         true,
		"64:ff9b::808:808":       true,
		"2002:808:808::1":        true,
		"10.1.2.3":               false,
		"172.16.0.1":             false,
		"192.168.1.1":            false,
		"127.0.0.1":              false,
		"127.1.2.3":              false,
		"0.0.0.0":                false,
		"0.1.2.3":                false,
		"169.254.169.254":        false, // AWS, GCP and Azure metadata
		"100.100.100.200":        false, // Alibaba metadata
		"100.64.0.1":             false,
		"192.0.0.1":              false,
		"198.18.0.1":             false,
		"224.0.0.1":              false,
		"255.255.255.255":        false,
		"::":                     false,
		"::1":                    false,
		"fe80::1":                false,
		"fc00::1":                false,
		"fd00:ec2::254":          false, // AWS metadata over IPv6
		"ff02::1":                false,
		"fec0::1":                false,
		"2001:db8::1":            false,
		"2001::1":                false, // Teredo
		"::ffff:127.0.0.1":       false, // IPv4-mapped loopback
		"::ffff:169.254.169.254": false,
		"::ffff:10.0.0.1":        false,
		"::127.0.0.1":            false, // IPv4-compatible
		"64:ff9b::7f00:1":        false, // NAT64 of 127.0.0.1
		"64:ff9b::a9fe:a9fe":     false, // NAT64 of 169.254.169.254
		"64:ff9b:1::1":           false,
		"2002:7f00:1::1":         false, // 6to4 of 127.0.0.1
		"2002:a00:1::1":          false, // 6to4 of 10.0.0.1
	}
	for in, want := range cases {
		if got := Public(netip.MustParseAddr(in)); got != want {
			t.Errorf("Public(%s) = %v, want %v", in, got, want)
		}
	}
}

func TestBlocksLiteralAddresses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("the server must not be reached")
	}))
	defer srv.Close()
	port := serverPort(t, srv)
	c := New(Config{})
	defer c.Close()

	for _, host := range []string{
		"127.0.0.1", "[::1]", "[::ffff:127.0.0.1]", "[::ffff:7f00:1]", "0.0.0.0",
		"169.254.169.254", "[fe80::1%25lo]", "2130706433", "localhost",
	} {
		_, err := c.Get("http://" + host + ":" + port + "/")
		if err == nil {
			t.Errorf("%s: request succeeded", host)
			continue
		}
		// "localhost" and the decimal form are names, so the system resolver
		// answers them; either way they must not connect.
		if host != "localhost" && host != "2130706433" && !errors.Is(err, ErrBlocked) {
			t.Errorf("%s: err = %v, want ErrBlocked", host, err)
		}
	}
}

func TestAllowListAdmitsPrivateRanges(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()

	c := New(Config{Allow: loopback})
	defer c.Close()
	resp, err := c.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "ok" {
		t.Fatalf("body = %q", body)
	}

	// The allow-list admits exactly what it names.
	if err := c.CheckHost(context.Background(), "127.0.0.2"); !errors.Is(err, ErrBlocked) {
		t.Fatalf("127.0.0.2: err = %v, want ErrBlocked", err)
	}
	if err := c.CheckHost(context.Background(), "::ffff:127.0.0.1"); err != nil {
		t.Fatalf("an IPv4-mapped form of an allowed address: %v", err)
	}
}

func TestNameWithAnyBlockedAnswerIsRefused(t *testing.T) {
	r := &fakeResolver{answer: func(int) []netip.Addr { return addrs("127.0.0.1", "169.254.169.254") }}
	c := New(Config{Allow: loopback, Resolver: r})
	defer c.Close()
	if err := c.CheckHost(context.Background(), "mixed.example"); !errors.Is(err, ErrBlocked) {
		t.Fatalf("err = %v, want ErrBlocked", err)
	}
	r.answer = func(int) []netip.Addr { return addrs("::ffff:10.0.0.1") }
	if err := c.CheckHost(context.Background(), "mapped.example"); !errors.Is(err, ErrBlocked) {
		t.Fatalf("IPv4-mapped private answer: err = %v, want ErrBlocked", err)
	}
	r.answer = func(int) []netip.Addr { return addrs("fd00:ec2::254") }
	if err := c.CheckHost(context.Background(), "v6.example"); !errors.Is(err, ErrBlocked) {
		t.Fatalf("IPv6 metadata answer: err = %v, want ErrBlocked", err)
	}
}

// A rebinding name answers with an allowed address first and a forbidden one
// after. The client must connect to the address it checked, and must check
// again on the next connection.
func TestDNSRebinding(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if !strings.HasPrefix(r.Host, "rebind.example:") {
			t.Errorf("Host = %q", r.Host)
		}
	}))
	defer srv.Close()
	port := serverPort(t, srv)

	r := &fakeResolver{answer: func(call int) []netip.Addr {
		if call == 1 {
			return addrs("127.0.0.1")
		}
		return addrs("169.254.169.254")
	}}
	c := New(Config{Allow: loopback, Resolver: r})
	c.Transport.(*limitTransport).next.(*http.Transport).DisableKeepAlives = true
	defer c.Close()

	resp, err := c.Get("http://rebind.example:" + port + "/")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if got := r.calls.Load(); got != 1 {
		t.Fatalf("the name was resolved %d times for one connection, want 1", got)
	}
	if hits.Load() != 1 {
		t.Fatal("the checked address was not the one connected to")
	}

	// The name now rebinds to the metadata address.
	if _, err := c.Get("http://rebind.example:" + port + "/"); !errors.Is(err, ErrBlocked) {
		t.Fatalf("second request: err = %v, want ErrBlocked", err)
	}
	if hits.Load() != 1 {
		t.Fatal("the rebound request reached a server")
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	var followed atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("/start", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	})
	mux.HandleFunc("/local", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/target", http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("/target", func(http.ResponseWriter, *http.Request) { followed.Store(true) })
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := New(Config{Allow: loopback})
	defer c.Close()
	for _, path := range []string{"/start", "/local"} {
		resp, err := c.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode/100 != 3 {
			t.Fatalf("%s: status = %d, want the 3xx response", path, resp.StatusCode)
		}
	}
	if followed.Load() {
		t.Fatal("a redirect was followed")
	}
}

func TestResponseSizeLimit(t *testing.T) {
	const limit = 1024
	mux := http.NewServeMux()
	mux.HandleFunc("/declared", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, limit+1))
	})
	mux.HandleFunc("/streamed", func(w http.ResponseWriter, _ *http.Request) {
		for range 8 {
			_, _ = w.Write(make([]byte, 512))
			w.(http.Flusher).Flush()
		}
	})
	mux.HandleFunc("/exact", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, limit))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := New(Config{Allow: loopback, MaxResponseBytes: limit})
	defer c.Close()

	if _, err := c.Get(srv.URL + "/declared"); !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("declared: err = %v, want ErrResponseTooLarge", err)
	}

	resp, err := c.Get(srv.URL + "/streamed")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("streamed: err = %v, want ErrResponseTooLarge", err)
	}
	if len(body) > limit {
		t.Fatalf("streamed: read %d bytes past a limit of %d", len(body), limit)
	}

	resp, err = c.Get(srv.URL + "/exact")
	if err != nil {
		t.Fatal(err)
	}
	body, err = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || len(body) != limit {
		t.Fatalf("exact: %d bytes, err = %v", len(body), err)
	}
}

func TestTimeouts(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	stop := func() { once.Do(func() { close(release) }) }
	mux := http.NewServeMux()
	mux.HandleFunc("/headers", func(http.ResponseWriter, *http.Request) { <-release })
	mux.HandleFunc("/body", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("start"))
		w.(http.Flusher).Flush()
		<-release
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	defer stop()

	c := New(Config{Allow: loopback, Timeout: 200 * time.Millisecond})
	defer c.Close()

	start := time.Now()
	_, err := c.Get(srv.URL + "/headers")
	var netErr net.Error
	if !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Fatalf("slow headers: err = %v, want a timeout", err)
	}

	resp, err := c.Get(srv.URL + "/body")
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err == nil {
		t.Fatal("slow body: read finished without a timeout")
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("timeouts took far longer than configured")
	}
}

func TestIgnoresProxyEnvironment(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	c := New(Config{Allow: loopback})
	defer c.Close()
	resp, err := c.Get(srv.URL)
	if err != nil {
		t.Fatalf("a proxy from the environment was used: %v", err)
	}
	_ = resp.Body.Close()
}

func TestRejectsOtherSchemes(t *testing.T) {
	c := New(Config{Allow: loopback})
	defer c.Close()
	for _, raw := range []string{"file:///etc/passwd", "ftp://127.0.0.1/", "gopher://127.0.0.1/"} {
		if _, err := c.Get(raw); err == nil {
			t.Errorf("%s: request succeeded", raw)
		}
	}
}

func TestErrorsHideCredentials(t *testing.T) {
	c := New(Config{})
	defer c.Close()
	_, err := c.Get("http://admin:hunter2@127.0.0.1:9/hook?x=1")
	if err == nil {
		t.Fatal("request succeeded")
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("error contains the password: %v", err)
	}
}

func TestOnlyWebAndHighPortsAreReachable(t *testing.T) {
	for port, want := range map[string]bool{
		"80": true, "443": true, "1024": true, "8080": true, "65535": true,
		"22": false, "25": false, "465": false, "587": false, "79": false, "1023": false, "0": false, "65536": false, "x": false,
	} {
		if got := PortAllowed(port); got != want {
			t.Errorf("PortAllowed(%q) = %v, want %v", port, got, want)
		}
	}
	c := New(Config{Allow: loopback})
	defer c.Close()
	_, err := c.Get("http://127.0.0.1:25/")
	if !errors.Is(err, ErrPort) {
		t.Fatalf("a call to port 25: err = %v, want ErrPort", err)
	}
}
