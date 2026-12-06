// Package tlsserve is DeskDB's optional built-in HTTPS (M5-S16). With
// DESKDB_TLS=auto it obtains and renews a certificate through ACME
// (golang.org/x/crypto/acme/autocert, TLS-ALPN-01) and keeps it sealed in the
// data directory; with DESKDB_TLS=file it serves a certificate and key from
// files and reloads them when they change. Reverse proxies remain supported:
// with DESKDB_TLS=off (the default) nothing here runs.
//
// The listener asks for TLS 1.2 or newer and sets no group preferences, so
// crypto/tls offers its defaults, including the hybrid X25519MLKEM768 group.
// Each connection's negotiated group is counted; Groups returns the counts
// for the post-quantum status panel (M5-S15).
//
// The plain HTTP listener (DESKDB_ADDR) answers every request except the
// health endpoints with a redirect to the public origin.
package tlsserve

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/secrets"
)

// AlertKey is the alert raised when the certificate is close to expiry, or
// missing, because it was not renewed (or, in file mode, replaced).
const AlertKey = "tls.certificate_expiring"

// AlertWithin is how long before expiry a missing renewal raises the alert.
// autocert starts renewing 30 days before expiry, so a certificate that is
// still within 20 days of its end has failed to renew for ten days.
const AlertWithin = 20 * 24 * time.Hour

func init() {
	alerts.Define(alerts.Def{
		Key: AlertKey, Path: "/admin/scorecard",
		EN: alerts.Text{
			Title: "The HTTPS certificate is about to expire",
			Body: "The certificate for {host} {state} ({days} days left) and was not renewed. {detail} " +
				"Check that port 443 reaches DeskDB from the internet, or replace the certificate files.",
		},
		DE: alerts.Text{
			Title: "Das HTTPS-Zertifikat läuft bald ab",
			Body: "Das Zertifikat für {host} {state} (noch {days} Tage) und wurde nicht erneuert. {detail} " +
				"Prüfen Sie, ob Port 443 DeskDB aus dem Internet erreicht, oder ersetzen Sie die Zertifikatsdateien.",
		},
	})
}

// Options configures a Server.
type Options struct {
	Config kernel.TLSConfig
	// Origin is DESKDB_PUBLIC_ORIGIN, an https origin.
	Origin  string
	DataDir string
	Keyring *secrets.Keyring
	// Alerts receives the expiry alert; nil means none.
	Alerts alerts.Raiser
	Log    *slog.Logger

	// The fields below are for tests.
	Now           func() time.Time
	ACMEClient    *acme.Client
	CheckEvery    time.Duration // default 1 hour
	ReloadEvery   time.Duration // file mode, default 30 seconds
	ExistingCache autocert.Cache
}

// Status describes the certificate in use, for the scorecard.
type Status struct {
	Mode     kernel.TLSMode
	Host     string
	HasCert  bool
	NotAfter time.Time
	Issuer   string
	// LastError is the latest problem getting or reloading the certificate.
	LastError string
}

// Server is the built-in HTTPS listener's TLS side.
type Server struct {
	o      Options
	log    *slog.Logger
	origin string
	host   string

	manager *autocert.Manager // auto mode
	cache   autocert.Cache

	mu      sync.Mutex
	lastErr string
	// file mode
	fileCert *tls.Certificate
	fileSig  fileSig

	started atomic.Bool
	created time.Time
}

var current atomic.Pointer[Server]

// Current returns the running server, or nil when built-in HTTPS is off.
func Current() *Server { return current.Load() }

// New prepares the TLS side. In file mode the certificate is loaded now, so
// a bad file stops the server from starting.
func New(o Options) (*Server, error) {
	if !o.Config.Enabled() {
		return nil, errors.New("tlsserve: DESKDB_TLS is off")
	}
	u, err := url.Parse(o.Origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return nil, fmt.Errorf("tlsserve: the public origin %q is not an https origin", o.Origin)
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.CheckEvery <= 0 {
		o.CheckEvery = time.Hour
	}
	if o.ReloadEvery <= 0 {
		o.ReloadEvery = 30 * time.Second
	}
	s := &Server{o: o, log: o.Log, origin: u.Scheme + "://" + u.Host, host: u.Hostname(), created: o.Now()}
	switch o.Config.Mode {
	case kernel.TLSAuto:
		cache := o.ExistingCache
		if cache == nil {
			cache, err = NewSealedCache(joinDir(o.DataDir), o.Keyring)
			if err != nil {
				return nil, err
			}
		}
		s.cache = cache
		client := o.ACMEClient
		if client == nil && o.Config.ACMEURL != "" {
			client = &acme.Client{DirectoryURL: o.Config.ACMEURL}
		}
		s.manager = &autocert.Manager{
			Prompt:     autocert.AcceptTOS,
			Cache:      cache,
			HostPolicy: autocert.HostWhitelist(s.host),
			Email:      o.Config.Email,
			Client:     client,
		}
	case kernel.TLSFile:
		if err := s.reloadFiles(true); err != nil {
			return nil, err
		}
	}
	current.Store(s)
	return s, nil
}

// TLSConfig is the configuration of the HTTPS listener: TLS 1.2 or newer and
// crypto/tls defaults for everything else.
func (s *Server) TLSConfig() *tls.Config {
	var cfg *tls.Config
	if s.manager != nil {
		cfg = s.manager.TLSConfig() // h2, http/1.1 and acme-tls/1
	} else {
		cfg = &tls.Config{
			NextProtos:     []string{"h2", "http/1.1"},
			GetCertificate: s.fileCertificate,
		}
	}
	cfg.MinVersion = tls.VersionTLS12
	// CurvePreferences stays unset: the Go defaults offer the hybrid groups.
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		stats.observe(cs)
		return nil
	}
	return cfg
}

// Listen opens the HTTPS listener on DESKDB_TLS_ADDR.
func (s *Server) Listen() (net.Listener, error) {
	ln, err := net.Listen("tcp", s.o.Config.Addr)
	if err != nil {
		return nil, fmt.Errorf("listen for HTTPS on %s: %w", s.o.Config.Addr, err)
	}
	return tls.NewListener(ln, s.TLSConfig()), nil
}

// HTTPServer wraps the application handler for the HTTPS listener.
func (s *Server) HTTPServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(s.log.Handler(), slog.LevelWarn),
	}
}

// PlainHandler is the handler of the plain HTTP listener: the health
// endpoints (the container's own probes use them) go to main, everything else
// is redirected to the same path on the public origin. The target is the
// configured origin, never the Host header, so it cannot be turned into an
// open redirect. Status 308 keeps the method and body.
func (s *Server) PlainHandler(main http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz", "/readyz":
			main.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, s.origin+r.URL.RequestURI(), http.StatusPermanentRedirect)
	})
}

// Start runs the background work until ctx ends: it gets the first certificate
// (auto), reloads changed files (file) and raises or clears the expiry alert.
// Call it once the HTTPS listener serves, because the CA connects to it.
func (s *Server) Start(ctx context.Context) {
	if !s.started.CompareAndSwap(false, true) {
		return
	}
	go s.loop(ctx)
}

func (s *Server) loop(ctx context.Context) {
	check := time.NewTicker(s.o.CheckEvery)
	defer check.Stop()
	var reload <-chan time.Time
	if s.o.Config.Mode == kernel.TLSFile {
		t := time.NewTicker(s.o.ReloadEvery)
		defer t.Stop()
		reload = t.C
	}
	s.CheckNow(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-reload:
			if err := s.reloadFiles(false); err != nil {
				s.log.Warn("the TLS certificate files changed but cannot be used; keeping the old certificate", "err", err)
			}
		case <-check.C:
			s.CheckNow(ctx)
		}
	}
}

// CheckNow makes sure a certificate exists (auto), then raises or clears the
// expiry alert. The loop calls it hourly.
func (s *Server) CheckNow(ctx context.Context) {
	if s.manager != nil {
		// Asking for the certificate gets it on first start and starts
		// autocert's own renewal timer; a cached one is returned at once.
		_, err := s.manager.GetCertificate(s.warmHello())
		s.setErr(err)
		if err != nil && ctx.Err() == nil {
			s.log.Warn("could not get the TLS certificate", "host", s.host, "err", err)
		}
	}
	st := s.Status(ctx)
	if s.o.Alerts == nil || ctx.Err() != nil {
		return
	}
	left := st.NotAfter.Sub(s.o.Now())
	if st.HasCert && left > AlertWithin {
		_ = s.o.Alerts.Clear(ctx, AlertKey)
		return
	}
	if !st.HasCert && s.o.Config.Mode == kernel.TLSAuto && s.o.Now().Sub(s.created) < time.Hour {
		return // the first issuance is allowed some time
	}
	days := int(left.Hours() / 24)
	state, stateDE := "expires soon", "läuft bald ab"
	sev := alerts.SeverityWarning
	switch {
	case !st.HasCert:
		state, stateDE, days = "is missing", "fehlt", 0
		sev = alerts.SeverityCritical
	case left <= 0:
		state, stateDE, days = "has expired", "ist abgelaufen", 0
		sev = alerts.SeverityCritical
	case left < 7*24*time.Hour:
		sev = alerts.SeverityCritical
	}
	detail := ""
	if st.LastError != "" {
		detail = "Last error: " + st.LastError + "."
	}
	_ = s.o.Alerts.Raise(ctx, AlertKey, sev, map[string]any{
		"host": s.host, "days": days, "state": state, "state_de": stateDE, "detail": detail,
	})
}

func (s *Server) warmHello() *tls.ClientHelloInfo {
	return &tls.ClientHelloInfo{
		ServerName:       s.host,
		SignatureSchemes: []tls.SignatureScheme{tls.ECDSAWithP256AndSHA256},
		SupportedCurves:  []tls.CurveID{tls.CurveP256},
		// autocert decides on ECDSA from the cipher suites; without one it
		// would warm up with an RSA certificate and get a second, ECDSA one
		// at the first real handshake.
		CipherSuites:      []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256},
		SupportedProtos:   []string{"http/1.1"},
		SupportedVersions: []uint16{tls.VersionTLS13, tls.VersionTLS12},
	}
}

func (s *Server) setErr(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		s.lastErr = ""
		return
	}
	s.lastErr = err.Error()
}

// Status reads the certificate in use.
func (s *Server) Status(ctx context.Context) Status {
	st := Status{Mode: s.o.Config.Mode, Host: s.host}
	s.mu.Lock()
	st.LastError = s.lastErr
	fc := s.fileCert
	s.mu.Unlock()
	var leaf *x509.Certificate
	switch s.o.Config.Mode {
	case kernel.TLSFile:
		if fc != nil {
			leaf = fc.Leaf
		}
	case kernel.TLSAuto:
		leaf = s.cachedLeaf(ctx)
	}
	if leaf != nil {
		st.HasCert, st.NotAfter, st.Issuer = true, leaf.NotAfter, leaf.Issuer.CommonName
	}
	return st
}

// cachedLeaf is the most recently issued certificate in the cache.
func (s *Server) cachedLeaf(ctx context.Context) *x509.Certificate {
	var best *x509.Certificate
	for _, key := range []string{s.host, s.host + "+rsa"} {
		data, err := s.cache.Get(ctx, key)
		if err != nil {
			continue
		}
		leaf := firstCertificate(data)
		if leaf != nil && (best == nil || leaf.NotBefore.After(best.NotBefore)) {
			best = leaf
		}
	}
	return best
}

// firstCertificate parses the first CERTIFICATE block of autocert's cache
// entry (private key first, then the chain).
func firstCertificate(data []byte) *x509.Certificate {
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			return nil
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil
		}
		return c
	}
}
