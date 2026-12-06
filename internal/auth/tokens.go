package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/naming"
)

// apiTokenPrefix marks a personal access token, so it is never looked up as a
// session and a leaked one is easy to recognise in a scan.
const apiTokenPrefix = "dsk_"

// maxActiveTokens bounds how many working tokens one user may hold.
const maxActiveTokens = 50

// tokenScope is how a scope is stored.
type tokenScope struct {
	WorkspaceID uuid.UUID    `json:"workspaceId"`
	Access      authz.Access `json:"access"`
}

// IsAPIToken reports whether a bearer credential is a personal access token
// rather than a session token.
func IsAPIToken(token string) bool { return strings.HasPrefix(token, apiTokenPrefix) }

// CreateToken makes a personal access token for the actor. Each scope must
// name a workspace the actor belongs to. The secret is returned once and only
// its hash is stored.
//
// Creating a token is a sensitive action: the session must have proved who
// the person is recently. The token counts as two-factor when the session
// does, for workspaces that require it.
func (s *Service) CreateToken(ctx context.Context, actor Actor, in api.APITokenCreate) (api.APITokenCreated, error) {
	if err := requireRecent(actor); err != nil {
		return api.APITokenCreated{}, err
	}
	name, err := naming.Clean(in.Name)
	if err != nil {
		return api.APITokenCreated{}, err
	}
	if in.ExpiresInDays < 1 || in.ExpiresInDays > 366 {
		return api.APITokenCreated{}, invalidField("body.expiresInDays", "Choose an expiry between 1 and 366 days.")
	}
	if len(in.Scopes) == 0 {
		return api.APITokenCreated{}, invalidField("body.scopes", "Give the token access to at least one workspace.")
	}
	scopes := make([]tokenScope, 0, len(in.Scopes))
	seen := make(map[uuid.UUID]bool, len(in.Scopes))
	for _, sc := range in.Scopes {
		access := authz.Access(sc.Access)
		if !access.Valid() {
			return api.APITokenCreated{}, invalidField("body.scopes", "Access is read or write.")
		}
		if seen[sc.WorkspaceID] {
			return api.APITokenCreated{}, invalidField("body.scopes", "Name each workspace once.")
		}
		seen[sc.WorkspaceID] = true
		scopes = append(scopes, tokenScope{WorkspaceID: sc.WorkspaceID, Access: access})
	}

	_, raw, err := kernel.NewToken()
	if err != nil {
		return api.APITokenCreated{}, err
	}
	secret := apiTokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	hint := secret[len(secret)-4:]
	scopesJSON, err := json.Marshal(scopes)
	if err != nil {
		return api.APITokenCreated{}, fmt.Errorf("auth: encode token scopes: %w", err)
	}

	var out api.APIToken
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Serialise the user's token changes, so the cap holds under races.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM deskdb.users WHERE id = $1 FOR UPDATE`, actor.UserID); err != nil {
			return fmt.Errorf("auth: lock user: %w", err)
		}
		checker := authz.New(tx)
		for _, sc := range scopes {
			// A token may only name a workspace its owner may read.
			if err := checker.Check(ctx, actor.UserID, sc.WorkspaceID, authz.ActionRead); err != nil {
				return err
			}
		}
		var active int
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FROM deskdb.sessions
			WHERE user_id = $1 AND kind = 'token' AND revoked_at IS NULL AND absolute_expires_at > now()`,
			actor.UserID).Scan(&active); err != nil {
			return fmt.Errorf("auth: count tokens: %w", err)
		}
		if active >= maxActiveTokens {
			return kernel.Conflict(fmt.Sprintf("You have %d active API tokens, the most allowed. Revoke one first.", maxActiveTokens))
		}
		client := clientFrom(ctx)
		row := tx.QueryRow(ctx, `
			INSERT INTO deskdb.sessions
				(id, user_id, kind, name, scopes, hint, token_hash,
				 idle_expires_at, absolute_expires_at, user_agent, ip, two_factor)
			VALUES ($1, $2, 'token', $3, $4, $5, $6,
				now() + make_interval(days => $7), now() + make_interval(days => $7), $8, $9, $10)
			RETURNING `+tokenColumns,
			kernel.NewID(), actor.UserID, name, scopesJSON, hint, tokenHash(secret),
			in.ExpiresInDays, client.UserAgent, client.IP, actor.TwoFactor)
		if out, err = scanToken(row); err != nil {
			return fmt.Errorf("auth: create token: %w", err)
		}
		return audit.Add(ctx, tx, audit.Entry{
			ActorID: &actor.UserID, Action: audit.APITokenCreate,
			ObjectType: "api_token", ObjectID: out.ID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
			Details: map[string]any{"name": name, "scopes": scopes, "expiresAt": out.ExpiresAt},
		})
	})
	if err != nil {
		return api.APITokenCreated{}, err
	}
	return api.APITokenCreated{Token: out, Secret: secret}, nil
}

// ListTokens returns the actor's tokens, newest first. Revoked and expired
// tokens stay listed for 30 days, so their owner can see what stopped working.
func (s *Service) ListTokens(ctx context.Context, actor Actor) ([]api.APIToken, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+tokenColumns+`
		FROM deskdb.sessions
		WHERE user_id = $1 AND kind = 'token'
		  AND coalesce(revoked_at, absolute_expires_at) > now() - interval '30 days'
		ORDER BY created_at DESC, id DESC`, actor.UserID)
	if err != nil {
		return nil, fmt.Errorf("auth: list tokens: %w", err)
	}
	defer rows.Close()
	out := make([]api.APIToken, 0, 8)
	for rows.Next() {
		t, err := scanToken(rows)
		if err != nil {
			return nil, fmt.Errorf("auth: list tokens: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeToken ends one of the actor's tokens. Another user's token is not
// found. Revoking a revoked token changes nothing.
func (s *Service) RevokeToken(ctx context.Context, actor Actor, tokenID uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var revoked bool
		err := tx.QueryRow(ctx, `
			SELECT revoked_at IS NOT NULL FROM deskdb.sessions
			WHERE id = $1 AND user_id = $2 AND kind = 'token'
			FOR UPDATE`, tokenID, actor.UserID).Scan(&revoked)
		if errors.Is(err, pgx.ErrNoRows) {
			return kernel.NotFound("token")
		}
		if err != nil {
			return fmt.Errorf("auth: revoke token: %w", err)
		}
		if revoked {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.sessions SET revoked_at = now() WHERE id = $1`, tokenID); err != nil {
			return fmt.Errorf("auth: revoke token: %w", err)
		}
		return audit.Add(ctx, tx, audit.Entry{
			ActorID: &actor.UserID, Action: audit.APITokenRevoke,
			ObjectType: "api_token", ObjectID: tokenID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
		})
	})
}

// LookupToken resolves a personal access token into its owner and grant. A
// token that is unknown, revoked or expired, or whose owner is disabled, is an
// authentication failure like any other.
func (s *Service) LookupToken(ctx context.Context, token string) (Actor, *authz.Grant, error) {
	if !IsAPIToken(token) || len(token) > 200 {
		return Actor{}, nil, kernel.Unauthorized()
	}
	var (
		actor      Actor
		scopesJSON []byte
		stale      bool
		hasFactor  bool
	)
	err := s.pool.QueryRow(ctx, `
		SELECT s.id, u.id, u.email, u.name, u.is_admin, s.scopes, s.two_factor,
		       s.last_used_at IS NULL OR s.last_used_at < now() - make_interval(secs => $2),
		       u.is_admin AND (
		         EXISTS (SELECT 1 FROM deskdb.user_totp t WHERE t.user_id = u.id AND t.confirmed_at IS NOT NULL)
		         OR EXISTS (SELECT 1 FROM deskdb.user_passkeys p WHERE p.user_id = u.id))
		FROM deskdb.sessions s
		JOIN deskdb.users u ON u.id = s.user_id
		WHERE s.token_hash = $1
		  AND s.kind = 'token'
		  AND s.revoked_at IS NULL
		  AND s.absolute_expires_at > now()
		  AND u.disabled_at IS NULL`,
		tokenHash(token), touchInterval.Seconds(),
	).Scan(&actor.TokenID, &actor.UserID, &actor.Email, &actor.Name, &actor.IsAdmin, &scopesJSON, &actor.TwoFactor, &stale, &hasFactor)
	if errors.Is(err, pgx.ErrNoRows) {
		return Actor{}, nil, kernel.Unauthorized()
	}
	if err != nil {
		return Actor{}, nil, fmt.Errorf("auth: look up token: %w", err)
	}
	grant, err := grantOf(scopesJSON)
	if err != nil {
		return Actor{}, nil, err
	}
	// An admin who still has to enrol a second factor gets nothing through a
	// token either (the same rule as for a session, M5-S11).
	actor.EnrolmentRequired = actor.IsAdmin && !hasFactor && s.requireAdminSecondFactor(ctx)
	if stale {
		// A failed write is not fatal: the token just shows an older time.
		_, _ = s.pool.Exec(ctx, `UPDATE deskdb.sessions SET last_used_at = now() WHERE id = $1`, actor.TokenID)
	}
	return actor, grant, nil
}

// grantOf decodes a token's stored scopes into its grant.
func grantOf(scopesJSON []byte) (*authz.Grant, error) {
	var scopes []tokenScope
	if err := json.Unmarshal(scopesJSON, &scopes); err != nil {
		return nil, fmt.Errorf("auth: read token scopes: %w", err)
	}
	grant := &authz.Grant{Scopes: make(map[uuid.UUID]authz.Access, len(scopes))}
	for _, sc := range scopes {
		if sc.Access.Valid() {
			grant.Scopes[sc.WorkspaceID] = sc.Access
		}
	}
	return grant, nil
}

// LiveToken is a token that still works, with its owner and its grant.
type LiveToken struct {
	Actor Actor
	Grant *authz.Grant
}

// LiveTokens returns those of the given tokens that still work, by token id:
// not revoked, not expired, and their owner not disabled. It is LiveSessions
// for a realtime connection opened with a token, and does not count as a use.
func LiveTokens(ctx context.Context, pool *pgxpool.Pool, ids []uuid.UUID) (map[uuid.UUID]LiveToken, error) {
	out := make(map[uuid.UUID]LiveToken, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := pool.Query(ctx, `
		SELECT s.id, u.id, u.email, u.name, u.is_admin, s.scopes, s.two_factor
		FROM deskdb.sessions s
		JOIN deskdb.users u ON u.id = s.user_id
		WHERE s.id = ANY($1)
		  AND s.kind = 'token'
		  AND s.revoked_at IS NULL
		  AND s.absolute_expires_at > now()
		  AND u.disabled_at IS NULL`, ids)
	if err != nil {
		return nil, fmt.Errorf("auth: read live tokens: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			actor      Actor
			scopesJSON []byte
		)
		if err := rows.Scan(&actor.TokenID, &actor.UserID, &actor.Email, &actor.Name, &actor.IsAdmin, &scopesJSON, &actor.TwoFactor); err != nil {
			return nil, fmt.Errorf("auth: read live tokens: %w", err)
		}
		grant, err := grantOf(scopesJSON)
		if err != nil {
			return nil, err
		}
		out[actor.TokenID] = LiveToken{Actor: actor, Grant: grant}
	}
	return out, rows.Err()
}

const tokenColumns = `id, name, scopes, hint, created_at, absolute_expires_at, last_used_at, revoked_at`

func scanToken(row pgx.Row) (api.APIToken, error) {
	var (
		t          api.APIToken
		scopesJSON []byte
		lastUsed   *time.Time
		revoked    *time.Time
	)
	if err := row.Scan(&t.ID, &t.Name, &scopesJSON, &t.Hint, &t.CreatedAt, &t.ExpiresAt, &lastUsed, &revoked); err != nil {
		return api.APIToken{}, err
	}
	var scopes []tokenScope
	if err := json.Unmarshal(scopesJSON, &scopes); err != nil {
		return api.APIToken{}, err
	}
	t.Scopes = make([]api.TokenScope, len(scopes))
	for i, sc := range scopes {
		t.Scopes[i] = api.TokenScope{WorkspaceID: sc.WorkspaceID, Access: string(sc.Access)}
	}
	t.LastUsedAt, t.RevokedAt = lastUsed, revoked
	return t, nil
}

func invalidField(field, reason string) error {
	return &kernel.InvalidError{Field: field, Reason: reason}
}
