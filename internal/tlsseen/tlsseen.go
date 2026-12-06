// Package tlsseen records which key exchange each outbound connection of the
// server negotiated, and enforces the one policy about it (M5-S15).
//
// Every kind of destination has a class: the database, each kind of backup
// target, attachment storage, mail, the single sign-on provider, webhooks,
// automations, alert channels, the update check and the password breach
// check. A connection hands its tls.ConnectionState to the Recorder from a
// tls.Config's VerifyConnection (Config), so the group is seen when the
// handshake is done and before any data moves. What was last seen per
// destination is kept in memory and, throttled, in deskdb.tls_seen, where the
// admin panel and the scorecard read it.
//
// The policy, "require hybrid" per class, is an administrator setting (off
// unless turned on). When it is on and the group is not a post-quantum hybrid
// the same VerifyConnection returns an error that names the setting, which
// fails the handshake: nothing is sent. The package never restricts which
// groups the client offers, so Go's defaults (hybrid first) stay in force and
// internal/tlsguard keeps its meaning.
package tlsseen

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strings"
	"sync"
	"time"
)

// The classes of destination.
const (
	ClassDatabase     = "database"
	ClassBackupS3     = "backup_s3"
	ClassBackupWebDAV = "backup_webdav"
	ClassBackupSFTP   = "backup_sftp"
	ClassAttachments  = "attachments"
	ClassSMTP         = "smtp"
	ClassSSO          = "sso"
	ClassWebhook      = "webhook"
	ClassAutomation   = "automation"
	ClassAlerts       = "alerts"
	ClassUpdate       = "update"
	ClassBreach       = "breach"
	ClassAI           = "ai" // M6-A05: the AI provider
)

// Classes lists every class in the order the admin panel shows them.
var Classes = []string{
	ClassDatabase, ClassBackupS3, ClassBackupWebDAV, ClassBackupSFTP, ClassAttachments, ClassSMTP,
	ClassSSO, ClassWebhook, ClassAutomation, ClassAlerts, ClassUpdate, ClassBreach, ClassAI,
}

// Valid reports whether class is one of Classes.
func Valid(class string) bool { return slices.Contains(Classes, class) }

// SettingKey is the setting that turns "require hybrid" on for a class.
func SettingKey(class string) string { return "tls.require_hybrid." + class }

// DatabaseEnv is the environment variable that turns it on for the database
// link: the database is reached before the settings can be read, so its
// switch cannot live in them.
const DatabaseEnv = "DESKDB_DATABASE_REQUIRE_HYBRID"

// The transports of an observation.
const (
	TransportTLS       = "tls"
	TransportSSH       = "ssh"
	TransportUnix      = "unix"
	TransportPlaintext = "plaintext"
)

// Observation is what was last seen of one destination.
type Observation struct {
	Class       string `json:"class"`
	Destination string `json:"destination"`
	Transport   string `json:"transport"`
	// Group is the key exchange group (TLS) or algorithm (SSH); empty for a
	// Unix socket or plain text.
	Group      string     `json:"group,omitempty"`
	Hybrid     bool       `json:"hybrid"`
	TLSVersion string     `json:"tlsVersion,omitempty"`
	FirstSeen  time.Time  `json:"firstSeen"`
	LastSeen   time.Time  `json:"lastSeen"`
	RefusedAt  *time.Time `json:"refusedAt,omitempty"`
	// RefusedGroup is the group of the refused connection.
	RefusedGroup string `json:"refusedGroup,omitempty"`
}

// RequireError is the error of a handshake that the policy refused.
type RequireError struct {
	Class, Destination, Group string
}

func (e *RequireError) Error() string {
	return fmt.Sprintf("the %s connection to %s negotiated %s, which is not a post-quantum hybrid key exchange; "+
		"it was refused because %s is on (turn it off under Admin, Encryption, or make the server offer a hybrid group such as X25519MLKEM768)",
		e.Class, e.Destination, e.Group, settingLabel(e.Class))
}

func settingLabel(class string) string {
	if class == ClassDatabase {
		return DatabaseEnv
	}
	return `the setting "` + SettingKey(class) + `"`
}

// IsRequireError reports whether err is, or wraps, a RequireError.
func IsRequireError(err error) bool {
	var r *RequireError
	return errors.As(err, &r)
}

// Store persists observations. nil keeps them in memory only.
type Store interface {
	Save(ctx context.Context, o Observation, refused bool) error
}

// Recorder keeps the observations and applies the policy.
type Recorder struct {
	every time.Duration
	now   func() time.Time

	mu      sync.Mutex
	seen    map[string]*entry
	require map[string]func() bool
	store   Store
	queue   chan job
	log     *slog.Logger
}

type entry struct {
	obs     Observation
	written time.Time // last write to the store
}

type job struct {
	obs     Observation
	refused bool
}

// New returns a Recorder that writes an unchanged observation to its store at
// most once an hour.
func New() *Recorder {
	return &Recorder{every: time.Hour, now: time.Now, seen: map[string]*entry{}, require: map[string]func() bool{}, log: slog.Default()}
}

// Default is the recorder the server's outbound connections report to. The
// application wires its store and policy at start.
var Default = New()

// SetClock and SetInterval are for tests.
func (r *Recorder) SetClock(now func() time.Time) { r.mu.Lock(); r.now = now; r.mu.Unlock() }

// SetInterval sets how often an unchanged observation is written again.
func (r *Recorder) SetInterval(d time.Duration) { r.mu.Lock(); r.every = d; r.mu.Unlock() }

// SetRequire sets how the policy of a class is read; fn is called during a
// handshake, so it must be quick (a cached setting). nil means off.
func (r *Recorder) SetRequire(class string, fn func() bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if fn == nil {
		delete(r.require, class)
		return
	}
	r.require[class] = fn
}

// Required reports whether the policy is on for class.
func (r *Recorder) Required(class string) bool {
	r.mu.Lock()
	fn := r.require[class]
	r.mu.Unlock()
	return fn != nil && fn()
}

// Start sets the store and a worker that writes to it until ctx ends. Without
// Start, observations stay in memory.
func (r *Recorder) Start(ctx context.Context, store Store, log *slog.Logger) {
	r.mu.Lock()
	r.store = store
	r.queue = make(chan job, 256)
	if log != nil {
		r.log = log
	}
	q := r.queue
	r.mu.Unlock()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case j := <-q:
				wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				if err := store.Save(wctx, j.obs, j.refused); err != nil && ctx.Err() == nil {
					r.log.Warn("could not store the key exchange last seen", "class", j.obs.Class, "error", err)
				}
				cancel()
			}
		}
	}()
}

// Group returns the name of the key exchange group of a TLS connection, and
// whether it is a post-quantum hybrid.
func Group(cs tls.ConnectionState) (string, bool) {
	return GroupName(cs.CurveID), IsHybrid(cs.CurveID)
}

// GroupName is the IANA name of a group, or its number when unknown.
func GroupName(id tls.CurveID) string {
	switch id {
	case 0:
		return "none (resumed session or TLS 1.2 without ECDHE group)"
	case tls.CurveP256:
		return "secp256r1"
	case tls.CurveP384:
		return "secp384r1"
	case tls.CurveP521:
		return "secp521r1"
	case tls.X25519:
		return "x25519"
	case tls.X25519MLKEM768:
		return "X25519MLKEM768"
	case tls.SecP256r1MLKEM768:
		return "SecP256r1MLKEM768"
	case tls.SecP384r1MLKEM1024:
		return "SecP384r1MLKEM1024"
	case tls.MLKEM1024:
		return "MLKEM1024"
	}
	return fmt.Sprintf("0x%04x", uint16(id))
}

// IsHybrid reports whether the group is a post-quantum hybrid (or pure
// ML-KEM) key exchange.
func IsHybrid(id tls.CurveID) bool {
	switch id {
	case tls.X25519MLKEM768, tls.SecP256r1MLKEM768, tls.SecP384r1MLKEM1024, tls.MLKEM1024:
		return true
	}
	return false
}

// resumedUnknown is a resumed session that carries no group: the handshake
// that made it was recorded and checked.
func resumedUnknown(cs tls.ConnectionState) bool { return cs.DidResume && cs.CurveID == 0 }

// Record notes a finished handshake. It never fails and never blocks on the
// database.
func (r *Recorder) Record(class, dest string, cs tls.ConnectionState) {
	_ = r.observe(class, dest, cs)
}

// Verify records a handshake and applies the policy of the class. Use it as,
// or inside, tls.Config.VerifyConnection.
func (r *Recorder) Verify(class string, cs tls.ConnectionState) error {
	return r.observe(class, destination(cs), cs)
}

func destination(cs tls.ConnectionState) string { return cs.ServerName }

func (r *Recorder) observe(class, dest string, cs tls.ConnectionState) error {
	if resumedUnknown(cs) {
		return nil
	}
	group, hybrid := Group(cs)
	o := Observation{Class: class, Destination: dest, Transport: TransportTLS, Group: group, Hybrid: hybrid, TLSVersion: tls.VersionName(cs.Version)}
	if !hybrid && r.Required(class) {
		r.note(o, true)
		return &RequireError{Class: class, Destination: dest, Group: group}
	}
	r.note(o, false)
	return nil
}

// RecordSSH notes the key exchange algorithm of an SSH connection and applies
// the policy: it returns a RequireError when the algorithm is not a hybrid.
func (r *Recorder) RecordSSH(class, dest, kex string) error {
	hybrid := HybridSSHKex(kex)
	o := Observation{Class: class, Destination: dest, Transport: TransportSSH, Group: kex, Hybrid: hybrid}
	if !hybrid && r.Required(class) {
		r.note(o, true)
		return &RequireError{Class: class, Destination: dest, Group: kex}
	}
	r.note(o, false)
	return nil
}

// HybridSSHKex reports whether an SSH key exchange algorithm is a
// post-quantum hybrid.
func HybridSSHKex(kex string) bool {
	return strings.HasPrefix(kex, "mlkem") || strings.HasPrefix(kex, "sntrup")
}

// RecordUnix notes a connection over a local Unix socket: no network, so no
// network encryption is needed.
func (r *Recorder) RecordUnix(class, dest string) {
	r.note(Observation{Class: class, Destination: dest, Transport: TransportUnix}, false)
}

// RecordPlaintext notes a connection without encryption (for example a
// database on the same machine over loopback, or an http endpoint that the
// operator allowed).
func (r *Recorder) RecordPlaintext(class, dest string) {
	r.note(Observation{Class: class, Destination: dest, Transport: TransportPlaintext}, false)
}

func (r *Recorder) note(o Observation, refused bool) {
	k := o.Class + "\x00" + o.Destination
	r.mu.Lock()
	now := r.now()
	e := r.seen[k]
	changed := e == nil
	if e == nil {
		o.FirstSeen = now
		e = &entry{obs: o}
		r.seen[k] = e
	}
	if refused {
		t := now
		e.obs.RefusedAt, e.obs.RefusedGroup = &t, o.Group
		changed = true
	} else {
		changed = changed || e.obs.Transport != o.Transport || e.obs.Group != o.Group || e.obs.Hybrid != o.Hybrid
		first, refusedAt, refusedGroup := e.obs.FirstSeen, e.obs.RefusedAt, e.obs.RefusedGroup
		e.obs = o
		e.obs.FirstSeen, e.obs.RefusedAt, e.obs.RefusedGroup = first, refusedAt, refusedGroup
		e.obs.LastSeen = now
	}
	due := changed || now.Sub(e.written) >= r.every
	var q chan job
	if due && r.queue != nil {
		q = r.queue
		e.written = now
	}
	out := e.obs
	r.mu.Unlock()
	if q != nil {
		select {
		case q <- job{obs: out, refused: refused}:
		default: // the worker is behind; the next connection tries again
			r.mu.Lock()
			e.written = time.Time{}
			r.mu.Unlock()
		}
	}
}

// Snapshot returns what was seen since the process started, newest first
// within no particular class order.
func (r *Recorder) Snapshot() []Observation {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Observation, 0, len(r.seen))
	for _, e := range r.seen {
		out = append(out, e.obs)
	}
	return out
}

// Config returns a copy of base (nil means a new one) whose VerifyConnection
// records the handshake for class and applies the policy, after any check base
// already had. It sets nothing else. The destination is the server name of the
// connection.
func (r *Recorder) Config(class string, base *tls.Config) *tls.Config {
	return r.ConfigFor(class, "", base)
}

// ConfigFor is Config with a destination name of its own (the host the
// operator configured), for clients whose server name may be empty or
// different.
func (r *Recorder) ConfigFor(class, dest string, base *tls.Config) *tls.Config {
	c := base.Clone()
	if c == nil {
		c = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	prev := c.VerifyConnection
	c.VerifyConnection = func(cs tls.ConnectionState) error {
		if prev != nil {
			if err := prev(cs); err != nil {
				return err
			}
		}
		if dest != "" {
			return r.observe(class, dest, cs)
		}
		return r.Verify(class, cs)
	}
	return c
}

// Config is Default.Config.
func Config(class string, base *tls.Config) *tls.Config { return Default.Config(class, base) }

// ConfigFor is Default.ConfigFor.
func ConfigFor(class, dest string, base *tls.Config) *tls.Config {
	return Default.ConfigFor(class, dest, base)
}

// Conn notes the connection a database or similar client ended up with,
// whatever kind it is: a TLS connection, a Unix socket or a plain TCP
// connection.
func (r *Recorder) Conn(class, dest string, c net.Conn) {
	switch c := c.(type) {
	case *tls.Conn:
		r.Record(class, dest, c.ConnectionState())
	default:
		if a := c.RemoteAddr(); a != nil && a.Network() == "unix" {
			r.RecordUnix(class, dest)
		} else {
			r.RecordPlaintext(class, dest)
		}
	}
}
