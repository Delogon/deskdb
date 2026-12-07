package auth

import (
	"context"
	"errors"
	"fmt"
	"net/url"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/kernel"
)

// InvitationGate lets an invitation admit a person while registration is
// closed. internal/invites implements it; auth only calls it.
type InvitationGate interface {
	// Admits reports whether the invitation may open an account for a
	// verified email. It locks the invitation for the rest of tx.
	Admits(ctx context.Context, tx pgx.Tx, invitationID uuid.UUID, email string) (bool, error)
	// Accept makes the account a member of the invitation's workspace, in tx.
	// A refusal (the invitation expired, was used up, or is for another
	// email) is a kernel error.
	Accept(ctx context.Context, tx pgx.Tx, invitationID uuid.UUID, actor Actor, client Client) (workspaceID uuid.UUID, err error)
}

// SetInvitations connects the invitations, so that a sign-in through a
// provider can accept one.
func (s *Service) SetInvitations(g InvitationGate) { s.invitations = g }

// InvitationOutcome is what became of the invitation a sign-in carried.
type InvitationOutcome struct {
	// WorkspaceID is the workspace the person joined.
	WorkspaceID uuid.UUID
	// Error is set when the invitation was refused: invitation_invalid,
	// invitation_expired or invitation_email.
	Error string
}

// query is how the web app learns of the outcome after a redirect.
func (o InvitationOutcome) query() url.Values {
	switch {
	case o.Error != "":
		return url.Values{"invitationError": {o.Error}}
	case o.WorkspaceID != uuid.Nil:
		return url.Values{"joined": {o.WorkspaceID.String()}}
	}
	return nil
}

var errInvitationRefused = errors.New("auth: the invitation was refused")

// acceptInvitation accepts an invitation for a person who just signed in. A
// refusal is reported in the outcome and leaves tx usable.
func (s *Service) acceptInvitation(ctx context.Context, tx pgx.Tx, invitationID uuid.UUID, actor Actor, client Client) (InvitationOutcome, error) {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return InvitationOutcome{}, fmt.Errorf("auth: savepoint: %w", err)
	}
	workspaceID, err := s.invitations.Accept(ctx, sp, invitationID, actor, client)
	if err != nil {
		if rbErr := sp.Rollback(ctx); rbErr != nil {
			return InvitationOutcome{}, fmt.Errorf("auth: roll back to savepoint: %w", rbErr)
		}
		if code := InvitationErrorCode(err); code != "" {
			return InvitationOutcome{Error: code}, nil
		}
		return InvitationOutcome{}, err
	}
	if err := sp.Commit(ctx); err != nil {
		return InvitationOutcome{}, fmt.Errorf("auth: release savepoint: %w", err)
	}
	return InvitationOutcome{WorkspaceID: workspaceID}, nil
}

// InvitationErrorCode names a refused invitation for the web app, or returns
// "" for an error that is not a refusal.
func InvitationErrorCode(err error) string {
	var (
		forbidden *kernel.ForbiddenError
		conflict  *kernel.ConflictError
		notFound  *kernel.NotFoundError
	)
	switch {
	case errors.As(err, &forbidden):
		return "invitation_email"
	case errors.As(err, &conflict):
		return "invitation_expired"
	case errors.As(err, &notFound):
		return "invitation_invalid"
	}
	return ""
}

// StartInvitationSSO prepares a sign-in at a provider that accepts an
// invitation when it comes back. It returns where to send the browser and
// the cookie that keeps the sign-in's state.
func (s *Service) StartInvitationSSO(ctx context.Context, providerID string, invitationID uuid.UUID) (redirect, cookie string, err error) {
	target, state, err := s.StartSSO(ctx, providerID, nil, &invitationID)
	if err != nil {
		var refused *SSOError
		if errors.As(err, &refused) {
			return "", "", ssoProblem(refused)
		}
		return "", "", err
	}
	return target, s.stateCookie(state), nil
}

// CreateAccount opens an account with a password inside tx, for someone an
// invitation admitted while registration is closed. method names how, for the
// audit log.
func (s *Service) CreateAccount(ctx context.Context, tx pgx.Tx, rawEmail, rawName, password, method string, client Client) (Actor, error) {
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return Actor{}, err
	}
	name, err := CleanName(rawName)
	if err != nil {
		return Actor{}, err
	}
	if err := s.checkPassword(ctx, password); err != nil {
		return Actor{}, err
	}
	s.argonSlots <- struct{}{}
	hash, err := hashPassword(password)
	<-s.argonSlots
	if err != nil {
		return Actor{}, err
	}
	return insertAccount(ctx, tx, email, name, hash, method, client,
		"An account with this email already exists. Sign in to accept the invitation.")
}

// insertAccount stores a new password account whose address is verified: an
// invitation went to it, or its owner used the link mailed to it. conflict is
// what to tell when the address has an account already.
func insertAccount(ctx context.Context, tx pgx.Tx, email, name, hash, method string, client Client, conflict string) (Actor, error) {
	actor := Actor{UserID: kernel.NewID(), Email: email, Name: name}
	_, err := tx.Exec(ctx, `
		INSERT INTO deskdb.users (id, email, name, password_hash, email_verified) VALUES ($1, $2, $3, $4, true)`,
		actor.UserID, email, name, hash)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return Actor{}, kernel.Conflict(conflict)
	}
	if err != nil {
		return Actor{}, fmt.Errorf("auth: create user: %w", err)
	}
	return actor, audit.Record(ctx, tx, audit.Entry{
		ActorID: &actor.UserID, Action: audit.AuthSignUp, ObjectType: "user", ObjectID: actor.UserID.String(),
		IP: CleanIP(client.IP), UserAgent: kernel.ClipBytes(client.UserAgent, 256),
		Details: map[string]any{"method": method, "email": email},
	})
}

// OpenSession signs in, inside tx, an account CreateAccount has just opened
// with a password, and returns the session with the cookie that carries it.
// A new account has no second factor yet, so the password is the whole
// proof; an existing account signs in through SignIn, which asks for its
// second factor.
func (s *Service) OpenSession(ctx context.Context, tx pgx.Tx, actor Actor, client Client) (Session, string, error) {
	if factors, err := secondFactors(ctx, tx, actor.UserID); err != nil {
		return Session{}, "", err
	} else if len(factors) > 0 {
		return Session{}, "", errors.New("auth: OpenSession is for new accounts; this one has a second factor")
	}
	session, err := createSession(ctx, tx, actor, s.cfg, client, oneFactor(MethodPassword))
	if err != nil {
		return Session{}, "", err
	}
	return session, s.cookieHeader(session.Token, int(s.cfg.SessionIdle.Seconds())), nil
}

// ClientFrom describes the caller of a request, for sessions and the audit log.
func ClientFrom(ctx context.Context) Client { return clientFrom(ctx) }

// AccountExists reports whether an account has the email.
func (s *Service) AccountExists(ctx context.Context, email string) (bool, error) {
	var exists bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.users WHERE lower(email) = lower($1))`, email).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("auth: look up account: %w", err)
	}
	return exists, nil
}
