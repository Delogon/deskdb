package tlsserve

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// joinDir is where the sealed ACME cache lives.
func joinDir(dataDir string) string { return filepath.Join(dataDir, "tls", "acme") }

// fileSig identifies a version of the two files.
type fileSig struct {
	certMod, keyMod   time.Time
	certSize, keySize int64
}

func (s *Server) statFiles() (fileSig, error) {
	c, err := os.Stat(s.o.Config.CertFile)
	if err != nil {
		return fileSig{}, err
	}
	k, err := os.Stat(s.o.Config.KeyFile)
	if err != nil {
		return fileSig{}, err
	}
	return fileSig{c.ModTime(), k.ModTime(), c.Size(), k.Size()}, nil
}

// reloadFiles loads the certificate and key when they changed (or always,
// with force). On failure the certificate in use stays, so a half-written
// renewal never takes the server down.
func (s *Server) reloadFiles(force bool) error {
	sig, err := s.statFiles()
	if err != nil {
		s.setErr(err)
		return fmt.Errorf("TLS certificate files: %w", err)
	}
	s.mu.Lock()
	same := s.fileCert != nil && sig == s.fileSig
	s.mu.Unlock()
	if same && !force {
		return nil
	}
	pair, err := tls.LoadX509KeyPair(s.o.Config.CertFile, s.o.Config.KeyFile)
	if err != nil {
		s.setErr(err)
		return fmt.Errorf("TLS certificate files: %w", err)
	}
	pair.Leaf, err = x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		s.setErr(err)
		return fmt.Errorf("TLS certificate files: %w", err)
	}
	s.mu.Lock()
	first := s.fileCert == nil
	s.fileCert, s.fileSig, s.lastErr = &pair, sig, ""
	s.mu.Unlock()
	if !first {
		s.log.Info("reloaded the TLS certificate", "not_after", pair.Leaf.NotAfter)
	}
	return nil
}

func (s *Server) fileCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fileCert, nil
}
