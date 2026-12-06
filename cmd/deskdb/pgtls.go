package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// pgTLSInit is `deskdb pg-tls-init` (M5-S14): the init step of compose.yml
// that gives the PostgreSQL container a certificate on first start. It makes
// a private CA and a server certificate for the host names in --hosts in
// --dir, and leaves everything alone that is still good, so it runs on every
// `docker compose up` and an existing install gets its certificate on the
// first start after the upgrade.
//
//	ca.crt      the CA certificate, public: the app's sslrootcert
//	ca.key      the CA key, 0600, owned by whoever runs this; nothing else reads it
//	server.crt  the server certificate
//	server.key  the server key, 0600, owned by --owner-uid (PostgreSQL refuses
//	            a key that its user does not own or that others can read)
//
// Certificates last ten years and are made again 30 days before they end, or
// when the host names change. ECDSA P-256: the key exchange of the TLS
// session (the hybrid X25519MLKEM768 group) does not depend on the
// certificate's key.
func pgTLSInit(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("pg-tls-init", flag.ContinueOnError)
	dir := fs.String("dir", "/pgtls", "directory for the certificate files")
	hosts := fs.String("hosts", "postgres", "comma-separated host names and IP addresses of the server certificate")
	uid := fs.Int("owner-uid", 70, "owner of server.key (70 is postgres in the official image); -1 leaves it")
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("pg-tls-init: %w (flags: --dir, --hosts, --owner-uid)", err)
	}
	var names []string
	for h := range strings.SplitSeq(*hosts, ",") {
		if h = strings.TrimSpace(h); h != "" {
			names = append(names, h)
		}
	}
	if len(names) == 0 {
		return errors.New("pg-tls-init: --hosts needs at least one name")
	}
	slices.Sort(names)
	names = slices.Compact(names)
	made, err := ensurePGTLS(*dir, names, *uid, time.Now())
	if err != nil {
		return fmt.Errorf("pg-tls-init: %w", err)
	}
	if made {
		_, _ = fmt.Fprintf(stdout, "pg-tls-init: certificates for %s written to %s\n", strings.Join(names, ", "), *dir)
	} else {
		_, _ = fmt.Fprintf(stdout, "pg-tls-init: certificates in %s are current\n", *dir)
	}
	return nil
}

const (
	pgTLSLifetime = 10 * 365 * 24 * time.Hour
	pgTLSRenewal  = 30 * 24 * time.Hour
)

// ensurePGTLS makes what is missing or about to expire and reports whether it
// wrote anything.
func ensurePGTLS(dir string, hosts []string, ownerUID int, now time.Time) (bool, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, err
	}
	caCert, caKey := loadPair(filepath.Join(dir, "ca.crt"), filepath.Join(dir, "ca.key"))
	// The server key belongs to the PostgreSQL user and this step may not be able to read it (it runs
	// without CAP_DAC_OVERRIDE), so only its presence is checked.
	srvCert, _ := loadPair(filepath.Join(dir, "server.crt"), "")
	_, keyErr := os.Stat(filepath.Join(dir, "server.key"))
	fresh := func(c *x509.Certificate) bool {
		return c != nil && now.Add(pgTLSRenewal).Before(c.NotAfter) && !now.Before(c.NotBefore)
	}

	wrote := false
	if !fresh(caCert) || caKey == nil {
		var err error
		if caCert, caKey, err = newPGCA(now); err != nil {
			return false, err
		}
		if err := writePair(dir, "ca", caCert.Raw, caKey, -1, 0o644); err != nil {
			return false, err
		}
		srvCert = nil // a new CA signs a new server certificate
		wrote = true
	}
	if srvCert != nil && keyErr == nil && fresh(srvCert) && sameHosts(srvCert, hosts) && srvCert.CheckSignatureFrom(caCert) == nil {
		return wrote, fixOwner(filepath.Join(dir, "server.key"), ownerUID)
	}
	cert, key, err := newPGServer(now, caCert, caKey, hosts)
	if err != nil {
		return false, err
	}
	if err := writePair(dir, "server", cert, key, ownerUID, 0o644); err != nil {
		return false, err
	}
	return true, nil
}

func sameHosts(c *x509.Certificate, hosts []string) bool {
	var have []string
	have = append(have, c.DNSNames...)
	for _, ip := range c.IPAddresses {
		have = append(have, ip.String())
	}
	slices.Sort(have)
	return slices.Equal(have, hosts)
}

func newPGCA(now time.Time) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial(),
		Subject:               pkix.Name{CommonName: "DeskDB PostgreSQL CA", Organization: []string{"DeskDB"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(pgTLSLifetime),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	c, err := x509.ParseCertificate(der)
	return c, key, err
}

func newPGServer(now time.Time, ca *x509.Certificate, caKey *ecdsa.PrivateKey, hosts []string) ([]byte, *ecdsa.PrivateKey, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial(),
		Subject:      pkix.Name{CommonName: hosts[0], Organization: []string{"DeskDB"}},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(pgTLSLifetime),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	for _, h := range hosts {
		if ip := net.ParseIP(h); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, h)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	return der, key, err
}

func serial() *big.Int {
	n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		panic(err) // the system's random source failed
	}
	return n
}

// loadPair reads a certificate and its key; either is nil when missing or unreadable.
func loadPair(certPath, keyPath string) (*x509.Certificate, *ecdsa.PrivateKey) {
	var cert *x509.Certificate
	var key *ecdsa.PrivateKey
	if b, err := os.ReadFile(certPath); err == nil {
		if blk, _ := pem.Decode(b); blk != nil {
			cert, _ = x509.ParseCertificate(blk.Bytes)
		}
	}
	if b, err := os.ReadFile(keyPath); keyPath != "" && err == nil {
		if blk, _ := pem.Decode(b); blk != nil {
			key, _ = x509.ParseECPrivateKey(blk.Bytes)
		}
	}
	if cert != nil && key != nil {
		if pub, ok := cert.PublicKey.(*ecdsa.PublicKey); !ok || !pub.Equal(&key.PublicKey) {
			return nil, nil
		}
	}
	return cert, key
}

// writePair writes <name>.crt and <name>.key atomically. The key is 0600.
func writePair(dir, name string, certDER []byte, key *ecdsa.PrivateKey, ownerUID int, certMode os.FileMode) error {
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	keyPath := filepath.Join(dir, name+".key")
	if err := writeAtomic(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600, ownerUID); err != nil {
		return err
	}
	return writeAtomic(filepath.Join(dir, name+".crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER}), certMode, -1)
}

func writeAtomic(path string, data []byte, mode os.FileMode, ownerUID int) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if ownerUID >= 0 {
		if err := tmp.Chown(ownerUID, -1); err != nil {
			_ = tmp.Close()
			return fmt.Errorf("give %s to uid %d: %w", filepath.Base(path), ownerUID, err)
		}
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// fixOwner re-applies the owner of a key that is otherwise current, so a
// volume from a run with another --owner-uid still works.
func fixOwner(path string, uid int) error {
	if uid < 0 {
		return nil
	}
	if err := os.Chown(path, uid, -1); err != nil {
		return fmt.Errorf("give %s to uid %d: %w", filepath.Base(path), uid, err)
	}
	return nil
}
