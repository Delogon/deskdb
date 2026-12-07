// Package invites adds people to a workspace without opening registration.
//
// An invitation is either sent to one email address or is a link that anyone
// holding it may use. Either way it names the role the person gets, expires,
// and can be revoked. Only a hash of its token is stored.
//
// The rules, beyond the role matrix (members.manage):
//
//   - Only an owner may invite an owner, and a link never makes anyone an
//     owner.
//   - Only the account with the invited address may accept an email
//     invitation, and only once.
//   - A link works until it expires, is revoked or reaches its use limit. A
//     new person who holds a link asks for an invitation by email, so that
//     every account opened through an invitation has an address its owner
//     has shown to control.
//   - An invitation is worth no more than its maker may still give: when the
//     member who made it may no longer manage members, or no longer give its
//     role, it stops working.
package invites

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/mail"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/ratelimit"
)

const (
	// tokenPrefix namespaces invitation tokens.
	tokenPrefix = "inv_"
	// resendInterval is how soon an email invitation may be sent again.
	resendInterval = time.Minute
	// keepClosed is how long a revoked, accepted or expired invitation is
	// kept before the daily cleanup removes it.
	keepClosed = 30 * 24 * time.Hour
	// invitePath is where the web app accepts an invitation. The token goes
	// in the fragment, which browsers never send to a server.
	invitePath = "/invite#"
)

// Service manages invitations.
type Service struct {
	cfg   *kernel.Config
	pool  *pgxpool.Pool
	authz *authz.Service
	auth  *auth.Service
	mail  *mail.Service
	// public limits the endpoints anyone may call, per client address.
	public *ratelimit.Limiter
}

type cleanupArgs struct{}

// New creates the service, registers its daily cleanup on the queue and
// connects it to single sign-on.
func New(cfg *kernel.Config, pool *pgxpool.Pool, authzSvc *authz.Service, authSvc *auth.Service, mailSvc *mail.Service, q *jobs.Queue) (*Service, error) {
	perMinute := max(1, cfg.Limits.SignInPerMinute)
	s := &Service{
		cfg: cfg, pool: pool, authz: authzSvc, auth: authSvc, mail: mailSvc,
		public: ratelimit.New(perMinute*4, perMinute),
	}
	cleanup := jobs.Register(q, "invitations.cleanup", jobs.KindOptions{MaxAttempts: 3, ReadOnly: jobs.ReadOnlyKeep}, s.cleanup)
	if err := cleanup.Every("invitations-cleanup", "@daily", cleanupArgs{}); err != nil {
		return nil, err
	}
	authSvc.SetInvitations(s)
	return s, nil
}

// row is an invitation as stored.
type row struct {
	ID          uuid.UUID
	WorkspaceID uuid.UUID
	Kind        string
	Email       *string
	Role        authz.Role
	ExpiresAt   time.Time
	MaxUses     *int
	Uses        int
	CreatedBy   *uuid.UUID
	LastSentAt  *time.Time
	AcceptedAt  *time.Time
	RevokedAt   *time.Time
}

const rowColumns = `id, workspace_id, kind, email, role, expires_at, max_uses, uses, created_by,
	last_sent_at, accepted_at, revoked_at`

func scanRow(r pgx.Row) (row, error) {
	var out row
	err := r.Scan(&out.ID, &out.WorkspaceID, &out.Kind, &out.Email, &out.Role, &out.ExpiresAt,
		&out.MaxUses, &out.Uses, &out.CreatedBy, &out.LastSentAt, &out.AcceptedAt, &out.RevokedAt)
	return out, err
}

// open reports whether the invitation was neither accepted nor revoked.
func (r row) open() bool { return r.AcceptedAt == nil && r.RevokedAt == nil }

// usedUp reports whether a link reached its use limit.
func (r row) usedUp() bool { return r.MaxUses != nil && r.Uses >= *r.MaxUses }

func (r row) expired(now time.Time) bool { return !now.Before(r.ExpiresAt) }

func (r row) email() string {
	if r.Email == nil {
		return ""
	}
	return *r.Email
}

// errInvalid answers for a token that is unknown, used, revoked or no longer
// backed by its maker, all in the same words.
func errInvalid() error { return kernel.NotFound("invitation") }

func errExpired() error {
	return kernel.Conflict("This invitation has expired. Ask the person who invited you for a new one.")
}

func errWrongEmail() error {
	return kernel.Forbidden("This invitation was sent to another email address. Sign in with that address to accept it.")
}

// newToken returns a fresh token and its hash.
func newToken() (string, []byte, error) {
	_, raw, err := kernel.NewToken()
	if err != nil {
		return "", nil, err
	}
	token := tokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	return token, hashToken(token), nil
}

func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// mayGive reports whether a member of the role may invite someone with the
// other role.
func mayGive(inviter, role authz.Role) bool {
	return authz.Can(inviter, authz.ActionMembersManage) && (role != authz.RoleOwner || inviter == authz.RoleOwner)
}

// lockByHash finds and locks the invitation of a token.
func lockByHash(ctx context.Context, tx pgx.Tx, token string) (row, error) {
	if len(token) < 20 || len(token) > 200 {
		return row{}, errInvalid()
	}
	r, err := scanRow(tx.QueryRow(ctx, `SELECT `+rowColumns+` FROM deskdb.invitations WHERE token_hash = $1 FOR UPDATE`, hashToken(token)))
	if errors.Is(err, pgx.ErrNoRows) {
		return row{}, errInvalid()
	}
	if err != nil {
		return row{}, fmt.Errorf("invites: find invitation: %w", err)
	}
	return r, nil
}

// lockByID finds and locks an invitation.
func lockByID(ctx context.Context, tx pgx.Tx, id uuid.UUID) (row, error) {
	r, err := scanRow(tx.QueryRow(ctx, `SELECT `+rowColumns+` FROM deskdb.invitations WHERE id = $1 FOR UPDATE`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return row{}, errInvalid()
	}
	if err != nil {
		return row{}, fmt.Errorf("invites: find invitation: %w", err)
	}
	return r, nil
}

// usable checks that an invitation may still admit someone: open, not used
// up, not expired, and still backed by its maker.
func usable(ctx context.Context, q dbtx, r row) error {
	if !r.open() || (r.Kind == "link" && r.usedUp()) {
		return errInvalid()
	}
	if r.expired(time.Now()) {
		return errExpired()
	}
	backed, err := backed(ctx, q, r)
	if err != nil {
		return err
	}
	if !backed {
		return errInvalid()
	}
	return nil
}

// dbtx is a pool or a transaction.
type dbtx interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// backed reports whether the invitation's maker may still give its role.
func backed(ctx context.Context, q dbtx, r row) (bool, error) {
	if r.CreatedBy == nil {
		return false, nil
	}
	var role authz.Role
	err := q.QueryRow(ctx, `
		SELECT role FROM deskdb.memberships WHERE workspace_id = $1 AND user_id = $2`,
		r.WorkspaceID, *r.CreatedBy).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("invites: read the inviter's role: %w", err)
	}
	return mayGive(role, r.Role), nil
}

// Admits implements auth.InvitationGate: may the invitation open an account
// for a verified email?
func (s *Service) Admits(ctx context.Context, tx pgx.Tx, invitationID uuid.UUID, email string) (bool, error) {
	r, err := lockByID(ctx, tx, invitationID)
	if err != nil {
		if kernel.AsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	if err := usable(ctx, tx, r); err != nil {
		if auth.InvitationErrorCode(err) != "" {
			return false, nil
		}
		return false, err
	}
	return r.Kind == "link" || r.email() == email, nil
}

// Accept implements auth.InvitationGate: the account joins the workspace.
func (s *Service) Accept(ctx context.Context, tx pgx.Tx, invitationID uuid.UUID, actor auth.Actor, client auth.Client) (uuid.UUID, error) {
	r, err := lockByID(ctx, tx, invitationID)
	if err != nil {
		return uuid.Nil, err
	}
	if err := usable(ctx, tx, r); err != nil {
		return uuid.Nil, err
	}
	return r.WorkspaceID, accept(ctx, tx, r, actor, client)
}

// accept makes the actor a member through a usable invitation.
func accept(ctx context.Context, tx pgx.Tx, r row, actor auth.Actor, client auth.Client) error {
	if r.Kind == "email" && !emailMatches(actor.Email, r.email()) {
		return errWrongEmail()
	}
	var current authz.Role
	err := tx.QueryRow(ctx, `
		SELECT role FROM deskdb.memberships WHERE workspace_id = $1 AND user_id = $2 FOR UPDATE`,
		r.WorkspaceID, actor.UserID).Scan(&current)
	member := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("invites: read membership: %w", err)
	}
	if member && r.Kind == "link" {
		// Already in: a link has nothing to do and counts no use.
		return nil
	}
	if !member {
		if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.memberships (workspace_id, user_id, role) VALUES ($1, $2, $3)`,
			r.WorkspaceID, actor.UserID, r.Role); err != nil {
			return fmt.Errorf("invites: add member: %w", err)
		}
	}
	if r.Kind == "email" {
		_, err = tx.Exec(ctx, `
			UPDATE deskdb.invitations SET accepted_at = now(), accepted_by = $2 WHERE id = $1`, r.ID, actor.UserID)
	} else {
		_, err = tx.Exec(ctx, `UPDATE deskdb.invitations SET uses = uses + 1 WHERE id = $1`, r.ID)
	}
	if err != nil {
		return fmt.Errorf("invites: note acceptance: %w", err)
	}
	details := map[string]any{"kind": r.Kind, "role": r.Role}
	if member {
		// An existing member keeps the role they have.
		details["role"], details["alreadyMember"] = current, true
	}
	if r.Kind == "email" {
		details["email"] = r.email()
	}
	if err := audit.Record(ctx, tx, audit.Entry{
		WorkspaceID: &r.WorkspaceID, ActorID: &actor.UserID, Action: audit.InvitationAccept,
		ObjectType: "invitation", ObjectID: r.ID.String(),
		IP: client.IP, UserAgent: client.UserAgent, Details: details,
	}); err != nil {
		return err
	}
	return announce(ctx, tx, r.WorkspaceID)
}

func emailMatches(a, b string) bool {
	na, errA := auth.NormalizeEmail(a)
	nb, errB := auth.NormalizeEmail(b)
	return errA == nil && errB == nil && na == nb
}

// announce tells open clients of the workspace that its members changed.
func announce(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID) error {
	return outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: workspaceID, Topic: outbox.TopicWorkspace, Key: workspaceID,
		Name: outbox.EventWorkspaceChanged,
	})
}

// ------------------------------------------------------------ with a token

// Preview tells the holder of a token what it invites to. An expired
// invitation is still described, so the page can say so.
func (s *Service) Preview(ctx context.Context, token string, client auth.Client) (api.InvitationPreview, error) {
	if ok, wait := s.public.Allow("preview:" + client.IP); !ok {
		return api.InvitationPreview{}, kernel.TooMany(wait)
	}
	var out api.InvitationPreview
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		r, err := lockByHash(ctx, tx, token)
		if err != nil {
			return err
		}
		switch err := usable(ctx, tx, r); {
		case err == nil:
		case auth.InvitationErrorCode(err) == "invitation_expired":
			out.Expired = true
		default:
			return err
		}
		var inviter *string
		if err := tx.QueryRow(ctx, `
			SELECT w.name, u.name
			FROM deskdb.workspaces w LEFT JOIN deskdb.users u ON u.id = $2
			WHERE w.id = $1`, r.WorkspaceID, r.CreatedBy).Scan(&out.WorkspaceName, &inviter); err != nil {
			return fmt.Errorf("invites: describe invitation: %w", err)
		}
		if inviter != nil {
			out.InvitedBy = *inviter
		}
		out.Kind, out.Role, out.Email, out.ExpiresAt = r.Kind, string(r.Role), r.email(), r.ExpiresAt
		if r.Kind == "email" {
			if err := tx.QueryRow(ctx, `
				SELECT EXISTS (SELECT 1 FROM deskdb.users WHERE lower(email) = $1)`, r.email()).Scan(&out.AccountExists); err != nil {
				return fmt.Errorf("invites: look up account: %w", err)
			}
		}
		return nil
	})
	return out, err
}

// AcceptToken makes the signed-in actor a member through a token.
func (s *Service) AcceptToken(ctx context.Context, actor auth.Actor, token string) (api.WorkspaceInfo, error) {
	var out api.WorkspaceInfo
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		r, err := lockByHash(ctx, tx, token)
		if err != nil {
			return err
		}
		if err := usable(ctx, tx, r); err != nil {
			return err
		}
		if err := accept(ctx, tx, r, actor, auth.ClientFrom(ctx)); err != nil {
			return err
		}
		return workspaceInfo(ctx, tx, r.WorkspaceID, actor.UserID, &out)
	})
	return out, err
}

func workspaceInfo(ctx context.Context, tx pgx.Tx, workspaceID, userID uuid.UUID, out *api.WorkspaceInfo) error {
	var role authz.Role
	if err := tx.QueryRow(ctx, `
		SELECT w.id, w.name, m.role
		FROM deskdb.workspaces w JOIN deskdb.memberships m ON m.workspace_id = w.id
		WHERE w.id = $1 AND m.user_id = $2`, workspaceID, userID).Scan(&out.ID, &out.Name, &role); err != nil {
		return fmt.Errorf("invites: read workspace: %w", err)
	}
	out.Role, out.Capabilities = string(role), authz.Capabilities(role)
	return nil
}

// SignUp opens an account through an email invitation and signs it in. It
// works while registration is closed: the token in the email shows that the
// person controls the address.
func (s *Service) SignUp(ctx context.Context, in api.InvitationRegister, client auth.Client) (auth.Session, string, error) {
	if ok, wait := s.public.Allow("register:" + client.IP); !ok {
		return auth.Session{}, "", kernel.TooMany(wait)
	}
	var (
		session auth.Session
		cookie  string
	)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		r, err := lockByHash(ctx, tx, in.Token)
		if err != nil {
			return err
		}
		if r.Kind != "email" {
			return kernel.Invalid("Enter your email address to receive an invitation by email.")
		}
		if err := usable(ctx, tx, r); err != nil {
			return err
		}
		actor, err := s.auth.CreateAccount(ctx, tx, r.email(), in.Name, in.Password, "invitation", client)
		if err != nil {
			return err
		}
		if err := accept(ctx, tx, r, actor, client); err != nil {
			return err
		}
		session, cookie, err = s.auth.OpenSession(ctx, tx, actor, client)
		return err
	})
	return session, cookie, err
}

// Request sends an email invitation to someone who holds a link. The answer
// is the same whether or not the address has an account or is a member, so
// a link does not tell who uses the server.
func (s *Service) Request(ctx context.Context, in api.InvitationRequest, client auth.Client) error {
	if ok, wait := s.public.Allow("request:" + client.IP); !ok {
		return kernel.TooMany(wait)
	}
	email, err := auth.NormalizeEmail(in.Email)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		link, err := lockByHash(ctx, tx, in.Token)
		if err != nil {
			return err
		}
		if link.Kind != "link" {
			return errInvalid()
		}
		if err := usable(ctx, tx, link); err != nil {
			return err
		}
		var member bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM deskdb.memberships m JOIN deskdb.users u ON u.id = m.user_id
				WHERE m.workspace_id = $1 AND lower(u.email) = $2)`, link.WorkspaceID, email).Scan(&member); err != nil {
			return fmt.Errorf("invites: check membership: %w", err)
		}
		if member {
			return nil
		}
		_, err = scanRow(tx.QueryRow(ctx, `
			SELECT `+rowColumns+` FROM deskdb.invitations
			WHERE workspace_id = $1 AND kind = 'email' AND email = $2
			  AND accepted_at IS NULL AND revoked_at IS NULL
			FOR UPDATE`, link.WorkspaceID, email))
		switch {
		case err == nil:
			// Someone invited this address by name already. A link must not
			// resend, revive or re-attribute that invitation; the answer is
			// the same as for a new request, and nothing changes.
			return nil
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("invites: find invitation: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.invitations SET uses = uses + 1 WHERE id = $1`, link.ID); err != nil {
			return fmt.Errorf("invites: count link use: %w", err)
		}
		r := row{
			ID: kernel.NewID(), WorkspaceID: link.WorkspaceID, Kind: "email", Email: &email, Role: link.Role,
			CreatedBy: link.CreatedBy,
		}
		return s.insert(ctx, tx, r, &link.ID, nil, in.Language, client)
	})
}

// StartSSO begins a sign-in through an identity provider that accepts the
// invitation when it comes back. The provider's verified email must match an
// email invitation; a link admits any verified identity.
func (s *Service) StartSSO(ctx context.Context, provider, token string, client auth.Client) (redirect, cookie string, err error) {
	if ok, wait := s.public.Allow("sso:" + client.IP); !ok {
		return "", "", kernel.TooMany(wait)
	}
	var id uuid.UUID
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		r, err := lockByHash(ctx, tx, token)
		if err != nil {
			return err
		}
		id = r.ID
		return usable(ctx, tx, r)
	})
	if err != nil {
		return "", "", err
	}
	return s.auth.StartInvitationSSO(ctx, provider, id)
}

// --------------------------------------------------------- in a workspace

// List returns a workspace's invitations that were neither accepted nor
// revoked, newest first.
func (s *Service) List(ctx context.Context, actor auth.Actor, workspaceID uuid.UUID) ([]api.Invitation, error) {
	if err := s.authz.Check(ctx, actor.UserID, workspaceID, authz.ActionMembersManage); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT i.id, i.workspace_id, i.kind, i.email, i.role, i.expires_at, i.max_uses, i.uses, i.created_by,
		       i.last_sent_at, i.accepted_at, i.revoked_at, i.created_at, coalesce(u.name, '')
		FROM deskdb.invitations i LEFT JOIN deskdb.users u ON u.id = i.created_by
		WHERE i.workspace_id = $1 AND i.accepted_at IS NULL AND i.revoked_at IS NULL
		ORDER BY i.created_at DESC, i.id DESC`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("invites: list: %w", err)
	}
	defer rows.Close()
	out := []api.Invitation{}
	now := time.Now()
	for rows.Next() {
		var (
			r         row
			createdAt time.Time
			inviter   string
		)
		if err := rows.Scan(&r.ID, &r.WorkspaceID, &r.Kind, &r.Email, &r.Role, &r.ExpiresAt, &r.MaxUses, &r.Uses,
			&r.CreatedBy, &r.LastSentAt, &r.AcceptedAt, &r.RevokedAt, &createdAt, &inviter); err != nil {
			return nil, fmt.Errorf("invites: list: %w", err)
		}
		out = append(out, describe(r, createdAt, inviter, now))
	}
	return out, rows.Err()
}

func describe(r row, createdAt time.Time, inviter string, now time.Time) api.Invitation {
	status := "pending"
	switch {
	case r.Kind == "link" && r.usedUp():
		status = "used"
	case r.expired(now):
		status = "expired"
	}
	return api.Invitation{
		ID: r.ID, Kind: r.Kind, Email: r.email(), Role: string(r.Role), Status: status,
		ExpiresAt: r.ExpiresAt, CreatedAt: createdAt, InvitedBy: inviter,
		MaxUses: r.MaxUses, Uses: r.Uses, LastSentAt: r.LastSentAt,
	}
}

// Invite sends an invitation to one email address.
func (s *Service) Invite(ctx context.Context, actor auth.Actor, workspaceID uuid.UUID, in api.InvitationCreate) (api.Invitation, error) {
	me, err := s.authz.Require(ctx, actor.UserID, workspaceID, authz.ActionMembersManage)
	if err != nil {
		return api.Invitation{}, err
	}
	role := authz.Role(in.Role)
	if !role.Valid() {
		return api.Invitation{}, kernel.Invalid("Choose owner, admin, editor, commenter or viewer.")
	}
	if !mayGive(me.Role, role) {
		return api.Invitation{}, kernel.Forbidden("Only an owner can invite an owner.")
	}
	email, err := auth.NormalizeEmail(in.Email)
	if err != nil {
		return api.Invitation{}, err
	}
	client := auth.ClientFrom(ctx)
	r := row{ID: kernel.NewID(), WorkspaceID: workspaceID, Kind: "email", Email: &email, Role: role, CreatedBy: &actor.UserID}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var member bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM deskdb.memberships m JOIN deskdb.users u ON u.id = m.user_id
				WHERE m.workspace_id = $1 AND lower(u.email) = $2)`, workspaceID, email).Scan(&member); err != nil {
			return fmt.Errorf("invites: check membership: %w", err)
		}
		if member {
			return kernel.Conflict("This person is already a member of the workspace.")
		}
		existing, err := scanRow(tx.QueryRow(ctx, `
			SELECT `+rowColumns+` FROM deskdb.invitations
			WHERE workspace_id = $1 AND kind = 'email' AND email = $2
			  AND accepted_at IS NULL AND revoked_at IS NULL
			FOR UPDATE`, workspaceID, email))
		switch {
		case err == nil && !existing.expired(time.Now()):
			return kernel.Conflict("This address already has an open invitation. Resend it instead.")
		case err == nil:
			// An expired invitation makes way for the new one.
			if _, err := tx.Exec(ctx, `
				UPDATE deskdb.invitations SET revoked_at = now(), revoked_by = $2 WHERE id = $1`,
				existing.ID, actor.UserID); err != nil {
				return fmt.Errorf("invites: replace expired invitation: %w", err)
			}
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("invites: find invitation: %w", err)
		}
		return s.insert(ctx, tx, r, nil, &actor.UserID, in.Language, client)
	})
	if err != nil {
		return api.Invitation{}, err
	}
	return s.get(ctx, r.ID)
}

// insert stores an email invitation, sends it and audits it. linkID is the
// link it was asked for through; actorID who made it, if anyone signed in.
func (s *Service) insert(ctx context.Context, tx pgx.Tx, r row, linkID, actorID *uuid.UUID, lang string, client auth.Client) error {
	token, hash, err := newToken()
	if err != nil {
		return err
	}
	r.ExpiresAt = time.Now().Add(s.cfg.InvitationTTL).UTC().Truncate(time.Second)
	_, err = tx.Exec(ctx, `
		INSERT INTO deskdb.invitations (id, workspace_id, kind, email, role, token_hash, expires_at, link_id, created_by, last_sent_at)
		VALUES ($1, $2, 'email', $3, $4, $5, $6, $7, $8, now())`,
		r.ID, r.WorkspaceID, r.email(), r.Role, hash, r.ExpiresAt, linkID, r.CreatedBy)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return kernel.Conflict("This address already has an open invitation. Resend it instead.")
	}
	if err != nil {
		return fmt.Errorf("invites: create invitation: %w", err)
	}
	if err := s.sendMail(ctx, tx, r, token, lang); err != nil {
		return err
	}
	details := map[string]any{"kind": "email", "email": r.email(), "role": r.Role}
	action := audit.InvitationCreate
	if linkID != nil {
		action = audit.InvitationRequest
		details["link"] = linkID.String()
	}
	return audit.Record(ctx, tx, audit.Entry{
		WorkspaceID: &r.WorkspaceID, ActorID: actorID, Action: action,
		ObjectType: "invitation", ObjectID: r.ID.String(),
		IP: client.IP, UserAgent: client.UserAgent, Details: details,
	})
}

// send gives an email invitation a new token and expiry, and sends it again.
// sender becomes the invitation's maker.
func (s *Service) send(ctx context.Context, tx pgx.Tx, r row, sender uuid.UUID, lang string, client auth.Client, action audit.Action, actorID *uuid.UUID) error {
	token, hash, err := newToken()
	if err != nil {
		return err
	}
	r.ExpiresAt = time.Now().Add(s.cfg.InvitationTTL).UTC().Truncate(time.Second)
	r.CreatedBy = &sender
	if _, err := tx.Exec(ctx, `
		UPDATE deskdb.invitations
		SET token_hash = $2, expires_at = $3, created_by = $4, last_sent_at = now()
		WHERE id = $1`, r.ID, hash, r.ExpiresAt, sender); err != nil {
		return fmt.Errorf("invites: renew invitation: %w", err)
	}
	if err := s.sendMail(ctx, tx, r, token, lang); err != nil {
		return err
	}
	return audit.Record(ctx, tx, audit.Entry{
		WorkspaceID: &r.WorkspaceID, ActorID: actorID, Action: action,
		ObjectType: "invitation", ObjectID: r.ID.String(),
		IP: client.IP, UserAgent: client.UserAgent,
		Details: map[string]any{"kind": "email", "email": r.email(), "role": r.Role},
	})
}

// sendMail enqueues the invitation email in tx.
func (s *Service) sendMail(ctx context.Context, tx pgx.Tx, r row, token, lang string) error {
	var workspace, inviter string
	if err := tx.QueryRow(ctx, `
		SELECT w.name, coalesce(u.name, '')
		FROM deskdb.workspaces w LEFT JOIN deskdb.users u ON u.id = $2
		WHERE w.id = $1`, r.WorkspaceID, r.CreatedBy).Scan(&workspace, &inviter); err != nil {
		return fmt.Errorf("invites: describe invitation: %w", err)
	}
	if lang == "" {
		lang = mail.UserLang(ctx, tx, r.email())
	}
	lang = mail.Lang(lang)
	_, err := s.mail.Send(ctx, tx, mail.Message{
		To: r.email(), Template: "invitation", Lang: lang,
		Data: map[string]any{
			"Inviter":   inviter,
			"Workspace": workspace,
			"Role":      roleLabel(lang, r.Role),
			"Path":      invitePath + token,
			"Expires":   r.ExpiresAt.Format("2006-01-02"),
		},
	})
	return err
}

var roleLabels = map[string]map[authz.Role]string{
	"en": {authz.RoleOwner: "owner", authz.RoleAdmin: "admin", authz.RoleEditor: "editor",
		authz.RoleCommenter: "commenter", authz.RoleViewer: "viewer"},
	"de": {authz.RoleOwner: "Inhaber", authz.RoleAdmin: "Administrator", authz.RoleEditor: "Bearbeiter",
		authz.RoleCommenter: "Kommentator", authz.RoleViewer: "Leser"},
}

func roleLabel(lang string, role authz.Role) string {
	if label, ok := roleLabels[lang][role]; ok {
		return label
	}
	return string(role)
}

// CreateLink makes an invitation link. Its token is in the answer only.
func (s *Service) CreateLink(ctx context.Context, actor auth.Actor, workspaceID uuid.UUID, in api.InvitationLinkCreate) (api.InvitationLinkCreated, error) {
	if err := s.authz.Check(ctx, actor.UserID, workspaceID, authz.ActionMembersManage); err != nil {
		return api.InvitationLinkCreated{}, err
	}
	role := authz.Role(in.Role)
	if !role.Valid() || role == authz.RoleOwner {
		return api.InvitationLinkCreated{}, kernel.Invalid("A link gives the role admin, editor, commenter or viewer, never owner.")
	}
	ttl := s.cfg.InvitationTTL
	if in.ExpiresInDays > 0 {
		ttl = time.Duration(in.ExpiresInDays) * 24 * time.Hour
	}
	if ttl > kernel.MaxInvitationTTL {
		return api.InvitationLinkCreated{}, kernel.Invalid("A link expires within 90 days.")
	}
	var maxUses *int
	if in.MaxUses > 0 {
		maxUses = &in.MaxUses
	}
	token, hash, err := newToken()
	if err != nil {
		return api.InvitationLinkCreated{}, err
	}
	id := kernel.NewID()
	expires := time.Now().Add(ttl).UTC().Truncate(time.Second)
	client := auth.ClientFrom(ctx)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.invitations (id, workspace_id, kind, role, token_hash, expires_at, max_uses, created_by)
			VALUES ($1, $2, 'link', $3, $4, $5, $6, $7)`,
			id, workspaceID, role, hash, expires, maxUses, actor.UserID); err != nil {
			return fmt.Errorf("invites: create link: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &workspaceID, ActorID: &actor.UserID, Action: audit.InvitationCreate,
			ObjectType: "invitation", ObjectID: id.String(),
			IP: client.IP, UserAgent: client.UserAgent,
			Details: map[string]any{"kind": "link", "role": role, "maxUses": maxUses, "expiresAt": expires},
		})
	})
	if err != nil {
		return api.InvitationLinkCreated{}, err
	}
	inv, err := s.get(ctx, id)
	if err != nil {
		return api.InvitationLinkCreated{}, err
	}
	return api.InvitationLinkCreated{Invitation: inv, Token: token, URL: s.cfg.PublicOrigin + invitePath + token}, nil
}

// get reads one invitation for an answer.
func (s *Service) get(ctx context.Context, id uuid.UUID) (api.Invitation, error) {
	var (
		r         row
		createdAt time.Time
		inviter   string
	)
	err := s.pool.QueryRow(ctx, `
		SELECT i.id, i.workspace_id, i.kind, i.email, i.role, i.expires_at, i.max_uses, i.uses, i.created_by,
		       i.last_sent_at, i.accepted_at, i.revoked_at, i.created_at, coalesce(u.name, '')
		FROM deskdb.invitations i LEFT JOIN deskdb.users u ON u.id = i.created_by
		WHERE i.id = $1`, id).Scan(&r.ID, &r.WorkspaceID, &r.Kind, &r.Email, &r.Role, &r.ExpiresAt, &r.MaxUses, &r.Uses,
		&r.CreatedBy, &r.LastSentAt, &r.AcceptedAt, &r.RevokedAt, &createdAt, &inviter)
	if err != nil {
		return api.Invitation{}, fmt.Errorf("invites: read invitation: %w", err)
	}
	return describe(r, createdAt, inviter, time.Now()), nil
}

// lockOpen locks an open invitation of the workspace that the actor, a
// member of role me, may act on.
func lockOpen(ctx context.Context, tx pgx.Tx, workspaceID, id uuid.UUID, me authz.Role) (row, error) {
	r, err := lockByID(ctx, tx, id)
	if err != nil || r.WorkspaceID != workspaceID || !r.open() {
		if err == nil || kernel.AsNotFound(err) {
			return row{}, kernel.NotFound("invitation")
		}
		return row{}, err
	}
	if !mayGive(me, r.Role) {
		return row{}, kernel.Forbidden("Only an owner can change an invitation to become an owner.")
	}
	return r, nil
}

// Resend sends an email invitation again with a new token and a new expiry.
// The earlier email stops working.
func (s *Service) Resend(ctx context.Context, actor auth.Actor, workspaceID, id uuid.UUID, lang string) (api.Invitation, error) {
	me, err := s.authz.Require(ctx, actor.UserID, workspaceID, authz.ActionMembersManage)
	if err != nil {
		return api.Invitation{}, err
	}
	client := auth.ClientFrom(ctx)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		r, err := lockOpen(ctx, tx, workspaceID, id, me.Role)
		if err != nil {
			return err
		}
		if r.Kind != "email" {
			return kernel.Invalid("Only an email invitation can be sent again.")
		}
		if r.LastSentAt != nil {
			if wait := resendInterval - time.Since(*r.LastSentAt); wait > 0 {
				return kernel.TooMany(wait)
			}
		}
		return s.send(ctx, tx, r, actor.UserID, lang, client, audit.InvitationResend, &actor.UserID)
	})
	if err != nil {
		return api.Invitation{}, err
	}
	return s.get(ctx, id)
}

// Revoke ends an invitation; its email or link stops working at once.
func (s *Service) Revoke(ctx context.Context, actor auth.Actor, workspaceID, id uuid.UUID) error {
	me, err := s.authz.Require(ctx, actor.UserID, workspaceID, authz.ActionMembersManage)
	if err != nil {
		return err
	}
	client := auth.ClientFrom(ctx)
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		r, err := lockOpen(ctx, tx, workspaceID, id, me.Role)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.invitations SET revoked_at = now(), revoked_by = $2 WHERE id = $1`, id, actor.UserID); err != nil {
			return fmt.Errorf("invites: revoke: %w", err)
		}
		details := map[string]any{"kind": r.Kind, "role": r.Role}
		if r.Kind == "email" {
			details["email"] = r.email()
		} else {
			details["uses"] = r.Uses
		}
		return audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &workspaceID, ActorID: &actor.UserID, Action: audit.InvitationRevoke,
			ObjectType: "invitation", ObjectID: id.String(),
			IP: client.IP, UserAgent: client.UserAgent, Details: details,
		})
	})
}

// cleanup removes invitations that were closed or expired long ago.
func (s *Service) cleanup(ctx context.Context, _ jobs.Job[cleanupArgs]) error {
	_, err := s.pool.Exec(ctx, `
		DELETE FROM deskdb.invitations
		WHERE coalesce(revoked_at, accepted_at, expires_at) < now() - make_interval(secs => $1)`,
		keepClosed.Seconds())
	if err != nil {
		return fmt.Errorf("invites: clean up: %w", err)
	}
	return nil
}
