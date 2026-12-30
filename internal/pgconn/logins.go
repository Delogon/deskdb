package pgconn

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/settings"
)

// Why logins cannot be made (Availability.Reason).
const (
	// ReasonOff: the setting pgconn.enabled is off.
	ReasonOff = "off"
	// ReasonSingleRole: the server connects as the role that owns DeskDB's
	// schema, so there is no separate process to trust with roles.
	ReasonSingleRole = "single_role"
	// ReasonNoCreateRole: the maintenance process runs, but its role may not
	// create roles (CreateRoleSQL).
	ReasonNoCreateRole = "no_createrole"
	// ReasonNoMaintain: no maintenance process has checked the logins lately.
	ReasonNoMaintain = "no_maintain"
)

// CreateRoleSQL is the statement a superuser runs once when the reason is
// ReasonNoCreateRole.
const CreateRoleSQL = "ALTER ROLE " + db.RoleOwner + " CREATEROLE;"

// maintainGrace is how old the last check may be: three of its runs.
const maintainGrace = 15 * time.Minute

// Availability says whether logins can be made on this instance.
type Availability struct {
	OK bool
	// Reason is one of the Reason codes above, or empty.
	Reason string
}

// reasonText is the refusal for a person.
var reasonText = map[string]string{
	ReasonOff:          "PostgreSQL connections are switched off on this instance.",
	ReasonSingleRole:   "PostgreSQL connections need the setup with separate database roles.",
	ReasonNoCreateRole: "PostgreSQL connections are not available: DeskDB's owner role may not create roles.",
	ReasonNoMaintain:   "PostgreSQL connections are not available: the maintenance process is not running.",
}

// NewLogin is a login to make.
type NewLogin struct {
	Kind Kind
	// OwnerUserID is the person the login belongs to; required for KindRead.
	OwnerUserID *uuid.UUID
	// Database is the login's own database (DatabaseName); KindApp only.
	Database string
	// ConnLimit is how many sessions it may have; 0 takes the setting.
	ConnLimit int
}

// applyArgs is the payload of KindApply. It never carries a password.
type applyArgs struct {
	LoginID uuid.UUID `json:"loginId"`
}

// Logins is the server's side: it records what logins should be. See the
// package comment.
type Logins struct {
	pool     *pgxpool.Pool
	settings *settings.Store
	log      *slog.Logger
	apply    jobs.Kind[applyArgs]
}

// loginColumns are the columns scanLogin reads.
const loginColumns = `id, kind, role_name, owner_user_id, COALESCE(database_name, ''), state, conn_limit, created_at,
	rotated_at, disabled_at, disabled_reason, last_seen_at, last_error,
	NOT password_set AND pending_verifier IS NULL, version, COALESCE(pending_verifier, ''), end_sessions`

func scanLogin(row pgx.CollectableRow) (Login, error) {
	var l Login
	err := row.Scan(&l.ID, &l.Kind, &l.Role, &l.OwnerUserID, &l.Database, &l.State, &l.ConnLimit, &l.CreatedAt,
		&l.RotatedAt, &l.DisabledAt, &l.DisabledReason, &l.LastSeenAt, &l.LastError, &l.NeedsPassword, &l.version, &l.verifier, &l.endSessions)
	return l, err
}

// readLogin reads one login; suffix is "" or "FOR UPDATE".
func readLogin(ctx context.Context, q db.Querier, id uuid.UUID, suffix string) (Login, error) {
	rows, err := q.Query(ctx, `SELECT `+loginColumns+` FROM deskdb.pg_logins WHERE id = $1 `+suffix, id)
	if err != nil {
		return Login{}, fmt.Errorf("pgconn: read the login: %w", err)
	}
	l, err := pgx.CollectExactlyOneRow(rows, scanLogin)
	if errors.Is(err, pgx.ErrNoRows) {
		return Login{}, kernel.NotFound("connection")
	}
	if err != nil {
		return Login{}, fmt.Errorf("pgconn: read the login: %w", err)
	}
	return l, nil
}

// Available says whether logins can be made, and why not.
func (s *Logins) Available(ctx context.Context) Availability {
	av, err := s.available(ctx, s.pool)
	if err != nil {
		s.log.Warn("pgconn: could not tell whether logins can be made", "err", err)
		return Availability{Reason: ReasonNoMaintain}
	}
	return av
}

func (s *Logins) available(ctx context.Context, q db.Querier) (Availability, error) {
	on, err := s.settings.Bool(ctx, KeyEnabled)
	if err != nil {
		return Availability{}, err
	}
	if !on {
		return Availability{Reason: ReasonOff}, nil
	}
	var single, fresh, can bool
	// The role's right is read now, not as the last check saw it, so that the
	// answer changes as soon as a superuser has granted it.
	err = q.QueryRow(ctx, `
		SELECT (SELECT rolsuper FROM pg_roles WHERE rolname = current_user)
		       OR COALESCE((SELECT pg_has_role(current_user, nspowner, 'USAGE') FROM pg_namespace WHERE nspname = 'deskdb'), false),
		       COALESCE((SELECT checked_at > now() - $1 * interval '1 second' FROM deskdb.pgconn_state), false),
		       COALESCE((SELECT r.rolcreaterole OR r.rolsuper FROM deskdb.pgconn_state s JOIN pg_roles r ON r.rolname = s.manager_role), false)`,
		maintainGrace.Seconds()).Scan(&single, &fresh, &can)
	switch {
	case err != nil:
		return Availability{}, fmt.Errorf("pgconn: read the availability: %w", err)
	case single:
		return Availability{Reason: ReasonSingleRole}, nil
	case !fresh:
		return Availability{Reason: ReasonNoMaintain}, nil
	case !can:
		return Availability{Reason: ReasonNoCreateRole}, nil
	}
	return Availability{OK: true}, nil
}

// require refuses while logins cannot be made. With offIsFine the setting
// alone does not refuse.
func (s *Logins) require(ctx context.Context, tx pgx.Tx, offIsFine bool) error {
	av, err := s.available(ctx, tx)
	if err != nil {
		return err
	}
	if av.OK || offIsFine && av.Reason == ReasonOff {
		return nil
	}
	return kernel.Conflict(reasonText[av.Reason])
}

// Create records a login and queues the job that makes it. The password is
// returned once and kept nowhere. The login works when its state is
// StateActive, usually within a few seconds of the commit.
func (s *Logins) Create(ctx context.Context, tx pgx.Tx, n NewLogin) (Login, string, error) {
	if err := s.require(ctx, tx, false); err != nil {
		return Login{}, "", err
	}
	limitKey := KeyReadConnectionLimit
	switch n.Kind {
	case KindRead:
		if n.OwnerUserID == nil || n.Database != "" {
			return Login{}, "", errors.New("pgconn: a read login needs an owner and has no database")
		}
	case KindApp:
		if !ValidDatabase(n.Database) {
			return Login{}, "", kernel.Invalid("This is not a name for an app database.")
		}
		limitKey = KeyAppConnectionLimit
	default:
		return Login{}, "", fmt.Errorf("pgconn: unknown kind %q", n.Kind)
	}
	if n.ConnLimit == 0 {
		v, err := s.settings.Int(ctx, limitKey)
		if err != nil {
			return Login{}, "", err
		}
		n.ConnLimit = int(v)
	}
	if n.ConnLimit < 1 || n.ConnLimit > maxConnLimit {
		return Login{}, "", kernel.Invalid(fmt.Sprintf("Enter a connection limit from 1 to %d.", maxConnLimit))
	}
	if err := s.reserve(ctx, tx, n.ConnLimit); err != nil { // PC07
		return Login{}, "", err
	}
	role, err := newRoleName(n.Kind)
	if err != nil {
		return Login{}, "", err
	}
	password, ver, err := newCredentials()
	if err != nil {
		return Login{}, "", err
	}
	id := kernel.NewID()
	if _, err := tx.Exec(ctx, `
		INSERT INTO deskdb.pg_logins (id, kind, role_name, owner_user_id, database_name, conn_limit, pending_verifier)
		VALUES ($1, $2, $3, $4, NULLIF($5, ''), $6, $7)`,
		id, n.Kind, role, n.OwnerUserID, n.Database, n.ConnLimit, ver); err != nil {
		if db.IsUniqueViolation(err) {
			return Login{}, "", kernel.Conflict("There is already an app database with this name.")
		}
		return Login{}, "", fmt.Errorf("pgconn: record the login: %w", err)
	}
	l, err := s.enqueue(ctx, tx, id)
	return l, password, err
}

// Rotate gives the login a new password, returned once. The old password
// stops working and open sessions end when the job has run. A login that was
// made again after a restore (ReasonRestored), or that failed, comes back
// with it; one that somebody or the check disabled stays disabled.
func (s *Logins) Rotate(ctx context.Context, tx pgx.Tx, id uuid.UUID) (string, error) {
	l, err := s.forChange(ctx, tx, id)
	if err != nil {
		return "", err
	}
	state := StatePending
	comesBack := l.State == StateFailed || l.State == StateDisabled && l.DisabledReason == ReasonRestored
	if l.State == StateDisabled && !comesBack {
		state = StateDisabled
	}
	if err := s.require(ctx, tx, !comesBack); err != nil {
		return "", err
	}
	if comesBack { // PC07: it counts again
		if err := s.reserve(ctx, tx, l.ConnLimit); err != nil {
			return "", err
		}
	}
	password, ver, err := newCredentials()
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE deskdb.pg_logins SET pending_verifier = $2, rotated_at = now(), state = $3, last_error = '',
			disabled_at = CASE WHEN $3 = 'disabled' THEN disabled_at END,
			disabled_reason = CASE WHEN $3 = 'disabled' THEN disabled_reason ELSE '' END,
			version = version + 1, updated_at = now()
		WHERE id = $1`, id, ver, string(state)); err != nil {
		return "", fmt.Errorf("pgconn: record the new password: %w", err)
	}
	_, err = s.enqueue(ctx, tx, id)
	return password, err
}

// Disable switches the login off and ends its sessions. reason is a short
// code for people and programs (StateDisabled). What the login could see or
// owns stays, so that Enable brings it back.
func (s *Logins) Disable(ctx context.Context, tx pgx.Tx, id uuid.UUID, reason string) error {
	if _, err := s.forChange(ctx, tx, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE deskdb.pg_logins SET state = 'disabled', disabled_at = COALESCE(disabled_at, now()), disabled_reason = $2,
			version = version + 1, updated_at = now()
		WHERE id = $1`, id, kernel.ClipBytes(reason, 100)); err != nil {
		return fmt.Errorf("pgconn: disable the login: %w", err)
	}
	_, err := s.enqueue(ctx, tx, id)
	return err
}

// Enable switches a disabled or failed login on again, after the same checks
// as a new one. It refuses when the role has no password (NeedsPassword):
// Rotate is the way back then.
func (s *Logins) Enable(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	l, err := s.forChange(ctx, tx, id)
	if err != nil {
		return err
	}
	if l.State != StateDisabled && l.State != StateFailed {
		return nil
	}
	if err := s.require(ctx, tx, false); err != nil {
		return err
	}
	if l.NeedsPassword {
		return kernel.Conflict("Set a new password to use this connection again.")
	}
	if err := s.reserve(ctx, tx, l.ConnLimit); err != nil { // PC07
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE deskdb.pg_logins SET state = 'pending', disabled_at = NULL, disabled_reason = '', last_error = '',
			version = version + 1, updated_at = now()
		WHERE id = $1`, id); err != nil {
		return fmt.Errorf("pgconn: enable the login: %w", err)
	}
	_, err = s.enqueue(ctx, tx, id)
	return err
}

// Drop removes the login for good: its sessions, what its Provisioner made,
// the role and, last, the row. Dropping one that is being dropped is fine.
func (s *Logins) Drop(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	if _, err := readLogin(ctx, tx, id, "FOR UPDATE"); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE deskdb.pg_logins SET state = 'dropping', pending_verifier = NULL, version = version + 1, updated_at = now()
		WHERE id = $1`, id); err != nil {
		return fmt.Errorf("pgconn: drop the login: %w", err)
	}
	_, err := s.enqueue(ctx, tx, id)
	return err
}

// Refresh asks for Provision again without changing the login, after a change
// that affects what it may see. Disabled logins are left alone: Provision
// runs when they are enabled.
func (s *Logins) Refresh(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	l, err := readLogin(ctx, tx, id, "FOR UPDATE")
	if err != nil {
		return err
	}
	if l.State != StateActive && l.State != StatePending {
		return nil
	}
	// A new version: a job that is at work may have read the old rules.
	if _, err := tx.Exec(ctx, `UPDATE deskdb.pg_logins SET version = version + 1, updated_at = now() WHERE id = $1`, id); err != nil {
		return fmt.Errorf("pgconn: refresh the login: %w", err)
	}
	_, err = s.enqueue(ctx, tx, id)
	return err
}

// Get reads one login; q is the caller's transaction or the pool.
func (s *Logins) Get(ctx context.Context, q db.Querier, id uuid.UUID) (Login, error) {
	return readLogin(ctx, q, id, "")
}

// ConnectionURL is the connection string to show with a password from Create
// or Rotate, from the settings pgconn.public_host, public_port and
// sslmode_hint. While no host is set it names localhost.
func (s *Logins) ConnectionURL(ctx context.Context, l Login, password string) (string, error) {
	host, err := s.settings.String(ctx, KeyPublicHost)
	if err != nil {
		return "", err
	}
	port, err := s.settings.Int(ctx, KeyPublicPort)
	if err != nil {
		return "", err
	}
	mode, err := s.settings.String(ctx, KeySSLModeHint)
	if err != nil {
		return "", err
	}
	if host == "" {
		host = "localhost"
	}
	database := l.Database
	if l.Kind == KindRead {
		database = s.pool.Config().ConnConfig.Database
	}
	u := url.URL{
		Scheme: "postgresql", User: url.UserPassword(l.Role, password),
		Host: net.JoinHostPort(host, strconv.FormatInt(port, 10)), Path: "/" + database,
		RawQuery: url.Values{"sslmode": {mode}}.Encode(),
	}
	return u.String(), nil
}

// forChange locks the login's row; one that is being dropped is gone.
func (s *Logins) forChange(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Login, error) {
	l, err := readLogin(ctx, tx, id, "FOR UPDATE")
	if err == nil && l.State == StateDropping {
		return Login{}, kernel.NotFound("connection")
	}
	return l, err
}

// enqueue queues the job for a login and returns the login as it is now.
func (s *Logins) enqueue(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Login, error) {
	if _, err := s.apply.Enqueue(ctx, tx, applyArgs{LoginID: id}); err != nil {
		return Login{}, err
	}
	return readLogin(ctx, tx, id, "")
}

func newCredentials() (password, ver string, err error) {
	if password, err = newPassword(); err != nil {
		return "", "", err
	}
	ver, err = verifier(password)
	return password, ver, err
}
