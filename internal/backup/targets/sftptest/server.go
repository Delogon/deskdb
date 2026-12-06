// Package sftptest is a small in-process SFTP server for tests: an SSH server
// with a password (and optionally a public key) login that serves the SFTP
// subsystem of github.com/pkg/sftp on a directory of the real file system.
package sftptest

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"sync"
	"sync/atomic"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// Server is the fake. Create it with New and close it with Close.
type Server struct {
	// Addr is host:port of the listener.
	Addr string
	// Fingerprint is the host key as the client pins it ("SHA256:...").
	Fingerprint string
	User        string
	Password    string
	// PublicKey, when set, is also accepted for User.
	PublicKey ssh.PublicKey

	// AuthAttempts counts the password and public key logins the server saw.
	AuthAttempts atomic.Int32

	ln   net.Listener
	mu   sync.Mutex // guards conf against OnlyKeyExchanges while connections are served
	conf *ssh.ServerConfig
	wg   sync.WaitGroup
}

// New starts a server for one user.
func New(user, password string) (*Server, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, err
	}
	s := &Server{User: user, Password: password, Fingerprint: ssh.FingerprintSHA256(signer.PublicKey())}
	s.conf = &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			s.AuthAttempts.Add(1)
			if c.User() == s.User && string(pw) == s.Password && s.Password != "" {
				return nil, nil
			}
			return nil, ssh.ErrNoAuth
		},
		PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			s.AuthAttempts.Add(1)
			if c.User() == s.User && s.PublicKey != nil && string(key.Marshal()) == string(s.PublicKey.Marshal()) {
				return nil, nil
			}
			return nil, ssh.ErrNoAuth
		},
	}
	s.conf.AddHostKey(signer)
	s.ln, err = net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s.Addr = s.ln.Addr().String()
	s.wg.Add(1)
	go s.accept()
	return s, nil
}

// OnlyKeyExchanges limits the key exchange algorithms the server offers. Call
// it before the first connection.
func (s *Server) OnlyKeyExchanges(kex ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.conf.KeyExchanges = kex
}

// Close stops the server.
func (s *Server) Close() {
	_ = s.ln.Close()
	s.wg.Wait()
}

func (s *Server) accept() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.serve(conn)
		}()
	}
}

func (s *Server) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	// Each connection gets its own copy: NewServerConn fills in defaults.
	s.mu.Lock()
	conf := *s.conf
	s.mu.Unlock()
	sc, chans, reqs, err := ssh.NewServerConn(conn, &conf)
	if err != nil {
		return
	}
	defer func() { _ = sc.Close() }()
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() != "session" {
			_ = nc.Reject(ssh.UnknownChannelType, "only sessions")
			continue
		}
		ch, creqs, err := nc.Accept()
		if err != nil {
			return
		}
		go func() {
			for r := range creqs {
				ok := r.Type == "subsystem" && len(r.Payload) >= 4 && string(r.Payload[4:]) == "sftp"
				_ = r.Reply(ok, nil)
				if ok {
					srv, err := sftp.NewServer(ch)
					if err == nil {
						_ = srv.Serve()
						_ = srv.Close()
					}
					_ = ch.Close()
					return
				}
			}
		}()
	}
}
