package views

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"datenbank/internal/api"
	"datenbank/internal/auth"
	"datenbank/internal/httpx"
)

// Register mounts the view endpoints.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix

	create := httpx.ProtectedOperation(http.MethodPost, p+"/tables/{tableId}/views", "createView", "Add a view to a table")
	create.DefaultStatus = http.StatusCreated
	httpx.Register(srv, create, auth.Protected(s.create))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPatch, p+"/views/{viewId}", "updateView",
			"Rename a view or replace its saved configuration"),
		auth.Protected(s.update))

	remove := httpx.ProtectedOperation(http.MethodDelete, p+"/views/{viewId}", "trashView", "Remove a view")
	remove.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, remove, auth.Protected(s.trash))
}

type tableInput struct {
	TableID uuid.UUID `path:"tableId"`
}

type viewInput struct {
	ViewID uuid.UUID `path:"viewId"`
}

type viewOutput struct {
	Body api.View
}

type createInput struct {
	TableID uuid.UUID `path:"tableId"`
	Body    struct {
		Name string `json:"name" maxLength:"120" doc:"Name of the view."`
	}
}

func (s *Service) create(ctx context.Context, input *createInput, actor auth.Actor) (*viewOutput, error) {
	v, err := s.Create(ctx, actor, input.TableID, input.Body.Name)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &viewOutput{Body: v}, nil
}

type updateInput struct {
	ViewID uuid.UUID `path:"viewId"`
	Body   struct {
		Name *string `json:"name,omitempty" maxLength:"120" doc:"New name of the view."`
		// Config replaces the saved configuration of the view.
		Config any `json:"config,omitempty"`
	}
}

func (s *Service) update(ctx context.Context, input *updateInput, actor auth.Actor) (*viewOutput, error) {
	body := input.Body
	v, err := s.Update(ctx, actor, input.ViewID, Changes{Name: body.Name, Config: body.Config})
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &viewOutput{Body: v}, nil
}

func (s *Service) trash(ctx context.Context, input *viewInput, actor auth.Actor) (*httpx.NoContent, error) {
	if err := s.Trash(ctx, actor, input.ViewID); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}
