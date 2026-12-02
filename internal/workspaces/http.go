package workspaces

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
)

// Register mounts the workspace endpoints.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/workspaces", "listWorkspaces", "List the user's workspaces"),
		auth.Protected(s.list))

	create := httpx.ProtectedOperation(http.MethodPost, p+"/workspaces", "createWorkspace", "Create a workspace")
	create.DefaultStatus = http.StatusCreated
	httpx.Register(srv, create, auth.Protected(s.create))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPatch, p+"/workspaces/{workspaceId}", "renameWorkspace", "Rename a workspace"),
		auth.Protected(s.rename))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/workspaces/{workspaceId}/members", "listWorkspaceMembers", "List the members of a workspace"),
		auth.Protected(s.members))
}

type listOutput struct {
	Body []api.WorkspaceInfo
}

func (s *Service) list(ctx context.Context, _ *auth.Empty, actor auth.Actor) (*listOutput, error) {
	items, err := s.List(ctx, actor)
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
