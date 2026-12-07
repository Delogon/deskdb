package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/kernel"
)

// signInProviders lists the configured providers as the sign-in page shows
// them.
func (s *Service) signInProviders() []api.SignInProvider {
	out := make([]api.SignInProvider, 0, len(s.cfg.SSO.Providers))
	for _, p := range s.cfg.SSO.Providers {
		out = append(out, api.SignInProvider{
			ID: p.ID, Name: p.Name, StartURL: "/api/v1/auth/sso/" + p.ID + "/start",
		})
	}
	return out
}

// Identities lists the caller's ways to sign in.
func (s *Service) Identities(ctx context.Context, userID uuid.UUID) (api.AccountIdentities, error) {
	out := api.AccountIdentities{Identities: []api.LinkedIdentity{}, Available: s.signInProviders()}
	if err := s.pool.QueryRow(ctx, `SELECT password_hash <> '' FROM deskdb.users WHERE id = $1`, userID).
		Scan(&out.HasPassword); err != nil {
		return api.AccountIdentities{}, fmt.Errorf("auth: read account: %w", err)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, provider, email, created_at, last_used_at
		FROM deskdb.user_identities WHERE user_id = $1
		ORDER BY created_at`, userID)
	if err != nil {
		return api.AccountIdentities{}, fmt.Errorf("auth: list identities: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			i        api.LinkedIdentity
			lastUsed *time.Time
		)
		if err := rows.Scan(&i.ID, &i.Provider, &i.Email, &i.CreatedAt, &lastUsed); err != nil {
			return api.AccountIdentities{}, fmt.Errorf("auth: list identities: %w", err)
		}
		i.LastUsedAt = lastUsed
		i.ProviderName = s.providerName(i.Provider)
		out.Identities = append(out.Identities, i)
	}
	if err := rows.Err(); err != nil {
		return api.AccountIdentities{}, err
	}
	for n := range out.Identities {
		out.Identities[n].Unlinkable = s.otherMethodRemains(out.HasPassword, out.Identities, out.Identities[n].ID)
	}
	return out, nil
}

// otherMethodRemains reports whether the account can still sign in once the
// identity is gone: with a password, or with another identity whose provider
// is still configured.
func (s *Service) otherMethodRemains(hasPassword bool, identities []api.LinkedIdentity, without uuid.UUID) bool {
	if hasPassword {
		return true
	}
	for _, i := range identities {
		if i.ID != without && s.providerConfigured(i.Provider) {
			return true
		}
	}
	return false
}

// Unlink removes an identity from the caller's account, as long as another
// way to sign in remains.
func (s *Service) Unlink(ctx context.Context, actor Actor, identityID uuid.UUID, client Client) error {
	if err := requireRecent(actor); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Locking the account serialises two unlinks that would each leave
		// the other identity as the last way in.
		var hasPassword bool
		err := tx.QueryRow(ctx, `SELECT password_hash <> '' FROM deskdb.users WHERE id = $1 FOR UPDATE`, actor.UserID).
			Scan(&hasPassword)
		if err != nil {
			return fmt.Errorf("auth: read account: %w", err)
		}
		rows, err := tx.Query(ctx, `SELECT id, provider, email FROM deskdb.user_identities WHERE user_id = $1`, actor.UserID)
		if err != nil {
			return fmt.Errorf("auth: list identities: %w", err)
		}
		var (
			identities []api.LinkedIdentity
			target     *api.LinkedIdentity
		)
		for rows.Next() {
			var i api.LinkedIdentity
			if err := rows.Scan(&i.ID, &i.Provider, &i.Email); err != nil {
				rows.Close()
				return fmt.Errorf("auth: list identities: %w", err)
			}
			identities = append(identities, i)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for n := range identities {
			if identities[n].ID == identityID {
				target = &identities[n]
			}
		}
		if target == nil {
			return kernel.NotFound("identity")
		}
		if !s.otherMethodRemains(hasPassword, identities, identityID) {
			return kernel.Conflict("This is the only way left to sign in to your account. Link another provider before you unlink this one.")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.user_identities WHERE id = $1`, identityID); err != nil {
			return fmt.Errorf("auth: unlink identity: %w", err)
		}
		return audit.Add(ctx, tx, audit.Entry{
			ActorID: &actor.UserID, Action: audit.AuthIdentityUnlink, ObjectType: "identity", ObjectID: identityID.String(),
			IP: CleanIP(client.IP), UserAgent: kernel.ClipBytes(client.UserAgent, 256),
			Details: map[string]any{"provider": target.Provider, "email": kernel.ClipBytes(target.Email, 254)},
		})
	})
}

// auditRefusal records a refused sign-in. Failing to write the audit row must
// not turn a refusal into an error the caller could learn from.
func (s *Service) auditRefusal(ctx context.Context, userID *uuid.UUID, email string, client Client, method, reason string) {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return audit.Add(ctx, tx, audit.Entry{
			ActorID: userID, Action: audit.AuthSignInFailed, ObjectType: "user", IP: CleanIP(client.IP),
			UserAgent: kernel.ClipBytes(client.UserAgent, 256),
			Details:   map[string]any{"method": method, "result": "refused", "reason": reason, "email": kernel.ClipBytes(email, 254)},
		})
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.Default().Warn("could not record refused sign-in", "err", err)
	}
}
