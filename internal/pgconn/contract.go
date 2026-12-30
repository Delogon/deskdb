// Package pgconn makes and watches the PostgreSQL logins that DeskDB hands
// out: read connections to a base (KindRead) and the owner logins of app
// databases (KindApp). It knows roles; what a login may see or own is built
// by a Provisioner, one per kind.
//
// # Two processes
//
// `deskdb serve` connects as deskdb_app, which cannot create roles. It writes
// what it wants into deskdb.pg_logins (Logins) and queues a job in the same
// transaction. `deskdb maintain`, which holds the owner role, runs the job
// (Manager) and makes the role match the row. Two kinds of job, both claimed
// only by maintain:
//
//   - KindApply takes a login id, reads the wanted state and converges. It is
//     safe to repeat and to run late: it acts on the row as it is now, one job
//     per login at a time (an advisory lock), and a wish that arrives while it
//     works wins (the row's version).
//   - KindCheck, at startup and every five minutes, compares every role with
//     its row from the catalog (check.go). A login with anything more than
//     the design gives it is disabled and an alert is raised.
//
// # Passwords
//
// The server makes the password, returns it once and keeps only PostgreSQL's
// SCRAM verifier, until the role has it. So a password is in no job, table,
// backup, audit entry or server log. Never log or store what Create and
// Rotate return.
//
// # Using it (Logins)
//
// Everything runs in the caller's transaction. Authorization, a recent
// sign-in and the audit event of the request are the caller's; the package
// audits only what it does by itself.
//
//	if av := svc.Logins.Available(ctx); !av.OK { ... av.Reason ... }
//	login, password, err := svc.Logins.Create(ctx, tx, pgconn.NewLogin{Kind: pgconn.KindRead, OwnerUserID: &user})
//	// insert the caller's own row with login.ID, commit, then show
//	url, err := svc.Logins.ConnectionURL(ctx, login, password)
//
// A caller's table refers to pg_logins with ON DELETE CASCADE or SET NULL:
// the row goes when the role has been dropped, some time after Drop. Refresh
// asks for Provision again, for example after a change of permissions.
//
// # Provisioning (Provisioner)
//
// Register one per kind with Service.RegisterProvisioner before the queue
// starts, in every process. The order when a login is made:
//
//	CREATE ROLE ... NOLOGIN  ->  Provision  ->  check  ->  LOGIN and password
//
// and when it is dropped:
//
//	NOLOGIN, sessions ended  ->  Deprovision  ->  DROP OWNED, DROP ROLE, row deleted
//
// Provision of KindRead must leave the schema SchemaOf(role), holding only
// views, with USAGE and SELECT granted to the role (CONNECT on the database is
// already granted). Provision of KindApp must leave the database
// Login.Database, owned by the role and with CONNECT revoked from PUBLIC. The
// check before LOGIN refuses anything else.
//
// The owner role administers the roles it creates but does not act as them.
// Work that needs it (CREATE DATABASE ... OWNER, DROP DATABASE) goes through
// AsLogin.
package pgconn

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Kind is the kind of a login.
type Kind string

// The kinds of login.
const (
	// KindRead reads the views of one schema of the DeskDB database.
	KindRead Kind = "read"
	// KindApp owns one database of its own.
	KindApp Kind = "app"
)

// State is what a login should be, and how far that is.
type State string

// The states of a login.
const (
	// StatePending: wanted, or its password is being changed; maintain has
	// not finished yet.
	StatePending State = "pending"
	StateActive  State = "active"
	// StateDisabled: the role cannot log in; DisabledReason says why.
	StateDisabled State = "disabled"
	// StateDropping: the role and what it owns are being removed.
	StateDropping State = "dropping"
	// StateFailed: maintain gave up (LastError). The role cannot log in.
	// Enable or Rotate tries again.
	StateFailed State = "failed"
)

// Reasons for StateDisabled that this package sets. Callers add their own.
const (
	// ReasonCheck: the self-check found more, or less, than the design.
	ReasonCheck = "check_failed"
	// ReasonRestored: the role did not exist, as after a restore, and was made
	// again without a password. Rotate brings the login back.
	ReasonRestored = "restored"
	// ReasonOwner: the person a read connection belongs to has no active
	// account any more.
	ReasonOwner = "owner_inactive"
)

// Login is one login.
type Login struct {
	ID   uuid.UUID
	Kind Kind
	// Role is the PostgreSQL role's name.
	Role        string
	OwnerUserID *uuid.UUID
	// Database is the login's own database (KindApp), else empty.
	Database       string
	State          State
	ConnLimit      int
	CreatedAt      time.Time
	RotatedAt      *time.Time
	DisabledAt     *time.Time
	DisabledReason string
	// LastSeenAt is when the check last saw a session; short sessions between
	// two checks are missed.
	LastSeenAt *time.Time
	LastError  string
	// NeedsPassword: the role has no password (it was made again after a
	// restore), so only Rotate can bring the login back.
	NeedsPassword bool

	version  int64
	verifier string // set while the role does not have the new password yet
	// endSessions: sessions that signed in with an older password may be open.
	endSessions bool
}

// Schema is the schema a read login reads.
func (l Login) Schema() string { return SchemaOf(l.Role) }

// Provisioner builds what a login of one kind may use. Both methods run in
// `deskdb maintain` with the pool of the owner role, one login at a time, and
// are repeated after a failure or a crash, so both must be idempotent.
type Provisioner interface {
	// Provision makes or updates it. It runs before the login becomes
	// active, while a new role still cannot log in, and again for an active
	// login after Rotate, Enable and Refresh.
	Provision(ctx context.Context, owner *pgxpool.Pool, l Login) error
	// Deprovision removes it, before DROP ROLE; the role may be missing
	// already. A provisioner that drops a database must check that the login
	// owns it: a name alone does not say so.
	Deprovision(ctx context.Context, owner *pgxpool.Pool, l Login) error
}

// The names.
const (
	readPrefix = "deskdb_c_"
	appPrefix  = "deskdb_a_"
	suffixLen  = 12
	// managedPattern matches every role with one of the prefixes, well formed
	// or not, for the check.
	managedPattern = `^deskdb_[ac]_`
)

var (
	roleRE     = regexp.MustCompile(`^deskdb_([ac])_([a-z2-7]{12})$`)
	slugRE     = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)
	databaseRE = regexp.MustCompile(`^app_[a-z][a-z0-9_]{0,40}$`)
)

// newRoleName returns a role name with 60 random bits.
func newRoleName(k Kind) (string, error) {
	suffix, err := newSuffix()
	if err != nil {
		return "", err
	}
	switch k {
	case KindRead:
		return readPrefix + suffix, nil
	case KindApp:
		return appPrefix + suffix, nil
	}
	return "", fmt.Errorf("pgconn: unknown kind %q", k)
}

func newSuffix() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return strings.ToLower(base32.StdEncoding.EncodeToString(b[:]))[:suffixLen], nil
}

// KindOfRole returns the kind a role name belongs to, or false when it is not
// a well-formed name of a login.
func KindOfRole(role string) (Kind, bool) {
	m := roleRE.FindStringSubmatch(role)
	if m == nil {
		return "", false
	}
	if m[1] == "c" {
		return KindRead, true
	}
	return KindApp, true
}

// SchemaOf returns the schema of a read login's views, c_<suffix>, or "" for
// any other role.
func SchemaOf(role string) string {
	if k, ok := KindOfRole(role); !ok || k != KindRead {
		return ""
	}
	return "c_" + strings.TrimPrefix(role, readPrefix)
}

// DatabaseName returns the database of an app slug, app_<slug>.
func DatabaseName(slug string) (string, error) {
	if !slugRE.MatchString(slug) {
		return "", errors.New("a database name starts with a letter and has up to 41 lower-case letters, digits and underscores")
	}
	return "app_" + slug, nil
}

// ValidDatabase reports whether name is one DatabaseName can return.
func ValidDatabase(name string) bool { return databaseRE.MatchString(name) }

// validate refuses a row that this package did not write. The server can
// write rows, so the process that creates roles does not rely on them.
func (l Login) validate() error {
	k, ok := KindOfRole(l.Role)
	switch {
	case !ok || k != l.Kind:
		return errors.New("the login has a role name that DeskDB does not make")
	case l.Kind == KindApp && !ValidDatabase(l.Database), l.Kind == KindRead && l.Database != "":
		return errors.New("the login has a database name that DeskDB does not make")
	case l.ConnLimit < 1 || l.ConnLimit > maxConnLimit:
		return errors.New("the login has a connection limit out of range")
	case l.verifier != "" && !verifierRE.MatchString(l.verifier):
		return errors.New("the login has a password verifier that cannot be read")
	}
	return nil
}
