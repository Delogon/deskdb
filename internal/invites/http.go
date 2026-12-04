package invites

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
)

// Register mounts the invitation endpoints. Tokens travel in request bodies
// only, never in a URL, so they do not end up in logs.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/workspaces/{workspaceId}/invitations", "listInvitations",
			"List the invitations of a workspace that were neither accepted nor revoked"),
		auth.Protected(s.list))

	invite := httpx.ProtectedOperation(http.MethodPost, p+"/workspaces/{workspaceId}/invitations", "createInvitation",
		"Invite an email address with a role. The email is sent through the job queue.")
	invite.DefaultStatus = http.StatusCreated
	httpx.Register(srv, invite, auth.Protected(s.invite))

	link := httpx.ProtectedOperation(http.MethodPost, p+"/workspaces/{workspaceId}/invitation-links", "createInvitationLink",
		"Make an invitation link. Its URL is shown only in this answer.")
	link.DefaultStatus = http.StatusCreated
	httpx.Register(srv, link, auth.Protected(s.createLink))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPost, p+"/workspaces/{workspaceId}/invitations/{invitationId}/resend", "resendInvitation",
			"Send an email invitation again, with a new link and a new expiry. The earlier email stops working."),
		auth.Protected(s.resend))

	revoke := httpx.ProtectedOperation(http.MethodDelete, p+"/workspaces/{workspaceId}/invitations/{invitationId}", "revokeInvitation",
		"Revoke an invitation or an invitation link")
	revoke.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, revoke, auth.Protected(s.revoke))

	httpx.Register(srv,
		httpx.Operation(http.MethodPost, p+"/invitations/preview", "previewInvitation",
			"Describe the invitation a token belongs to"),
		s.preview)

	httpx.Register(srv,
		httpx.SessionOperation(http.MethodPost, p+"/invitations/accept", "acceptInvitation",
			"Join a workspace through an invitation, as the signed-in person"),
		auth.SessionOnly(s.accept))

	register := httpx.Operation(http.MethodPost, p+"/invitations/register", "registerWithInvitation",
		"Open an account through an email invitation and sign in. Works while registration is closed.")
	register.DefaultStatus = http.StatusCreated
	httpx.Register(srv, register, s.register)

	request := httpx.Operation(http.MethodPost, p+"/invitations/request", "requestInvitation",
		"Ask for an invitation by email through an invitation link")
	request.DefaultStatus = http.StatusAccepted
	request.Description = "The answer is the same whether or not the address has an account or is a member already."
	httpx.Register(srv, request, s.request)

	httpx.Register(srv,
		httpx.Operation(http.MethodPost, p+"/invitations/sso/{provider}", "startInvitationSingleSignOn",
			"Start signing in through an identity provider to accept an invitation"),
		s.startSSO)
}

type workspaceInput struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
}

type invitationInput struct {
	WorkspaceID  uuid.UUID `path:"workspaceId"`
	InvitationID uuid.UUID `path:"invitationId"`
}

type resendInput struct {
	WorkspaceID  uuid.UUID `path:"workspaceId"`
	InvitationID uuid.UUID `path:"invitationId"`
	Language     string    `query:"language" maxLength:"35" doc:"Language of the email, such as en or de."`
}

type listOutput struct {
	Body []api.Invitation
}

func (s *Service) list(ctx context.Context, in *workspaceInput, actor auth.Actor) (*listOutput, error) {
	items, err := s.List(ctx, actor, in.WorkspaceID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &listOutput{Body: items}, nil
}

type inviteInput struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
	Body        api.InvitationCreate
}

type invitationOutput struct {
	Body api.Invitation
}

func (s *Service) invite(ctx context.Context, in *inviteInput, actor auth.Actor) (*invitationOutput, error) {
	inv, err := s.Invite(ctx, actor, in.WorkspaceID, in.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &invitationOutput{Body: inv}, nil
}

type linkInput struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
	Body        api.InvitationLinkCreate
}

type linkOutput struct {
	Body api.InvitationLinkCreated
}

func (s *Service) createLink(ctx context.Context, in *linkInput, actor auth.Actor) (*linkOutput, error) {
	created, err := s.CreateLink(ctx, actor, in.WorkspaceID, in.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &linkOutput{Body: created}, nil
}

func (s *Service) resend(ctx context.Context, in *resendInput, actor auth.Actor) (*invitationOutput, error) {
	inv, err := s.Resend(ctx, actor, in.WorkspaceID, in.InvitationID, in.Language)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &invitationOutput{Body: inv}, nil
}

func (s *Service) revoke(ctx context.Context, in *invitationInput, actor auth.Actor) (*httpx.NoContent, error) {
	if err := s.Revoke(ctx, actor, in.WorkspaceID, in.InvitationID); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

type tokenInput struct {
	Body api.InvitationToken
}

type previewOutput struct {
	Body api.InvitationPreview
}

func (s *Service) preview(ctx context.Context, in *tokenInput) (*previewOutput, error) {
	out, err := s.Preview(ctx, in.Body.Token, auth.ClientFrom(ctx))
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &previewOutput{Body: out}, nil
}

type acceptOutput struct {
	Body api.WorkspaceInfo
}

func (s *Service) accept(ctx context.Context, in *tokenInput, actor auth.Actor) (*acceptOutput, error) {
	ws, err := s.AcceptToken(ctx, actor, in.Body.Token)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &acceptOutput{Body: ws}, nil
}

type registerInput struct {
	Body api.InvitationRegister
}

type sessionOutput struct {
	SetCookie string `header:"Set-Cookie"`
	Body      api.SessionInfo
}

func (s *Service) register(ctx context.Context, in *registerInput) (*sessionOutput, error) {
	session, cookie, err := s.SignUp(ctx, in.Body, auth.ClientFrom(ctx))
	if err != nil {
		return nil, httpx.Err(err)
	}
	info, err := auth.SessionInfoFor(ctx, s.pool, session.Actor)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &sessionOutput{SetCookie: cookie, Body: info}, nil
}

type requestInput struct {
	Body api.InvitationRequest
}

func (s *Service) request(ctx context.Context, in *requestInput) (*httpx.NoContent, error) {
	if err := s.Request(ctx, in.Body, auth.ClientFrom(ctx)); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

type ssoInput struct {
	Provider string `path:"provider" maxLength:"20" doc:"oidc, google, microsoft or github."`
	Body     api.InvitationToken
}

type ssoOutput struct {
	SetCookie string `header:"Set-Cookie"`
	Body      api.LinkStart
}

func (s *Service) startSSO(ctx context.Context, in *ssoInput) (*ssoOutput, error) {
	target, cookie, err := s.StartSSO(ctx, in.Provider, in.Body.Token, auth.ClientFrom(ctx))
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &ssoOutput{SetCookie: cookie, Body: api.LinkStart{RedirectURL: target}}, nil
}
