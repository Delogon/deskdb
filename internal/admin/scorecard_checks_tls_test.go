package admin

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/tlsserve"
)

func TestTLSCertificateCheck(t *testing.T) {
	if c := TLSChecks(); len(c) != 1 || c[0].ID != "tls_certificate" || c[0].Run == nil {
		t.Fatalf("tlsChecks: %+v", c)
	}
	ctx := context.Background()
	// Off: skipped, with no server needed.
	off := &scorecard.CheckEnv{Cfg: &kernel.Config{}}
	if r, _ := checkTLSCertificate(ctx, off); r.Status != scorecard.StatusSkipped || r.Code != "off" {
		t.Fatalf("off: %+v", r)
	}
	// On, but no running server (deskdb doctor).
	cfg := &kernel.Config{TLS: kernel.TLSConfig{Mode: kernel.TLSFile}}
	if tlsserve.Current() == nil {
		if r, _ := checkTLSCertificate(ctx, &scorecard.CheckEnv{Cfg: cfg}); r.Status != scorecard.StatusSkipped || r.Code != "offline" {
			t.Fatalf("offline: %+v", r)
		}
	}

	dir := t.TempDir()
	write := func(notAfter time.Time) (string, string) {
		key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "db.example.org"}, DNSNames: []string{"db.example.org"},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: notAfter}
		der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		kd, _ := x509.MarshalECPrivateKey(key)
		c, k := filepath.Join(dir, "c.pem"), filepath.Join(dir, "k.pem")
		_ = os.WriteFile(c, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
		_ = os.WriteFile(k, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kd}), 0o600)
		return c, k
	}
	run := func(notAfter time.Time) scorecard.Result {
		c, k := write(notAfter)
		cfg.TLS = kernel.TLSConfig{Mode: kernel.TLSFile, Addr: ":0", CertFile: c, KeyFile: k}
		if _, err := tlsserve.New(tlsserve.Options{Config: cfg.TLS, Origin: "https://db.example.org", DataDir: dir}); err != nil {
			t.Fatal(err)
		}
		r, err := checkTLSCertificate(ctx, &scorecard.CheckEnv{Cfg: cfg})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := run(time.Now().Add(60 * 24 * time.Hour)); r.Status != scorecard.StatusPass || r.Code != "ok" || !strings.Contains(r.Detail, "db.example.org") {
		t.Errorf("valid: %+v", r)
	}
	if r := run(time.Now().Add(10 * 24 * time.Hour)); r.Status != scorecard.StatusFailing || r.Code != "expiring" {
		t.Errorf("expiring: %+v", r)
	}

	// German text for each code.
	rows := []scorecard.ScorecardRow{
		{ID: "tls_certificate", Code: "ok", Detail: "x", Args: []any{"file", "db.example.org", "2027-01-01", 60}},
		{ID: "tls_certificate", Code: "expiring", Detail: "x", Args: []any{"auto", "db.example.org", "2027-01-01", 10, "boom"}},
		{ID: "tls_certificate", Code: "no_cert", Detail: "x", Args: []any{"auto", "db.example.org", ""}},
		{ID: "tls_certificate", Code: "off", Detail: "x"},
	}
	got := adminScorecard().Localize(rows, "de")
	for i, r := range got {
		if r.Detail == "x" || r.Title == "" || !strings.ContainsAny(r.Detail, "ZzDd") {
			t.Errorf("row %d not translated: %+v", i, r)
		}
	}
	if !strings.Contains(got[1].Detail, "Letzter Fehler: boom") || !strings.Contains(got[0].Detail, "gültig bis 2027-01-01 (60 Tage)") {
		t.Errorf("german: %q / %q", got[1].Detail, got[0].Detail)
	}
}
