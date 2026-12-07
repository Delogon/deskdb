package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// ErrEnrolmentRequired is the answer for a token whose owner is an instance
// admin who has not set up a second factor yet: such an admin may only enrol
// from the web app.
var ErrEnrolmentRequired = errors.New("auth: a second factor must be set up first")

// WriteEnrolmentRequired answers a request refused with ErrEnrolmentRequired.
func WriteEnrolmentRequired(w http.ResponseWriter, r *http.Request) {
	httpx.WriteProblemType(w, r, http.StatusForbidden, httpx.ProblemTypePrefix+kernel.CodeSecondFactorEnrolment,
		"Forbidden", "Set up a second factor first: instance admins must use an authenticator app or a passkey.")
}

// BearerToken returns the token of an `Authorization: Bearer` header value,
// or "" when the header is not a bearer credential.
func BearerToken(header string) string {
	const bearer = "Bearer "
	if len(header) > len(bearer) && strings.EqualFold(header[:len(bearer)], bearer) {
		return strings.TrimSpace(header[len(bearer):])
	}
	return ""
}

// AuthenticateBearer resolves a personal access token for a request that came
// through channel and returns the context the request runs in, with the
// token's owner and grant, and the owner. It is the one place that decides
// what a token request carries, for the REST API and for /mcp.
//
// A token that is unknown, revoked or expired, or no token at all, is a
// kernel.UnauthorizedError; any other error is a failure of the lookup. An
// owner who still has to enrol a second factor gets ErrEnrolmentRequired, with
// the actor.
func (s *Service) AuthenticateBearer(ctx context.Context, token string, channel Channel) (context.Context, Actor, error) {
	if !IsAPIToken(token) {
		return nil, Actor{}, kernel.Unauthorized()
	}
	ctx = WithChannel(ctx, channel)
	lookup, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	actor, grant, err := s.LookupToken(lookup, token)
	if err != nil {
		return nil, Actor{}, err
	}
	httpx.InfoFromContext(ctx).SetUser(actor.UserID)
	if actor.EnrolmentRequired {
		return nil, actor, ErrEnrolmentRequired
	}
	return ContextFor(ctx, actor, grant, channel), actor, nil
}

// ContextFor is the context of a request made with a token: its owner and
// grant, where record history and audit entries say it came from, and, for an
// agent on /mcp, without the manage capability.
func ContextFor(ctx context.Context, actor Actor, grant *authz.Grant, channel Channel) context.Context {
	ctx = WithActor(ctx, actor)
	ctx = authz.WithAuthentication(ctx, actor.TwoFactor)
	ctx = audit.WithToken(ctx, actor.TokenID.String())
	if grant != nil {
		ctx = authz.WithGrant(ctx, grant)
	}
	if channel == ChannelMCP {
		return authz.ForAgents(history.WithSource(ctx, history.SourceMCP))
	}
	return history.WithSource(ctx, history.SourceAPI)
}
