package pgconn

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// Read connections (docs/POSTGRES.md, "Read connections"). A member gets a
// login of the kind KindRead whose schema holds views of what they may read in
// one base: read_views.go builds them.
//
// How the views follow the member's rights:
//
//  1. The transaction that changes a table, field, rule, role, membership,
//     personal-data flag or account writes a mark for each connection it
//     concerns (deskdb.pg_read_changes) and queues its job. Triggers do that
//     (migration 0101), so no code path has to remember it.
//  2. While there is a mark that may have taken something away, the condition
//     of every view raises an error (condition). So access that was taken away
//     is gone for the first statement after the commit, whether or not the
//     maintenance process runs.
//  3. The job builds the views again and removes the marks it had seen before
//     it read the rights. A mark written later stays, and has its own job.
//
// A login that has nothing to read any more is disabled by that job, which
// also ends its sessions.

// Reasons for StateDisabled of a read connection, besides those of the package.
const (
	// ReasonNoAccess: the member left the workspace.
	ReasonNoAccess = "no_access"
	// ReasonTwoFactor: the workspace requires two factors, and the session that
	// made the connection had only one.
	ReasonTwoFactor = "two_factor"
	// ReasonExpired: its time is over.
	ReasonExpired = "expired"
)

// maxPerMember bounds the connections of one member to one base: each is a
// PostgreSQL role with sessions of its own.
const maxPerMember = 10

// The sweep of the server process.
const (
	KindReadSweep     = "pgconn.read_sweep"
	readSweepSchedule = "pgconn-read-sweep"
	readSweepSpec     = "@every 1m"
	// staleAfter is how long a mark may wait before the sweep asks again.
	staleAfter = 30 * time.Second
)

// Access resolves what a member may see (tables.Service).
type Access interface {
	AccessForMember(ctx context.Context, q db.Querier, baseID uuid.UUID, m authz.Membership) (*tables.Access, error)
}

// Reads makes read connections. It is the Provisioner of KindRead.
type Reads struct {
	pool    *pgxpool.Pool
	logins  *Logins
	manager *Manager
	access  Access
	log     *slog.Logger
	// CAFile is DESKDB_POSTGRES_CA_FILE, or empty. Set it before serving.
	CAFile string
}

// NewReads registers the provisioner and the sweep, so call it before the
// queue starts.
func NewReads(s *Service, q *jobs.Queue, access Access) (*Reads, error) {
	r := &Reads{pool: s.pool, logins: s.Logins, manager: s.Manager, access: access, log: s.Logins.log}
	s.RegisterProvisioner(KindRead, r)
	sweep := jobs.Register(q, KindReadSweep, jobs.KindOptions{
		MaxAttempts: 1, Timeout: time.Minute, MaxConcurrent: 1, ReadOnly: jobs.ReadOnlyKeep,
	}, func(ctx context.Context, _ jobs.Job[struct{}]) error { return r.Sweep(ctx) })
	return r, sweep.Every(readSweepSchedule, readSweepSpec, struct{}{})
}

// connection is one row of deskdb.pg_read_connections with its login's.
type connection struct {
	api.PgConnection
	LoginID     uuid.UUID
	WorkspaceID uuid.UUID
	twoFactor   bool
	fingerprint string
	// What is wrong with it, as far as this row's neighbours tell.
	userActive, wantsTwoFactor, expired bool
}

const readConnections = `
	SELECT c.id, c.base_id, c.name, c.user_id, u.name, l.role_name, l.state, l.disabled_reason,
	       EXISTS (SELECT 1 FROM deskdb.pg_read_changes m WHERE m.connection_id = c.id AND m.kind <> 'grow'),
	       c.include_personal, c.expires_at, c.created_at, l.rotated_at, l.last_seen_at,
	       c.login_id, b.workspace_id, c.two_factor, c.fingerprint,
	       u.disabled_at IS NULL, w.require_two_factor AND NOT c.two_factor, COALESCE(c.expires_at <= now(), false)
	FROM deskdb.pg_read_connections c
	JOIN deskdb.pg_logins l ON l.id = c.login_id
	JOIN deskdb.users u ON u.id = c.user_id
	JOIN deskdb.bases b ON b.id = c.base_id
	JOIN deskdb.workspaces w ON w.id = b.workspace_id
	WHERE `

func queryConnections(ctx context.Context, q db.Querier, where string, args ...any) ([]connection, error) {
	rows, err := q.Query(ctx, readConnections+where, args...)
	if err != nil {
		return nil, fmt.Errorf("pgconn: read the connections: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (connection, error) {
		var c connection
		err := row.Scan(&c.ID, &c.BaseID, &c.Name, &c.UserID, &c.UserName, &c.Role, &c.State, &c.Reason, &c.Updating,
			&c.PersonalData, &c.ExpiresAt, &c.CreatedAt, &c.RotatedAt, &c.LastSeenAt,
			&c.LoginID, &c.WorkspaceID, &c.twoFactor, &c.fingerprint, &c.userActive, &c.wantsTwoFactor, &c.expired)
		c.Schema = SchemaOf(c.Role)
		c.Updating = c.Updating && (c.State == string(StateActive) || c.State == string(StatePending))
		return c, err
	})
	if err != nil {
		return nil, fmt.Errorf("pgconn: read the connections: %w", err)
	}
	return out, nil
}

func oneConnection(ctx context.Context, q db.Querier, where string, args ...any) (connection, error) {
	list, err := queryConnections(ctx, q, where, args...)
	if err != nil {
		return connection{}, err
	}
	if len(list) == 0 {
		return connection{}, kernel.NotFound("connection")
	}
	return list[0], nil
}

// newConnection is what Create needs.
type newConnection struct {
	BaseID, WorkspaceID, UserID uuid.UUID
	Name                        string
	PersonalData, TwoFactor     bool
	ExpiresAt                   *time.Time
}

func (r *Reads) insert(ctx context.Context, tx pgx.Tx, n newConnection) (connection, string, error) {
	n.Name = strings.TrimSpace(n.Name)
	if n.Name == "" || len([]rune(n.Name)) > 100 {
		return connection{}, "", kernel.InvalidWithCode("", "name", "Enter a name of up to 100 characters.")
	}
	if n.ExpiresAt != nil && !n.ExpiresAt.After(time.Now()) {
		return connection{}, "", kernel.InvalidWithCode("", "expiresAt", "Choose a time in the future.")
	}
	var have int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM deskdb.pg_read_connections WHERE base_id = $1 AND user_id = $2`, n.BaseID, n.UserID).Scan(&have); err != nil {
		return connection{}, "", fmt.Errorf("pgconn: count the connections: %w", err)
	}
	if have >= maxPerMember {
		return connection{}, "", kernel.Conflict(fmt.Sprintf("You have %d read connections to this base. Revoke one you no longer use first.", have))
	}
	l, password, err := r.logins.Create(ctx, tx, NewLogin{Kind: KindRead, OwnerUserID: &n.UserID})
	if err != nil {
		return connection{}, "", err
	}
	id := kernel.NewID()
	if _, err := tx.Exec(ctx, `
		INSERT INTO deskdb.pg_read_connections (id, login_id, base_id, user_id, name, include_personal, two_factor, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		id, l.ID, n.BaseID, n.UserID, n.Name, n.PersonalData, n.TwoFactor, n.ExpiresAt); err != nil {
		return connection{}, "", fmt.Errorf("pgconn: record the connection: %w", err)
	}
	c, err := oneConnection(ctx, tx, `c.id = $1`, id)
	return c, password, err
}

// rotate sets a new password and brings a connection back that was disabled
// or failed: the job checks the member's rights and the role before it opens.
func (r *Reads) rotate(ctx context.Context, tx pgx.Tx, c connection, twoFactor bool) (connection, string, error) {
	if c.expired {
		return connection{}, "", kernel.Conflict("This connection has expired. Create a new one.")
	}
	if _, err := tx.Exec(ctx, `UPDATE deskdb.pg_read_connections SET two_factor = $2 WHERE id = $1`, c.ID, twoFactor); err != nil {
		return connection{}, "", fmt.Errorf("pgconn: record the sign-in: %w", err)
	}
	password, err := r.logins.Rotate(ctx, tx, c.LoginID)
	if err != nil {
		return connection{}, "", err
	}
	if err := r.logins.Enable(ctx, tx, c.LoginID); err != nil {
		return connection{}, "", err
	}
	c, err = oneConnection(ctx, tx, `c.id = $1`, c.ID)
	return c, password, err
}

// revoke removes a connection. The views refuse every statement from the
// commit on, and a trigger has the login dropped.
func (r *Reads) revoke(ctx context.Context, tx pgx.Tx, c connection) error {
	if _, err := tx.Exec(ctx, `DELETE FROM deskdb.pg_read_connections WHERE id = $1`, c.ID); err != nil {
		return fmt.Errorf("pgconn: revoke the connection: %w", err)
	}
	return nil
}

// Sweep disables the connections whose time is over and asks again for views
// that stayed behind, which a build that could not get at the tables leaves.
func (r *Reads) Sweep(ctx context.Context) error {
	live := `l.state IN ('active', 'pending') AND `
	over, err := queryConnections(ctx, r.pool, live+`c.expires_at <= now()`)
	if err != nil {
		return err
	}
	var errs []error
	for _, c := range over {
		errs = append(errs, pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
			if err := r.logins.Disable(ctx, tx, c.LoginID, ReasonExpired); err != nil {
				if kernel.AsNotFound(err) {
					return nil // revoked meanwhile
				}
				return err
			}
			return recordDisable(ctx, tx, c, ReasonExpired)
		}))
	}
	behind, err := queryConnections(ctx, r.pool, live+`EXISTS (
		SELECT 1 FROM deskdb.pg_read_changes m WHERE m.connection_id = c.id AND m.at < now() - $1 * interval '1 second')
		AND NOT EXISTS (SELECT 1 FROM deskdb.jobs j WHERE j.kind = $2 AND j.state IN ('queued', 'running', 'failed')
		                AND j.payload->>'loginId' = c.login_id::text)`, staleAfter.Seconds(), KindApply)
	errs = append(errs, err)
	for _, c := range behind {
		errs = append(errs, pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
			err := r.logins.Refresh(ctx, tx, c.LoginID)
			if kernel.AsNotFound(err) {
				return nil
			}
			return err
		}))
	}
	_, err = r.pool.Exec(ctx, `DELETE FROM deskdb.pg_read_changes m WHERE NOT EXISTS (SELECT 1 FROM deskdb.pg_read_connections c WHERE c.id = m.connection_id)`)
	return errors.Join(append(errs, err)...)
}

// recordDisable notes that DeskDB itself switched a connection off.
func recordDisable(ctx context.Context, tx pgx.Tx, c connection, reason string) error {
	return audit.Record(ctx, tx, audit.Entry{
		WorkspaceID: &c.WorkspaceID, Action: audit.PgConnectionDisable, ObjectType: "pg_connection", ObjectID: c.ID.String(),
		Details: map[string]any{"name": c.Name, "baseId": c.BaseID.String(), "userId": c.UserID.String(), "reason": reason},
	})
}
