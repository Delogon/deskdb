package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
)

// OAuth tokens (M6-A13, docs/OAUTH.md). The OAuth server in internal/oauth
// issues them to connected apps; this file is what the token store needs to
// know about them. An OAuth access token lives in deskdb.api_tokens like a
// personal token, with kind oauth, the grant the person approved and the
// resource it was issued for. It is accepted only through /mcp and only for
// this instance's /mcp: never by the REST API.

const (
	// OAuthAccessPrefix starts an OAuth access token.
	OAuthAccessPrefix = "dso_"
	// OAuthRefreshPrefix starts an OAuth refresh token. A refresh token is
	// never a bearer credential: only the token endpoint reads it.
	OAuthRefreshPrefix = "dsr_"
	// KindOAuth is the kind of a token issued to a connected app.
	KindOAuth = "oauth"
)

// IsOAuthAccess reports whether a bearer credential is an OAuth access token.
func IsOAuthAccess(token string) bool { return strings.HasPrefix(token, OAuthAccessPrefix) }

// OAuthGate decides whether an OAuth access token issued for resource may be
// used now: OAuth is switched on and resource is this instance's /mcp. The
// OAuth server provides it; without one no OAuth token is accepted.
type OAuthGate func(ctx context.Context, resource string) bool

// SetOAuthGate installs the gate. Call it once, while the app is built.
func (s *Service) SetOAuthGate(g OAuthGate) { s.oauthGate = g }

// oauthAllowed applies the rules of an OAuth access token on top of those of
// every token: it is for /mcp only, and only while the gate lets it through.
// A personal token passes unchanged.
func (s *Service) oauthAllowed(ctx context.Context, kind string, resource *string) bool {
	if kind != KindOAuth {
		return true
	}
	if ChannelFrom(ctx) != ChannelMCP || resource == nil || s.oauthGate == nil {
		return false
	}
	return s.oauthGate(ctx, *resource)
}

// NewSecret returns a new random secret with the prefix and the hash it is
// stored under. 32 random bytes, base64url.
func NewSecret(prefix string) (secret string, hash []byte, err error) {
	_, raw, err := kernel.NewToken()
	if err != nil {
		return "", nil, err
	}
	secret = prefix + base64.RawURLEncoding.EncodeToString(raw)
	return secret, tokenHash(secret), nil
}

// SecretHash is the stored form of a secret: its SHA-256. A secret is found
// by its hash, so no comparison of secrets ever runs in Go.
func SecretHash(secret string) []byte { return tokenHash(secret) }

// CleanOAuthGrants validates the grants a person approves for an app: as for
// a personal token, and never with manage (contracts section 1).
func CleanOAuthGrants(in []api.TokenGrant) ([]api.TokenGrant, error) {
	for _, g := range in {
		if slices.Contains(g.Capabilities, string(authz.CapManage)) {
			return nil, invalidField("body.grants", "An app cannot be given manage.")
		}
	}
	return cleanGrants(in)
}

// CheckOAuthGrants holds approved grants to what the person may hand on, in
// the transaction that issues them: they read each workspace and base, and
// hold the personal data permission where they hand on personal.
func CheckOAuthGrants(ctx context.Context, tx pgx.Tx, userID uuid.UUID, grants []api.TokenGrant) error {
	return checkGrantsMayBeGiven(ctx, tx, authz.New(tx), userID, grants)
}

// OAuthToken is a new OAuth access token row.
type OAuthToken struct {
	UserID     uuid.UUID
	ClientName string
	// ClientID is the client's OAuth client_id (a URL or an issued id).
	ClientID  string
	Grants    []api.TokenGrant
	TwoFactor bool
	Resource  string
	TTL       time.Duration
}

// InsertOAuthToken stores the access token of a new connection and returns
// its id and secret. The secret is returned once; only its hash is kept.
func InsertOAuthToken(ctx context.Context, tx pgx.Tx, in OAuthToken) (uuid.UUID, string, error) {
	secret, hash, err := NewSecret(OAuthAccessPrefix)
	if err != nil {
		return uuid.Nil, "", err
	}
	grantsJSON, err := json.Marshal(in.Grants)
	if err != nil {
		return uuid.Nil, "", fmt.Errorf("auth: encode oauth grants: %w", err)
	}
	client := clientFrom(ctx)
	id := kernel.NewID()
	if _, err := tx.Exec(ctx, `
		INSERT INTO deskdb.api_tokens
			(id, user_id, kind, name, client_name, client_id, grants, hint, hash, expires_at,
			 user_agent, ip, two_factor, resource)
		VALUES ($1, $2, 'oauth', $3, $3, $4, $5, $6, $7, now() + make_interval(secs => $8), $9, $10, $11, $12)`,
		id, in.UserID, in.ClientName, in.ClientID, grantsJSON, secret[len(secret)-4:], hash,
		in.TTL.Seconds(), client.UserAgent, client.IP, in.TwoFactor, in.Resource); err != nil {
		return uuid.Nil, "", fmt.Errorf("auth: store oauth token: %w", err)
	}
	return id, secret, nil
}

// ErrTokenGone is returned by RotateOAuthToken for a token that was revoked,
// whose owner is disabled, or whose grant no longer reaches anything.
var ErrTokenGone = errors.New("auth: the token was revoked")

// RotateOAuthToken gives the access token row a new secret that lives ttl,
// keeping its id (so its changes stay its own for undo) and its grant (which
// may have narrowed since, when its owner left a workspace). The old secret
// stops working at once.
func RotateOAuthToken(ctx context.Context, tx pgx.Tx, tokenID uuid.UUID, ttl time.Duration) (string, []api.TokenGrant, error) {
	secret, hash, err := NewSecret(OAuthAccessPrefix)
	if err != nil {
		return "", nil, err
	}
	var grantsJSON []byte
	err = tx.QueryRow(ctx, `
		UPDATE deskdb.api_tokens t SET hash = $2, hint = $3, expires_at = now() + make_interval(secs => $4)
		FROM deskdb.users u
		WHERE t.id = $1 AND t.kind = 'oauth' AND t.revoked_at IS NULL
		  AND u.id = t.user_id AND u.disabled_at IS NULL
		  AND jsonb_array_length(t.grants) > 0
		RETURNING t.grants`,
		tokenID, hash, secret[len(secret)-4:], ttl.Seconds()).Scan(&grantsJSON)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, ErrTokenGone
	}
	if err != nil {
		return "", nil, fmt.Errorf("auth: rotate oauth token: %w", err)
	}
	var grants []api.TokenGrant
	if err := json.Unmarshal(grantsJSON, &grants); err != nil {
		return "", nil, fmt.Errorf("auth: read oauth grants: %w", err)
	}
	return secret, grants, nil
}

// RevokeOAuthTokens ends access tokens by id. It is the token side of ending
// a connection.
func RevokeOAuthTokens(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) error {
	if len(ids) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		UPDATE deskdb.api_tokens SET revoked_at = now()
		WHERE id = ANY($1) AND kind = 'oauth' AND revoked_at IS NULL`, ids); err != nil {
		return fmt.Errorf("auth: revoke oauth tokens: %w", err)
	}
	return nil
}
