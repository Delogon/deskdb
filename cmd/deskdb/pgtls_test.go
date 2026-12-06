package main

import (
	"crypto/x509"
	"encoding/pem"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func readCert(t *testing.T, path string) *x509.Certificate {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	blk, _ := pem.Decode(b)
	c, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPGTLSInit(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	wrote, err := ensurePGTLS(dir, []string{"postgres"}, -1, now)
	if err != nil || !wrote {
		t.Fatalf("first run: wrote %v, err %v", wrote, err)
	}
	ca, srv := readCert(t, filepath.Join(dir, "ca.crt")), readCert(t, filepath.Join(dir, "server.crt"))
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	if _, err := srv.Verify(x509.VerifyOptions{Roots: pool, DNSName: "postgres", KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
		t.Fatalf("the server certificate does not verify for the service name: %v", err)
	}
	if _, err := srv.Verify(x509.VerifyOptions{Roots: pool, DNSName: "other"}); err == nil {
		t.Fatal("the certificate verified for another host name")
	}
	for name, mode := range map[string]os.FileMode{"ca.key": 0o600, "server.key": 0o600, "ca.crt": 0o644, "server.crt": 0o644} {
		fi, err := os.Stat(filepath.Join(dir, name))
		if err != nil || fi.Mode().Perm() != mode {
			t.Errorf("%s: %v, %v", name, fi, err)
		}
	}

	// A second run changes nothing.
	if wrote, err := ensurePGTLS(dir, []string{"postgres"}, -1, now); err != nil || wrote {
		t.Fatalf("second run: wrote %v, err %v", wrote, err)
	}
	if again := readCert(t, filepath.Join(dir, "server.crt")); again.SerialNumber.Cmp(srv.SerialNumber) != 0 {
		t.Fatal("a current certificate was replaced")
	}

	// New host names: a new server certificate from the same CA.
	if wrote, err := ensurePGTLS(dir, []string{"10.0.0.5", "postgres"}, -1, now); err != nil || !wrote {
		t.Fatalf("new hosts: wrote %v, err %v", wrote, err)
	}
	if readCert(t, filepath.Join(dir, "ca.crt")).SerialNumber.Cmp(ca.SerialNumber) != 0 {
		t.Fatal("the CA changed with the host names")
	}

	// Near the end of its life everything is made again.
	if wrote, err := ensurePGTLS(dir, []string{"10.0.0.5", "postgres"}, -1, now.Add(pgTLSLifetime-time.Hour)); err != nil || !wrote {
		t.Fatalf("renewal: wrote %v, err %v", wrote, err)
	}
	if readCert(t, filepath.Join(dir, "ca.crt")).SerialNumber.Cmp(ca.SerialNumber) == 0 {
		t.Fatal("an expiring CA was kept")
	}
}

func TestPGTLSInitCommand(t *testing.T) {
	dir := t.TempDir()
	if err := pgTLSInit([]string{"--dir", dir, "--hosts", "postgres, db.internal", "--owner-uid", "-1"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := readCert(t, filepath.Join(dir, "server.crt")).DNSNames; len(got) != 2 {
		t.Fatalf("names %v", got)
	}
	if err := pgTLSInit([]string{"--hosts", " , "}, io.Discard); err == nil {
		t.Fatal("empty hosts accepted")
	}
}
