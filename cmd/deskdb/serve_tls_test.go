package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/kernel"
)

func TestStartTLSOffDoesNothing(t *testing.T) {
	srv := &http.Server{}
	got, err := startTLS(context.Background(), &kernel.Config{}, slog.Default(), nil, nil, srv, http.NotFoundHandler(), make(chan error, 1))
	if got != nil || err != nil || srv.Handler != nil {
		t.Fatalf("got %v, %v, handler %v", got, err, srv.Handler)
	}
}

func TestStartTLSFileModeServesHTTPSAndRedirectsPlainHTTP(t *testing.T) {
	dir := t.TempDir()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(3), Subject: pkix.Name{CommonName: "db.example.org"}, DNSNames: []string{"db.example.org"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(90 * 24 * time.Hour)}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	kd, _ := x509.MarshalECPrivateKey(key)
	cert, keyFile := filepath.Join(dir, "c.pem"), filepath.Join(dir, "k.pem")
	_ = os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	_ = os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kd}), 0o600)

	cfg := &kernel.Config{PublicOrigin: "https://db.example.org", DataDir: dir,
		TLS: kernel.TLSConfig{Mode: kernel.TLSFile, Addr: "127.0.0.1:0", CertFile: cert, KeyFile: keyFile}}
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "app "+r.URL.Path) })
	plain := &http.Server{Handler: app}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv, err := startTLS(ctx, cfg, slog.Default(), nil, nil, plain, app, make(chan error, 1))
	if err != nil || srv == nil {
		t.Fatalf("%v %v", srv, err)
	}
	defer func() { _ = srv.Close() }()

	// The plain handler now redirects; the health endpoint still answers.
	rec := httptest.NewRecorder()
	plain.Handler.ServeHTTP(rec, httptest.NewRequest("GET", "http://x/tables?a=1", nil))
	if rec.Code != 308 || rec.Header().Get("Location") != "https://db.example.org/tables?a=1" {
		t.Errorf("redirect: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	rec = httptest.NewRecorder()
	plain.Handler.ServeHTTP(rec, httptest.NewRequest("GET", "http://x/healthz", nil))
	if rec.Body.String() != "app /healthz" {
		t.Errorf("healthz: %q", rec.Body.String())
	}
}

func TestStartTLSRefusesBrokenFiles(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "x"), []byte("nope"), 0o600)
	cfg := &kernel.Config{PublicOrigin: "https://db.example.org", DataDir: dir,
		TLS: kernel.TLSConfig{Mode: kernel.TLSFile, Addr: "127.0.0.1:0", CertFile: filepath.Join(dir, "x"), KeyFile: filepath.Join(dir, "x")}}
	if _, err := startTLS(context.Background(), cfg, slog.Default(), nil, nil, &http.Server{}, http.NotFoundHandler(), make(chan error, 1)); err == nil {
		t.Fatal("broken certificate files must stop the server")
	}
}
