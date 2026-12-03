package bases

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
)

// FirstTableName is what the first table of a new base is called.
const FirstTableName = "Table 1"

// Register mounts the base endpoints.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/workspaces/{workspaceId}/bases", "listBases", "List the bases of a workspace"),
		auth.Protected(s.list))

	create := httpx.ProtectedOperation(http.MethodPost, p+"/workspaces/{workspaceId}/bases", "createBase", "Create a base")
	create.DefaultStatus = http.StatusCreated
	httpx.Register(srv, create, auth.Protected(s.create))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/bases/{baseId}", "getBase", "Get a base"),
		auth.Protected(s.get))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPatch, p+"/bases/{baseId}", "updateBase", "Rename a base or change its icon and colour"),
		auth.Protected(s.update))

	remove := httpx.ProtectedOperation(http.MethodDelete, p+"/bases/{baseId}", "trashBase", "Move a base to the trash")
	remove.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, remove, auth.Protected(s.trash))
}

type workspaceInput struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
}

type listOutput struct {
	Body []api.Base
}

func (s *Service) list(ctx context.Context, input *workspaceInput, actor auth.Actor) (*listOutput, error) {
	items, err := s.List(ctx, actor, input.WorkspaceID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &listOutput{Body: items}, nil
}

type createInput struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
	Body        struct {
		Template string `json:"template,omitempty" doc:"Starter template identifier."`
		Name     string `json:"name" maxLength:"120" doc:"Name of the base."`
		Icon     string `json:"icon,omitempty" maxLength:"32" doc:"Icon: an emoji or a short icon name."`
		Color    string `json:"color,omitempty" doc:"Colour of the base as #rrggbb."`
	}
}

type baseOutput struct {
	Body api.Base
}

func (s *Service) create(ctx context.Context, input *createInput, actor auth.Actor) (*baseOutput, error) {
	body := input.Body
	var base api.Base
	var err error
	if body.Template == "" {
		base, err = s.Create(ctx, actor, input.WorkspaceID, body.Name, body.Icon, body.Color, FirstTableName)
	} else {
		base, err = s.CreateFromTemplate(ctx, actor, input.WorkspaceID, body.Name, body.Icon, body.Color, body.Template)
	}
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &baseOutput{Body: base}, nil
}

type baseInput struct {
	BaseID uuid.UUID `path:"baseId"`
}

func (s *Service) get(ctx context.Context, input *baseInput, actor auth.Actor) (*baseOutput, error) {
	base, err := s.Get(ctx, actor, input.BaseID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &baseOutput{Body: base}, nil
}

type updateInput struct {
	BaseID uuid.UUID `path:"baseId"`
	Body   struct {
		Name  *string `json:"name,omitempty" maxLength:"120" doc:"New name of the base."`
		Icon  *string `json:"icon,omitempty" maxLength:"32" doc:"New icon."`
		Color *string `json:"color,omitempty" doc:"New colour as #rrggbb, or empty for none."`
	}
}

func (s *Service) update(ctx context.Context, input *updateInput, actor auth.Actor) (*baseOutput, error) {
	body := input.Body
	base, err := s.Update(ctx, actor, input.BaseID, Changes{Name: body.Name, Icon: body.Icon, Color: body.Color})
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &baseOutput{Body: base}, nil
}

type noContent struct{}

func (s *Service) trash(ctx context.Context, input *baseInput, actor auth.Actor) (*noContent, error) {
	if err := s.Trash(ctx, actor, input.BaseID); err != nil {
		return nil, httpx.Err(err)
	}
	return &noContent{}, nil
}
