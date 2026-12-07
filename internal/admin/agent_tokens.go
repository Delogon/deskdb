package admin

// M6-A09: the tokens that reached the instance through /mcp lately, for the
// admin section "AI and agents". An admin sees who owns each token, what it
// reaches and when it was last used, and may revoke it. Only the token's last
// use is stored, so a token that was used through /mcp and later through the
// REST API no longer shows up here.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/admin/adminroute"
	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// agentTokenWindow is how far back "used through MCP" looks.
const agentTokenWindow = 30 * 24 * time.Hour

// maxAgentTokens bounds the list; a token holds at most 50 grants.
const maxAgentTokens = 200

// AgentTokenGrant is what a token reaches in one workspace, with names.
type AgentTokenGrant struct {
	WorkspaceID   uuid.UUID `json:"workspaceId"`
	WorkspaceName string    `json:"workspaceName"`
	AllBases      bool      `json:"allBases" doc:"True when the token reaches every base of the workspace, also future ones."`
	Bases         []string  `json:"bases" doc:"The names of the bases of a token limited to some bases."`
	Capabilities  []string  `json:"capabilities" enum:"read,records,schema,delete,manage,personal"`
}

// AgentToken is a token that was used through /mcp in the last 30 days.
type AgentToken struct {
	ID         uuid.UUID         `json:"id"`
	Name       string            `json:"name"`
	Kind       string            `json:"kind" enum:"personal,oauth"`
	ClientName string            `json:"clientName,omitempty"`
	OwnerName  string            `json:"ownerName"`
	OwnerEmail string            `json:"ownerEmail"`
	Hint       string            `json:"hint"`
	Grants     []AgentTokenGrant `json:"grants"`
	CreatedAt  time.Time         `json:"createdAt"`
	ExpiresAt  time.Time         `json:"expiresAt"`
	LastUsedAt time.Time         `json:"lastUsedAt"`
}

type agentTokensOutput struct {
	Body struct {
		Items []AgentToken `json:"items"`
	}
}

type agentTokenInput struct {
	TokenID uuid.UUID `path:"tokenId"`
}

// RegisterAgentTokens mounts the agent routes: the status the dialog reads and
// the token list of the admin section "AI and agents".
func (s *Service) RegisterAgentTokens(srv *httpx.Server) {
	s.registerAgentStatus(srv)
	httpx.Register(srv,
		adminroute.Operation(http.MethodGet, adminroute.Path+"/agent-tokens", "listAdminAgentTokens",
			"List the tokens that were used through the MCP endpoint in the last 30 days, with owner, reach and last use"),
		adminroute.Guard(s.listAgentTokens))
	revoke := adminroute.Operation(http.MethodDelete, adminroute.Path+"/agent-tokens/{tokenId}", "revokeAdminAgentToken",
		"Revoke a token that was used through the MCP endpoint in the last 30 days")
	revoke.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, revoke, adminroute.Guard(s.revokeAgentToken))
}

func (s *Service) listAgentTokens(ctx context.Context, _ *auth.Empty, _ auth.Actor) (*agentTokensOutput, error) {
	items, err := s.AgentTokens(ctx, time.Now())
	if err != nil {
		return nil, httpx.Err(err)
	}
	out := &agentTokensOutput{}
	out.Body.Items = items
	return out, nil
}

func (s *Service) revokeAgentToken(ctx context.Context, in *agentTokenInput, actor auth.Actor) (*httpx.NoContent, error) {
	if err := s.RevokeAgentToken(ctx, actor.UserID, in.TokenID, time.Now()); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

// AgentTokens returns the working tokens whose last use was through /mcp in
// the 30 days before now, the most recently used first.
func (s *Service) AgentTokens(ctx context.Context, now time.Time) ([]AgentToken, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT k.id, k.kind, k.name, k.client_name, k.hint, k.grants, k.created_at, k.expires_at, k.last_used_at,
		       u.name, u.email
		FROM deskdb.api_tokens k
		JOIN deskdb.users u ON u.id = k.user_id
		WHERE k.last_used_via = 'mcp' AND k.last_used_at > $1
		  AND k.revoked_at IS NULL AND k.expires_at > $2
		ORDER BY k.last_used_at DESC, k.id DESC
		LIMIT $3`, now.Add(-agentTokenWindow), now, maxAgentTokens)
	if err != nil {
		return nil, fmt.Errorf("admin: list agent tokens: %w", err)
	}
	defer rows.Close()
	type stored struct {
		tok    AgentToken
		grants []api.TokenGrant
	}
	var found []stored
	for rows.Next() {
		var (
			st         stored
			grantsJSON []byte
		)
		if err := rows.Scan(&st.tok.ID, &st.tok.Kind, &st.tok.Name, &st.tok.ClientName, &st.tok.Hint, &grantsJSON,
			&st.tok.CreatedAt, &st.tok.ExpiresAt, &st.tok.LastUsedAt, &st.tok.OwnerName, &st.tok.OwnerEmail); err != nil {
			return nil, fmt.Errorf("admin: list agent tokens: %w", err)
		}
		if err := json.Unmarshal(grantsJSON, &st.grants); err != nil {
			return nil, fmt.Errorf("admin: read grants of token %s: %w", st.tok.ID, err)
		}
		found = append(found, st)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("admin: list agent tokens: %w", err)
	}

	// One lookup for every name, so the list costs two queries.
	var workspaceIDs, baseIDs []uuid.UUID
	for _, st := range found {
		for _, g := range st.grants {
			workspaceIDs = append(workspaceIDs, g.WorkspaceID)
			baseIDs = append(baseIDs, g.BaseIDs...)
		}
	}
	workspaces, err := s.names(ctx, `SELECT id, name FROM deskdb.workspaces WHERE id = ANY($1)`, workspaceIDs)
	if err != nil {
		return nil, err
	}
	bases, err := s.names(ctx, `SELECT id, name FROM deskdb.bases WHERE id = ANY($1)`, baseIDs)
	if err != nil {
		return nil, err
	}

	out := make([]AgentToken, 0, len(found))
	for _, st := range found {
		tok := st.tok
		tok.Grants = make([]AgentTokenGrant, 0, len(st.grants))
		for _, g := range st.grants {
			ag := AgentTokenGrant{
				WorkspaceID: g.WorkspaceID, WorkspaceName: workspaces[g.WorkspaceID],
				AllBases: g.BaseIDs == nil, Bases: []string{}, Capabilities: g.Capabilities,
			}
			for _, id := range g.BaseIDs {
				if name, ok := bases[id]; ok {
					ag.Bases = append(ag.Bases, name)
				}
			}
			tok.Grants = append(tok.Grants, ag)
		}
		out = append(out, tok)
	}
	return out, nil
}

// names reads id and name pairs for the given ids.
func (s *Service) names(ctx context.Context, query string, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	out := map[uuid.UUID]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, query, ids)
	if err != nil {
		return nil, fmt.Errorf("admin: read names: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id   uuid.UUID
			name string
		)
		if err := rows.Scan(&id, &name); err != nil {
			return nil, fmt.Errorf("admin: read names: %w", err)
		}
		out[id] = name
	}
	return out, rows.Err()
}

// RevokeAgentToken ends a token of the list above. A token that is not on the
// list (never used through /mcp lately, already revoked or expired) is not
// found, so this is no way to reach an arbitrary token.
func (s *Service) RevokeAgentToken(ctx context.Context, adminID, tokenID uuid.UUID, now time.Time) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var (
			owner uuid.UUID
			name  string
		)
		err := tx.QueryRow(ctx, `
			SELECT user_id, name FROM deskdb.api_tokens
			WHERE id = $1 AND last_used_via = 'mcp' AND last_used_at > $2
			  AND revoked_at IS NULL AND expires_at > $3
			FOR UPDATE`, tokenID, now.Add(-agentTokenWindow), now).Scan(&owner, &name)
		if errors.Is(err, pgx.ErrNoRows) {
			return kernel.NotFound("token")
		}
		if err != nil {
			return fmt.Errorf("admin: revoke agent token: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.api_tokens SET revoked_at = now() WHERE id = $1`, tokenID); err != nil {
			return fmt.Errorf("admin: revoke agent token: %w", err)
		}
		return audit.Add(ctx, tx, audit.Entry{
			ActorID: &adminID, Action: audit.APITokenRevoke,
			ObjectType: "api_token", ObjectID: tokenID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
			Details: map[string]any{"name": name, "ownerId": owner, "byAdmin": true},
		})
	})
}
