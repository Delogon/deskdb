package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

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

// maxGrantBases bounds how many bases one grant may name.
const maxGrantBases = 50

// cliUserAgent is what the deskdb command-line client sends.
const cliUserAgent = "deskdb-cli/"

// IsAPIToken reports whether a bearer credential is an API token (a personal
// access token, or an OAuth access token, M6-A13) rather than a session token.
func IsAPIToken(token string) bool {
	return strings.HasPrefix(token, apiTokenPrefix) || IsOAuthAccess(token)
}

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
	grants, err := cleanGrants(in.Grants)
	if err != nil {
		return api.APITokenCreated{}, err
	}

	secret, secretDigest, err := kernel.NewToken(apiTokenPrefix)
	if err != nil {
		return api.APITokenCreated{}, err
	}
	hint := secret[len(secret)-4:]
	grantsJSON, err := json.Marshal(grants)
	if err != nil {
		return api.APITokenCreated{}, fmt.Errorf("auth: encode token grants: %w", err)
	}

	var out api.APIToken
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Serialise the user's token changes, so the cap holds under races.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM deskdb.users WHERE id = $1 FOR UPDATE`, actor.UserID); err != nil {
			return fmt.Errorf("auth: lock user: %w", err)
		}
		checker := authz.New(tx)
		if err := checkGrantsMayBeGiven(ctx, tx, checker, actor.UserID, grants); err != nil {
			return err
		}
		var active int
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FROM deskdb.api_tokens
			WHERE user_id = $1 AND revoked_at IS NULL AND expires_at > now()`,
			actor.UserID).Scan(&active); err != nil {
			return fmt.Errorf("auth: count tokens: %w", err)
		}
		if active >= maxActiveTokens {
			return kernel.Conflict(fmt.Sprintf("You have %d active API tokens, the most allowed. Revoke one first.", maxActiveTokens))
		}
		client := clientFrom(ctx)
		row := tx.QueryRow(ctx, `
			INSERT INTO deskdb.api_tokens
				(id, user_id, kind, name, grants, hint, hash, expires_at, user_agent, ip, two_factor)
			VALUES ($1, $2, 'personal', $3, $4, $5, $6,
				now() + make_interval(days => $7), $8, $9, $10)
			RETURNING `+tokenColumns,
			kernel.NewID(), actor.UserID, name, grantsJSON, hint, secretDigest,
			in.ExpiresInDays, client.UserAgent, client.IP, actor.TwoFactor)
		if out, err = scanToken(row); err != nil {
			return fmt.Errorf("auth: create token: %w", err)
		}
		return audit.Add(ctx, tx, audit.Entry{
			ActorID: &actor.UserID, Action: audit.APITokenCreate,
			ObjectType: "api_token", ObjectID: out.ID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
			Details: map[string]any{"name": name, "kind": out.Kind, "grants": grants, "expiresAt": out.ExpiresAt},
		})
	})
	if err != nil {
		return api.APITokenCreated{}, err
	}
	return api.APITokenCreated{Token: out, Secret: secret}, nil
}

// SetTokenUsage tells the service where to ask how many calls a token made
// through /mcp in the last 24 hours and which tool it called last (M6-A08).
// Call it once, while the app is built.
func (s *Service) SetTokenUsage(f func(id uuid.UUID) (calls int, lastTool string)) { s.tokenUsage = f }

// ListTokens returns the actor's tokens, newest first. Revoked and expired
// tokens stay listed for 30 days, so their owner can see what stopped working.
func (s *Service) ListTokens(ctx context.Context, actor Actor) ([]api.APIToken, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+tokenColumns+`
		FROM deskdb.api_tokens
		WHERE user_id = $1
		  AND coalesce(revoked_at, expires_at) > now() - interval '30 days'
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
		var (
			revoked    bool
			name       string
			grantsJSON []byte
		)
		err := tx.QueryRow(ctx, `
			SELECT revoked_at IS NOT NULL, name, grants FROM deskdb.api_tokens
			WHERE id = $1 AND user_id = $2
			FOR UPDATE`, tokenID, actor.UserID).Scan(&revoked, &name, &grantsJSON)
		if errors.Is(err, pgx.ErrNoRows) {
			return kernel.NotFound("token")
		}
		if err != nil {
			return fmt.Errorf("auth: revoke token: %w", err)
		}
		if revoked {
			return nil
		}
		return RevokeTokenTx(ctx, tx, tokenID, actor.UserID,
			map[string]any{"name": name, "grants": json.RawMessage(grantsJSON)})
	})
}

// RevokeTokenTx ends a token inside tx and records it in the audit log as the
// act of by, with the given details. The caller has found the token and
// locked its row.
func RevokeTokenTx(ctx context.Context, tx pgx.Tx, tokenID, by uuid.UUID, details map[string]any) error {
	if _, err := tx.Exec(ctx, `UPDATE deskdb.api_tokens SET revoked_at = now() WHERE id = $1`, tokenID); err != nil {
		return fmt.Errorf("auth: revoke token: %w", err)
	}
	return audit.Add(ctx, tx, audit.Entry{
		ActorID: &by, Action: audit.APITokenRevoke,
		ObjectType: "api_token", ObjectID: tokenID.String(),
		IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
		Details: details,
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
		grantsJSON []byte
		stale      bool
		hasFactor  bool
		kind       string
		resource   *string
	)
	via := tokenChannel(ctx)
	err := s.pool.QueryRow(ctx, `
		SELECT k.id, u.id, u.email, u.name, u.is_admin, k.grants, k.two_factor,
		       k.last_used_at IS NULL OR k.last_used_at < now() - make_interval(secs => $2)
		         OR k.last_used_via IS DISTINCT FROM $3,
		       u.is_admin AND (
		         EXISTS (SELECT 1 FROM deskdb.user_totp t WHERE t.user_id = u.id AND t.confirmed_at IS NOT NULL)
		         OR EXISTS (SELECT 1 FROM deskdb.user_passkeys p WHERE p.user_id = u.id)),
		       k.kind, k.resource
		FROM deskdb.api_tokens k
		JOIN deskdb.users u ON u.id = k.user_id
		WHERE k.hash = $1
		  AND k.revoked_at IS NULL
		  AND k.expires_at > now()
		  AND u.disabled_at IS NULL`,
		kernel.TokenDigest(token), touchInterval.Seconds(), string(via),
	).Scan(&actor.TokenID, &actor.UserID, &actor.Email, &actor.Name, &actor.IsAdmin, &grantsJSON, &actor.TwoFactor, &stale, &hasFactor, &kind, &resource)
	if errors.Is(err, pgx.ErrNoRows) {
		return Actor{}, nil, kernel.Unauthorized()
	}
	if err != nil {
		return Actor{}, nil, fmt.Errorf("auth: look up token: %w", err)
	}
	// An OAuth token works only through /mcp, for this instance's /mcp, and
	// while OAuth is on (M6-A13, tokens_oauth.go).
	if !s.oauthAllowed(ctx, kind, resource) {
		return Actor{}, nil, kernel.Unauthorized()
	}
	grant, err := grantOf(grantsJSON)
	if err != nil {
		return Actor{}, nil, err
	}
	// An admin who still has to enrol a second factor gets nothing through a
	// token either (the same rule as for a session, M5-S11).
	actor.EnrolmentRequired = actor.IsAdmin && !hasFactor && s.requireAdminSecondFactor(ctx)
	if stale {
		// A failed write is not fatal: the token just shows an older time.
		_, _ = s.pool.Exec(ctx, `UPDATE deskdb.api_tokens SET last_used_at = now(), last_used_via = $2 WHERE id = $1`,
			actor.TokenID, string(via))
	}
	return actor, grant, nil
}

// tokenChannel is how the request reached the server: through /mcp when the
// context says so, through the command-line client when it says so itself,
// else through the REST API.
func tokenChannel(ctx context.Context) Channel {
	if c := ChannelFrom(ctx); c != ChannelAPI {
		return c
	}
	if strings.HasPrefix(clientFrom(ctx).UserAgent, cliUserAgent) {
		return ChannelCLI
	}
	return ChannelAPI
}

// grantOf decodes a token's stored grants into the grant of a request.
func grantOf(grantsJSON []byte) (*authz.Grant, error) {
	var stored []api.TokenGrant
	if err := json.Unmarshal(grantsJSON, &stored); err != nil {
		return nil, fmt.Errorf("auth: read token grants: %w", err)
	}
	grant := &authz.Grant{Entries: make(map[uuid.UUID]*authz.Entry, len(stored))}
	for _, g := range stored {
		e := &authz.Entry{WorkspaceID: g.WorkspaceID, Capabilities: make(map[authz.Capability]bool, len(g.Capabilities))}
		if g.BaseIDs != nil {
			e.Bases = make(map[uuid.UUID]bool, len(g.BaseIDs))
			for _, b := range g.BaseIDs {
				e.Bases[b] = true
			}
		}
		for _, c := range g.Capabilities {
			if authz.Capability(c).Valid() {
				e.Capabilities[authz.Capability(c)] = true
			}
		}
		// A stored grant without read reaches nothing: read is the way in.
		if e.Has(authz.CapRead) {
			grant.Entries[g.WorkspaceID] = e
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
		SELECT t.id, u.id, u.email, u.name, u.is_admin, t.grants, t.two_factor
		FROM deskdb.api_tokens t
		JOIN deskdb.users u ON u.id = t.user_id
		WHERE t.id = ANY($1)
		  AND t.revoked_at IS NULL
		  AND t.expires_at > now()
		  AND u.disabled_at IS NULL`, ids)
	if err != nil {
		return nil, fmt.Errorf("auth: read live tokens: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			actor      Actor
			grantsJSON []byte
		)
		if err := rows.Scan(&actor.TokenID, &actor.UserID, &actor.Email, &actor.Name, &actor.IsAdmin, &grantsJSON, &actor.TwoFactor); err != nil {
			return nil, fmt.Errorf("auth: read live tokens: %w", err)
		}
		grant, err := grantOf(grantsJSON)
		if err != nil {
			return nil, err
		}
		out[actor.TokenID] = LiveToken{Actor: actor, Grant: grant}
	}
	return out, rows.Err()
}

const tokenColumns = `id, kind, name, client_name, grants, hint, created_at, expires_at, last_used_at, coalesce(last_used_via, ''), revoked_at`

func scanToken(row pgx.Row) (api.APIToken, error) {
	var (
		t          api.APIToken
		grantsJSON []byte
	)
	if err := row.Scan(&t.ID, &t.Kind, &t.Name, &t.ClientName, &grantsJSON, &t.Hint, &t.CreatedAt, &t.ExpiresAt,
		&t.LastUsedAt, &t.LastUsedVia, &t.RevokedAt); err != nil {
		return api.APIToken{}, err
	}
	if err := json.Unmarshal(grantsJSON, &t.Grants); err != nil {
		return api.APIToken{}, err
	}
	if t.Grants == nil {
		t.Grants = []api.TokenGrant{}
	}
	return t, nil
}

// cleanGrants validates the grants of a new token and returns them in their
// stored form: one entry per workspace, read always there, capabilities in a
// fixed order, no duplicates.
func cleanGrants(in []api.TokenGrant) ([]api.TokenGrant, error) {
	if len(in) == 0 {
		return nil, invalidField("body.grants", "Give the token access to at least one workspace.")
	}
	if len(in) > 50 {
		return nil, invalidField("body.grants", "A token may name at most 50 workspaces.")
	}
	out := make([]api.TokenGrant, 0, len(in))
	seen := make(map[uuid.UUID]bool, len(in))
	for _, g := range in {
		if seen[g.WorkspaceID] {
			return nil, invalidField("body.grants", "Name each workspace once.")
		}
		seen[g.WorkspaceID] = true
		have := make(map[authz.Capability]bool, len(g.Capabilities))
		for _, c := range g.Capabilities {
			if !authz.Capability(c).Valid() {
				return nil, invalidField("body.grants", fmt.Sprintf("Unknown capability \"%s\".", c))
			}
			have[authz.Capability(c)] = true
		}
		if !have[authz.CapRead] {
			return nil, invalidField("body.grants", "Every grant needs the capability read.")
		}
		clean := api.TokenGrant{WorkspaceID: g.WorkspaceID}
		for _, c := range authz.CapabilityKeys {
			if have[c] {
				clean.Capabilities = append(clean.Capabilities, string(c))
			}
		}
		if g.BaseIDs != nil {
			if len(g.BaseIDs) == 0 {
				return nil, invalidField("body.grants", "Choose at least one base, or leave the list out for every base.")
			}
			if len(g.BaseIDs) > maxGrantBases {
				return nil, invalidField("body.grants", fmt.Sprintf("A grant may name at most %d bases.", maxGrantBases))
			}
			if have[authz.CapManage] {
				return nil, invalidField("body.grants", "A token limited to some bases cannot hold manage.")
			}
			clean.BaseIDs = make([]uuid.UUID, 0, len(g.BaseIDs))
			dup := make(map[uuid.UUID]bool, len(g.BaseIDs))
			for _, b := range g.BaseIDs {
				if !dup[b] {
					dup[b] = true
					clean.BaseIDs = append(clean.BaseIDs, b)
				}
			}
		}
		out = append(out, clean)
	}
	return out, nil
}

// checkGrantsMayBeGiven holds the grants to what the person may do: they must
// read each workspace and each named base (which must belong to the
// workspace), and may hand out personal only with the permission.
func checkGrantsMayBeGiven(ctx context.Context, tx pgx.Tx, checker *authz.Service, userID uuid.UUID, grants []api.TokenGrant) error {
	for _, g := range grants {
		m, err := checker.Require(ctx, userID, g.WorkspaceID, authz.ActionRead)
		if err != nil {
			return err
		}
		// A token hands on only what its person has: in the whole workspace,
		// or in each base the token names (a base may say otherwise).
		wantsPersonal := slices.Contains(g.Capabilities, string(authz.CapPersonal))
		if wantsPersonal && len(g.BaseIDs) == 0 && !m.PersonalData {
			return kernel.Forbidden("You may not see personal data in this workspace, so you cannot hand that on to a token.")
		}
		for _, baseID := range g.BaseIDs {
			var ok bool
			if err := tx.QueryRow(ctx, `
				SELECT EXISTS (SELECT 1 FROM deskdb.bases WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL)`,
				baseID, g.WorkspaceID).Scan(&ok); err != nil {
				return fmt.Errorf("auth: check base of token: %w", err)
			}
			if !ok {
				return kernel.NotFound("base")
			}
			inBase, err := checker.RequireIn(ctx, userID, g.WorkspaceID, baseID, authz.ActionRead)
			if err != nil {
				return err
			}
			if wantsPersonal && !inBase.PersonalData {
				return kernel.Forbidden("You may not see personal data in this base, so you cannot hand that on to a token.")
			}
		}
	}
	return nil
}

func invalidField(field, reason string) error {
	return &kernel.InvalidError{Field: field, Reason: reason}
}
