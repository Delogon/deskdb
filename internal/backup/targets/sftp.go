package targets

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"net"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/tlsseen"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// SFTPConfig describes an SFTP server. The host key must be pinned: the
// connection is refused when the server presents any other key. There is no
// trust on first use; the admin panel's Test shows the key the server
// presents so that the admin can compare it with the one they know and pin it.
type SFTPConfig struct {
	Host string
	Port int // 22 when zero
	User string
	// Dir is the folder on the server. Empty is the login directory. It is
	// created on first use.
	Dir string
	// HostKey is the fingerprint of the server's host key as ssh-keygen -lf
	// prints it: "SHA256:" and unpadded base64.
	HostKey string
	// Password and PrivateKey (PEM or OpenSSH format, with KeyPassphrase if
	// it is encrypted) authenticate the user. Either or both.
	Password      string
	PrivateKey    string
	KeyPassphrase string
	// Timeout bounds connecting and the SSH handshake; zero means 30 seconds.
	Timeout time.Duration
}

// HostKeyError is returned when the server's host key is not the pinned one.
// Presented is what the server showed, in the form HostKey is written.
type HostKeyError struct {
	Presented string
	Pinned    string
	KeyType   string
}

func (e *HostKeyError) Error() string {
	return fmt.Sprintf("the server's host key %s (%s) is not the pinned key %s: if the server was reinstalled, check the new fingerprint and pin it; otherwise somebody may be impersonating it",
		e.Presented, e.KeyType, e.Pinned)
}

// ParseFingerprint checks the form of a pinned host key fingerprint and
// returns it in the canonical form "SHA256:<unpadded base64>".
func ParseFingerprint(s string) (string, error) {
	s = strings.TrimSpace(s)
	b64, ok := strings.CutPrefix(s, "SHA256:")
	if !ok {
		return "", errors.New("must be a SHA256 fingerprint such as SHA256:abc... (ssh-keygen -lf shows it)")
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(b64, "="))
	if err != nil || len(raw) != sha256.Size {
		return "", errors.New("is not a valid SHA256 fingerprint")
	}
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(raw), nil
}

// SFTP keeps archives in a folder on an SFTP server.
type SFTP struct {
	cfg  SFTPConfig
	auth []ssh.AuthMethod
	pin  string
}

// NewSFTP checks the configuration. It does not connect.
func NewSFTP(cfg SFTPConfig) (*SFTP, error) {
	if cfg.Host == "" || cfg.User == "" {
		return nil, errors.New("targets: an SFTP target needs a host and a user")
	}
	pin, err := ParseFingerprint(cfg.HostKey)
	if err != nil {
		return nil, fmt.Errorf("targets: host key: %w", err)
	}
	if cfg.Port == 0 {
		cfg.Port = 22
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	cfg.Dir = strings.TrimRight(cfg.Dir, "/")
	var auth []ssh.AuthMethod
	if cfg.PrivateKey != "" {
		var signer ssh.Signer
		if cfg.KeyPassphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(cfg.PrivateKey), []byte(cfg.KeyPassphrase))
		} else {
			signer, err = ssh.ParsePrivateKey([]byte(cfg.PrivateKey))
		}
		if err != nil {
			return nil, fmt.Errorf("targets: private key: %w", err)
		}
		auth = append(auth, ssh.PublicKeys(signer))
	}
	if cfg.Password != "" {
		auth = append(auth, ssh.Password(cfg.Password))
	}
	if len(auth) == 0 {
		return nil, errors.New("targets: an SFTP target needs a password or a private key")
	}
	return &SFTP{cfg: cfg, auth: auth, pin: pin}, nil
}

// Kind implements Target.
func (s *SFTP) Kind() string { return KindSFTP }

func (s *SFTP) addr() string { return net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port)) }

// Location implements Target.
func (s *SFTP) Location(name string) string {
	dir := s.cfg.Dir
	if dir != "" && !strings.HasPrefix(dir, "/") {
		dir = "/~/" + dir // relative to the login directory
	}
	return "sftp://" + s.cfg.User + "@" + s.addr() + strings.TrimRight(dir+"/"+name, "/")
}

func (s *SFTP) remote(name string) string {
	if s.cfg.Dir == "" {
		return name
	}
	return s.cfg.Dir + "/" + name
}

// session is one connection.
type session struct {
	ssh *ssh.Client
	c   *sftp.Client
}

func (x *session) close() {
	_ = x.c.Close()
	_ = x.ssh.Close()
}

// connect dials, checks the host key against the pin, signs in and starts
// the SFTP subsystem.
func (s *SFTP) connect(ctx context.Context) (*session, error) {
	var presented *HostKeyError
	conf := &ssh.ClientConfig{
		User: s.cfg.User, Auth: s.auth, Timeout: s.cfg.Timeout,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			fp := ssh.FingerprintSHA256(key)
			if fp == s.pin {
				return nil
			}
			presented = &HostKeyError{Presented: fp, Pinned: s.pin, KeyType: key.Type()}
			return presented
		},
	}
	if tlsseen.Default.Required(tlsseen.ClassBackupSFTP) {
		// Offer only post-quantum hybrids, so that a server without one fails
		// the key exchange itself. Checking the algorithm after the handshake
		// would come after the credentials were sent (RecordSSH still records).
		conf.Config.KeyExchanges = []string{ssh.KeyExchangeMLKEM768X25519}
	}
	d := net.Dialer{Timeout: s.cfg.Timeout}
	conn, err := d.DialContext(ctx, "tcp", s.addr())
	if err != nil {
		return nil, fmt.Errorf("targets: connect to %s: %w", s.addr(), err)
	}
	// The handshake does not watch the context, so a deadline bounds it.
	_ = conn.SetDeadline(time.Now().Add(s.cfg.Timeout))
	cc, chans, reqs, err := ssh.NewClientConn(conn, s.addr(), conf)
	if err != nil {
		_ = conn.Close()
		if presented != nil {
			return nil, presented
		}
		if tlsseen.Default.Required(tlsseen.ClassBackupSFTP) && strings.Contains(err.Error(), "key exchange") {
			// Count the refusal in the panel; the server offered no hybrid.
			if rerr := tlsseen.Default.RecordSSH(tlsseen.ClassBackupSFTP, s.cfg.Host, ""); rerr != nil {
				return nil, fmt.Errorf("targets: %s offers no post-quantum hybrid key exchange (mlkem768x25519-sha256): %w", s.addr(), rerr)
			}
		}
		return nil, fmt.Errorf("targets: sign in to %s as %s: %w", s.addr(), s.cfg.User, err)
	}
	_ = conn.SetDeadline(time.Time{})
	// M5-S15: SSH has its own key exchange; record it, and apply the
	// require-hybrid policy of the class.
	kex := ""
	if am, ok := cc.(ssh.AlgorithmsConnMetadata); ok {
		kex = am.Algorithms().KeyExchange
	}
	if err := tlsseen.Default.RecordSSH(tlsseen.ClassBackupSFTP, s.cfg.Host, kex); err != nil {
		_ = cc.Close()
		return nil, fmt.Errorf("targets: %s: %w", s.addr(), err)
	}
	client := ssh.NewClient(cc, chans, reqs)
	// A cancelled context closes the connection and so fails what is running.
	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	c, err := sftp.NewClient(client, sftp.MaxPacket(1<<15))
	if err != nil {
		stop()
		_ = client.Close()
		return nil, fmt.Errorf("targets: start SFTP on %s (does the server allow the sftp subsystem?): %w", s.addr(), err)
	}
	return &session{ssh: client, c: c}, nil
}

func (s *SFTP) ensureDir(c *sftp.Client) error {
	if s.cfg.Dir == "" {
		return nil
	}
	if err := c.MkdirAll(s.cfg.Dir); err != nil {
		return fmt.Errorf("targets: create folder %s: %w", s.cfg.Dir, err)
	}
	return nil
}

// Check implements Target.
func (s *SFTP) Check(ctx context.Context) error {
	x, err := s.connect(ctx)
	if err != nil {
		return err
	}
	defer x.close()
	if err := s.ensureDir(x.c); err != nil {
		return err
	}
	tmp := s.remote(partialName())
	f, err := x.c.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return fmt.Errorf("targets: %s is not writable: %w", s.Location(""), err)
	}
	_ = f.Close()
	return x.c.Remove(tmp)
}

func partialName() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return ".deskdb-partial-" + hex.EncodeToString(b[:])
}

type sftpUpload struct {
	t              *SFTP
	x              *session
	final, partial string
	f              *sftp.File
	w              *bufio.Writer
	sum            hash.Hash
	n              int64
	err            error
}

// Create implements Target.
func (s *SFTP) Create(ctx context.Context, name string) (Upload, error) {
	if err := ValidName(name); err != nil {
		return nil, err
	}
	x, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (Upload, error) { x.close(); return nil, err }
	if err := s.ensureDir(x.c); err != nil {
		return fail(err)
	}
	final := s.remote(name)
	if _, err := x.c.Lstat(final); err == nil {
		return fail(fmt.Errorf("targets: %s already exists", s.Location(name)))
	}
	partial := s.remote(partialName())
	f, err := x.c.OpenFile(partial, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return fail(fmt.Errorf("targets: create a file in %s: %w", s.Location(""), err))
	}
	_ = x.c.Chmod(partial, 0o600)
	return &sftpUpload{t: s, x: x, final: final, partial: partial, f: f, w: bufio.NewWriterSize(f, 1<<20), sum: sha256.New()}, nil
}

func (u *sftpUpload) Write(p []byte) (int, error) {
	if u.err != nil {
		return 0, u.err
	}
	n, err := u.w.Write(p)
	u.sum.Write(p[:n])
	u.n += int64(n)
	if err != nil {
		u.err = fmt.Errorf("targets: write to %s: %w", u.t.addr(), err)
	}
	return n, u.err
}

func (u *sftpUpload) Abort(context.Context) {
	_ = u.f.Close()
	_ = u.x.c.Remove(u.partial)
	u.x.close()
}

// Commit flushes, reads the partial file back to compare size and checksum,
// and only then renames it to its name, so that a bad copy never has the name
// of an archive.
func (u *sftpUpload) Commit(ctx context.Context) (Receipt, error) {
	if u.err != nil {
		u.Abort(ctx)
		return Receipt{}, u.err
	}
	err := u.w.Flush()
	if cerr := u.f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		u.Abort(ctx)
		return Receipt{}, fmt.Errorf("targets: write %s: %w", u.t.Location(""), err)
	}
	want := hex.EncodeToString(u.sum.Sum(nil))
	if err := u.verify(want); err != nil {
		u.Abort(ctx)
		return Receipt{}, err
	}
	rename := u.x.c.PosixRename
	if _, ok := u.x.c.HasExtension("posix-rename@openssh.com"); !ok {
		rename = u.x.c.Rename // fails when the name exists, which is what we want
	}
	if err := rename(u.partial, u.final); err != nil {
		u.Abort(ctx)
		return Receipt{}, fmt.Errorf("targets: move the archive into place: %w", err)
	}
	u.x.close()
	return Receipt{Size: u.n, SHA256: want, ChecksumVerified: true}, nil
}

func (u *sftpUpload) verify(sum string) error {
	f, err := u.x.c.Open(u.partial)
	if err != nil {
		return fmt.Errorf("targets: verify: %w", err)
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return fmt.Errorf("targets: verify: %w", err)
	}
	if n != u.n {
		return fmt.Errorf("targets: verify: the file has %d bytes, %d were written", n, u.n)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return fmt.Errorf("targets: verify: the checksum of the stored file is %s, expected %s", got, sum)
	}
	return nil
}

type sftpReader struct {
	*sftp.File
	x *session
}

func (r sftpReader) Close() error {
	err := r.File.Close()
	r.x.close()
	return err
}

// Open implements Target.
func (s *SFTP) Open(ctx context.Context, name string) (io.ReadCloser, int64, error) {
	if err := ValidName(name); err != nil {
		return nil, 0, err
	}
	x, err := s.connect(ctx)
	if err != nil {
		return nil, 0, err
	}
	f, err := x.c.Open(s.remote(name))
	if errors.Is(err, fs.ErrNotExist) {
		x.close()
		return nil, 0, ErrNotFound
	}
	if err != nil {
		x.close()
		return nil, 0, fmt.Errorf("targets: read %s: %w", s.Location(name), err)
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		x.close()
		return nil, 0, fmt.Errorf("targets: read %s: %w", s.Location(name), err)
	}
	return sftpReader{File: f, x: x}, st.Size(), nil
}

// Delete implements Target.
func (s *SFTP) Delete(ctx context.Context, name string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	x, err := s.connect(ctx)
	if err != nil {
		return err
	}
	defer x.close()
	if err := x.c.Remove(s.remote(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("targets: delete %s: %w", s.Location(name), err)
	}
	return nil
}

// List implements Target.
func (s *SFTP) List(ctx context.Context) ([]Object, error) {
	x, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer x.close()
	dir := s.cfg.Dir
	if dir == "" {
		dir = "."
	}
	infos, err := x.c.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("targets: list %s: %w", s.Location(""), err)
	}
	var out []Object
	for _, fi := range infos {
		if !fi.Mode().IsRegular() || strings.HasPrefix(path.Base(fi.Name()), ".") {
			continue
		}
		out = append(out, Object{Name: fi.Name(), Size: fi.Size(), Modified: fi.ModTime()})
	}
	return out, nil
}

// PresentedHostKey connects to an SFTP server only to learn the host key it
// presents, and sends nothing else: no credentials leave. The admin panel
// shows the fingerprint so that the admin compares it with what they know
// (ssh-keygen -lf on the server) before pinning it.
func PresentedHostKey(ctx context.Context, host string, port int, timeout time.Duration) (fingerprint, keyType string, err error) {
	if port == 0 {
		port = 22
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return "", "", fmt.Errorf("targets: connect to %s: %w", addr, err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	errSeen := errors.New("host key seen")
	conf := &ssh.ClientConfig{
		User: "deskdb-host-key-scan", Timeout: timeout,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			fingerprint, keyType = ssh.FingerprintSHA256(key), key.Type()
			return errSeen // stop before any authentication
		},
	}
	_, _, _, err = ssh.NewClientConn(conn, addr, conf)
	if fingerprint != "" {
		return fingerprint, keyType, nil
	}
	return "", "", fmt.Errorf("targets: read the host key of %s: %w", addr, err)
}
