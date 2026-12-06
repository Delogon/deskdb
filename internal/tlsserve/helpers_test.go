package tlsserve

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
	"sync"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/secrets"
)

func testKeyring(t *testing.T) *secrets.Keyring {
	t.Helper()
	k, err := secrets.Load(secrets.GenerateKey(), "")
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// writeCert writes a self-signed certificate for host that is valid until
// notAfter, and returns the certificate's PEM and its serial number.
func writeCert(t *testing.T, dir, host string, notAfter time.Time) (certPath, keyPath string, serial int64) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := rand.Int(rand.Reader, big.NewInt(1<<40))
	serial = n.Int64() + 1
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: host},
		DNSNames:  []string{host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: notAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509.MarshalECPrivateKey(key)
	certPath, keyPath = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	replace := func(path string, p []byte) {
		tmp := path + ".new"
		if err := os.WriteFile(tmp, p, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, path); err != nil {
			t.Fatal(err)
		}
	}
	replace(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	replace(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	return certPath, keyPath, serial
}

// fakeAlerts records Raise and Clear.
type fakeAlerts struct {
	mu     sync.Mutex
	raised map[string]alerts.Severity
	args   map[string]map[string]any
	clears int
}

func (f *fakeAlerts) Raise(_ context.Context, key string, sev alerts.Severity, args map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.raised == nil {
		f.raised, f.args = map[string]alerts.Severity{}, map[string]map[string]any{}
	}
	f.raised[key], f.args[key] = sev, args
	return nil
}

func (f *fakeAlerts) Clear(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.raised, key)
	f.clears++
	return nil
}
