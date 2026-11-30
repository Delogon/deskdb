package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"datenbank/internal/audit"
	"datenbank/internal/kernel"
)

// setupTokenPrefix namespaces setup tokens.
const setupTokenPrefix = "setup_"

// setupLockKey serialises concurrent attempts to create the first account.
const setupLockKey int64 = 0x646174656E62616B

// SetupToken is a first-run token and the moment it stops working.
type SetupToken struct {
	Token   string
	Expires time.Time
}

// NeedsSetup reports whether nobody has an account yet.
func (s *Service) NeedsSetup(ctx context.Context) (bool, error) {
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM datenbank.users)`).Scan(&exists); err != nil {
		return false, fmt.Errorf("auth: check for users: %w", err)
	}
	return !exists, nil
}

// EnsureSetupToken returns a working setup token while nobody has an account.
// It invalidates any token issued before, so a log read later never holds
// several valid tokens at once.
func (s *Service) EnsureSetupToken(ctx context.Context) (SetupToken, error) {
	needs, err := s.NeedsSetup(ctx)
	if err != nil || !needs {
		return SetupToken{}, err
	}

	_, raw, err := kernel.NewToken()
	if err != nil {
		return SetupToken{}, err
	}
	token := SetupToken{
		Token:   setupTokenPrefix + base64.RawURLEncoding.EncodeToString(raw),
		Expires: time.Now().Add(s.cfg.SetupTokenTTL).UTC().Truncate(time.Second),
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE datenbank.setup_tokens SET used_at = now() WHERE used_at IS NULL`); err != nil {
			return fmt.Errorf("auth: retire setup tokens: %w", err)
		}
		_, err := tx.Exec(ctx,
			`INSERT INTO datenbank.setup_tokens (token_hash, expires_at) VALUES ($1, $2)`,
			tokenHash(token.Token), token.Expires)
		if err != nil {
			return fmt.Errorf("auth: store setup token: %w", err)
		}
		return nil
	})
	if err != nil {
		return SetupToken{}, err
	}
	return token, nil
}

// CompleteSetup creates the first admin from the setup token, a first
// workspace that the admin owns, and a session. It stops working as soon as
// one user exists.
func (s *Service) CompleteSetup(ctx context.Context, token, rawEmail, rawName, password, workspaceName string, client Client) (Session, error) {
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return Session{}, err
	}
	name, err := CleanName(rawName)
	if err != nil {
		return Session{}, err
	}
	if err := ValidatePassword(password); err != nil {
		return Session{}, err
	}
	workspaceName = strings.TrimSpace(workspaceName)
	if workspaceName == "" {
		workspaceName = name + "'s workspace"
	}
	if n := len([]rune(workspaceName)); n < 1 || n > 120 {
		return Session{}, kernel.Invalid("The workspace name must have between 1 and 120 characters.")
	}

	var session Session
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Locking the token row makes a second request with the same token
		// wait, and then fail, instead of creating a second admin.
		var tokenID uuid.UUID
		err := tx.QueryRow(ctx, `
			SELECT id FROM datenbank.setup_tokens
			WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now()
			FOR UPDATE`, tokenHash(token)).Scan(&tokenID)
		if errors.Is(err, pgx.ErrNoRows) {
			return kernel.Rejected("The setup token is not valid. Run `datenbank setup` on the server to get a new one.")
		}
		if err != nil {
			return fmt.Errorf("auth: check setup token: %w", err)
		}

		// Requests holding different tokens are serialised here.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, setupLockKey); err != nil {
			return fmt.Errorf("auth: lock setup: %w", err)
		}
		var users int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM datenbank.users`).Scan(&users); err != nil {
			return fmt.Errorf("auth: count users: %w", err)
		}
		if users > 0 {
			return kernel.Conflict("Setup is already complete.")
		}

		hash, err := hashPassword(password)
		if err != nil {
			return err
		}
		actor := Actor{UserID: kernel.NewID(), Email: email, Name: name, IsAdmin: true}
		if _, err := tx.Exec(ctx, `
			INSERT INTO datenbank.users (id, email, name, password_hash, is_admin)
			VALUES ($1, $2, $3, $4, TRUE)`,
			actor.UserID, email, name, hash); err != nil {
			return fmt.Errorf("auth: create user: %w", err)
		}

		workspaceID := kernel.NewID()
		if _, err := tx.Exec(ctx, `
			INSERT INTO datenbank.workspaces (id, name) VALUES ($1, $2)`, workspaceID, workspaceName); err != nil {
			return fmt.Errorf("auth: create workspace: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO datenbank.memberships (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`,
			workspaceID, actor.UserID); err != nil {
			return fmt.Errorf("auth: create membership: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE datenbank.setup_tokens SET used_at = now() WHERE id = $1`, tokenID); err != nil {
			return fmt.Errorf("auth: use setup token: %w", err)
		}

		if err := audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &workspaceID, ActorID: &actor.UserID, Action: "auth.setup",
			ObjectType: "workspace", ObjectID: workspaceID.String(),
			IP: CleanIP(client.IP), UserAgent: clipText(client.UserAgent, 256),
		}); err != nil {
			return err
		}

		session, err = createSession(ctx, tx, actor, s.cfg, client)
		return err
	})
	if err != nil {
		return Session{}, err
	}
	slog.Default().Info("first account created", "user_id", session.Actor.UserID, "email", email)
	return session, nil
}

// SignIn checks credentials and opens a session. A wrong email and a wrong
// password produce the same error and take the same time.
func (s *Service) SignIn(ctx context.Context, rawEmail, password string, client Client) (Session, error) {
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return Session{}, err
	}

	// Throttle before doing any expensive work.
	if ok, wait := s.perAddress.Allow("ip:" + client.IP); !ok {
		s.auditFailure(ctx, nil, email, client, "rate_limited")
		return Session{}, kernel.TooMany(wait)
	}
	if ok, wait := s.perLogin.Allow("login:" + client.IP + ":" + email); !ok {
		s.auditFailure(ctx, nil, email, client, "rate_limited")
		return Session{}, kernel.TooMany(wait)
	}

	var (
		userID  uuid.UUID
		hash    string
		name    string
		isAdmin bool
	)
	err = s.pool.QueryRow(ctx, `
		SELECT id, password_hash, name, is_admin
		FROM datenbank.users
		WHERE lower(email) = $1 AND disabled_at IS NULL`, email).Scan(&userID, &hash, &name, &isAdmin)
	found := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Session{}, fmt.Errorf("auth: find user: %w", err)
	}
	if !found {
		hash = s.dummyHash
	}
	match := s.verify(hash, password)

	if !found || !match {
		if found {
			s.auditFailure(ctx, &userID, email, client, "invalid_credentials")
		} else {
			s.auditFailure(ctx, nil, email, client, "invalid_credentials")
		}
		return Session{}, kernel.Rejected("Email or password is incorrect.")
	}

	actor := Actor{UserID: userID, Email: email, Name: name, IsAdmin: isAdmin}
	var session Session
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		if session, err = createSession(ctx, tx, actor, s.cfg, client); err != nil {
			return err
		}
		return audit.Add(ctx, tx, audit.Entry{
			ActorID: &actor.UserID, Action: "auth.sign_in", ObjectType: "user", ObjectID: actor.UserID.String(),
			IP: CleanIP(client.IP), UserAgent: clipText(client.UserAgent, 256),
			Details: map[string]any{"method": "password", "result": "success"},
		})
	})
	if err != nil {
		return Session{}, err
	}
	return session, nil
}

// auditFailure records a refused sign-in. Failing to write the audit row must
// not turn a refusal into an error the caller could learn from.
func (s *Service) auditFailure(ctx context.Context, userID *uuid.UUID, email string, client Client, reason string) {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return audit.Add(ctx, tx, audit.Entry{
			ActorID: userID, Action: "auth.sign_in", ObjectType: "user", IP: CleanIP(client.IP),
			UserAgent: clipText(client.UserAgent, 256),
			Details:   map[string]any{"method": "password", "result": "refused", "reason": reason, "email": clipText(email, 254)},
		})
	})
	if err != nil {
		slog.Default().Warn("could not record refused sign-in", "err", err)
	}
}
