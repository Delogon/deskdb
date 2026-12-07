package workspaces

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/httpx"
)

// Register mounts the workspace endpoints.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/workspaces", "listWorkspaces", "List the user's workspaces"),
		auth.Protected(s.list))

	create := httpx.SessionOperation(http.MethodPost, p+"/workspaces", "createWorkspace", "Create a workspace")
	create.DefaultStatus = http.StatusCreated
	httpx.Register(srv, create, auth.SessionOnly(s.create))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/workspaces/{workspaceId}", "getWorkspace",
			"Get a workspace with your role and what it allows"),
		auth.Protected(s.get))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPatch, p+"/workspaces/{workspaceId}", "renameWorkspace", "Rename a workspace"),
		auth.Protected(s.rename))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/workspaces/{workspaceId}/members", "listWorkspaceMembers", "List the members of a workspace"),
		auth.Protected(s.members))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPatch, p+"/workspaces/{workspaceId}/members/{userId}", "updateWorkspaceMember",
			"Change a member's role. Owners and admins may; only an owner may make or change an owner."),
		auth.Protected(s.updateMember))

	remove := httpx.ProtectedOperation(http.MethodDelete, p+"/workspaces/{workspaceId}/members/{userId}", "removeWorkspaceMember",
		"Remove a member. Owners and admins may remove others; anyone may remove themselves, which is leaving.")
	remove.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, remove, auth.Protected(s.removeMember))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPut, p+"/workspaces/{workspaceId}/security", "updateWorkspaceSecurity",
			"Set how members must sign in, such as requiring two-factor authentication. Owners only, signed in recently; API tokens cannot."),
		auth.SessionOnly(s.updateSecurity))

	s.registerSortLocale(srv) // M5-S10
	s.registerTimeZone(srv)

	leave := httpx.ProtectedOperation(http.MethodPost, p+"/workspaces/{workspaceId}/leave", "leaveWorkspace",
		"Leave a workspace. The last owner cannot leave.")
	leave.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, leave, auth.Protected(s.leave))
}

type memberInput struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
	UserID      uuid.UUID `path:"userId"`
}

type updateMemberInput struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
	UserID      uuid.UUID `path:"userId"`
	Body        struct {
		Role string `json:"role" enum:"owner,admin,editor,commenter,viewer" doc:"The member's new role."`
	}
}

type memberOutput struct {
	Body api.WorkspaceMember
}

func (s *Service) updateMember(ctx context.Context, input *updateMemberInput, actor auth.Actor) (*memberOutput, error) {
	m, err := s.SetRole(ctx, actor, input.WorkspaceID, input.UserID, authz.Role(input.Body.Role))
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &memberOutput{Body: m}, nil
}

func (s *Service) removeMember(ctx context.Context, input *memberInput, actor auth.Actor) (*httpx.NoContent, error) {
	if err := s.RemoveMember(ctx, actor, input.WorkspaceID, input.UserID); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

func (s *Service) leave(ctx context.Context, input *membersInput, actor auth.Actor) (*httpx.NoContent, error) {
	if err := s.RemoveMember(ctx, actor, input.WorkspaceID, actor.UserID); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

type securityInput struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
	Body        api.WorkspaceSecurity
}

func (s *Service) updateSecurity(ctx context.Context, input *securityInput, actor auth.Actor) (*createOutput, error) {
	item, err := s.UpdateSecurity(ctx, actor, input.WorkspaceID, input.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &createOutput{Body: item}, nil
}

type listOutput struct {
	Body []api.WorkspaceInfo
}

func (s *Service) list(ctx context.Context, _ *auth.Empty, actor auth.Actor) (*listOutput, error) {
	items, err := s.authz.Workspaces(ctx, actor.UserID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &listOutput{Body: items}, nil
}

type createInput struct {
	Body struct {
		Name string `json:"name" maxLength:"120" doc:"Name of the workspace."`
	}
}

type createOutput struct {
	Body api.WorkspaceInfo
}

func (s *Service) create(ctx context.Context, input *createInput, actor auth.Actor) (*createOutput, error) {
	item, err := s.Create(ctx, actor, input.Body.Name)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &createOutput{Body: item}, nil
}

type renameInput struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
	Body        struct {
		Name string `json:"name" maxLength:"120" doc:"New name of the workspace."`
	}
}

func (s *Service) rename(ctx context.Context, input *renameInput, actor auth.Actor) (*createOutput, error) {
	item, err := s.Rename(ctx, actor, input.WorkspaceID, input.Body.Name)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &createOutput{Body: item}, nil
}

type membersInput struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
}

type membersOutput struct {
	Body []api.WorkspaceMember
}

func (s *Service) members(ctx context.Context, input *membersInput, actor auth.Actor) (*membersOutput, error) {
	items, err := s.Members(ctx, actor, input.WorkspaceID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &membersOutput{Body: items}, nil
}

type workspaceInput struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
}

func (s *Service) get(ctx context.Context, input *workspaceInput, actor auth.Actor) (*createOutput, error) {
	w, err := s.Get(ctx, actor, input.WorkspaceID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &createOutput{Body: w}, nil
}
