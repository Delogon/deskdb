package auth

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/httpx"
)

// registerTokens mounts the endpoints that manage the caller's personal access
// tokens. Only a session reaches them: a token cannot make or list tokens.
func (s *Service) registerTokens(srv *httpx.Server) {
	p := httpx.APIPrefix

	httpx.Register(srv,
		httpx.SessionOperation(http.MethodGet, p+"/tokens", "listApiTokens", "List your personal access tokens"),
		SessionOnly(s.listTokens))

	create := httpx.SessionOperation(http.MethodPost, p+"/tokens", "createApiToken",
		"Create a personal access token. Its secret is shown only in this answer")
	create.DefaultStatus = http.StatusCreated
	httpx.Register(srv, create, SessionOnly(s.createToken))

	revoke := httpx.SessionOperation(http.MethodDelete, p+"/tokens/{tokenId}", "revokeApiToken",
		"Revoke a personal access token")
	revoke.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, revoke, SessionOnly(s.revokeToken))
}

type tokensOutput struct {
	Body []api.APIToken
}

func (s *Service) listTokens(ctx context.Context, _ *Empty, actor Actor) (*tokensOutput, error) {
	items, err := s.ListTokens(ctx, actor)
	if err != nil {
		return nil, httpx.Err(err)
	}
	if s.tokenUsage != nil {
		for i := range items {
			items[i].Calls24h, items[i].LastTool = s.tokenUsage(items[i].ID)
		}
	}
	return &tokensOutput{Body: items}, nil
}

type createTokenInput struct {
	Body api.APITokenCreate
}

type createdTokenOutput struct {
	Body api.APITokenCreated
}

func (s *Service) createToken(ctx context.Context, input *createTokenInput, actor Actor) (*createdTokenOutput, error) {
	created, err := s.CreateToken(ctx, actor, input.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &createdTokenOutput{Body: created}, nil
}

type tokenInput struct {
	TokenID uuid.UUID `path:"tokenId"`
}

func (s *Service) revokeToken(ctx context.Context, input *tokenInput, actor Actor) (*httpx.NoContent, error) {
	if err := s.RevokeToken(ctx, actor, input.TokenID); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}
