package views

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/httpx"
)

// Register mounts the view endpoints.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix
	s.registerLinks(srv)
	s.registerForms(srv)

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/tables/{tableId}/views", "listViews",
			"List a table's shared views and your personal ones, in order"),
		auth.Protected(s.list))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/views/{viewId}", "getView", "Get one view with its settings"),
		auth.Protected(s.get))

	create := httpx.ProtectedOperation(http.MethodPost, p+"/tables/{tableId}/views", "createView", "Add a view to a table")
	create.DefaultStatus = http.StatusCreated
	httpx.Register(srv, create, auth.Protected(s.create))

	duplicate := httpx.ProtectedOperation(http.MethodPost, p+"/views/{viewId}/duplicate", "duplicateView", "Duplicate a view and its settings")
	duplicate.DefaultStatus = http.StatusCreated
	httpx.Register(srv, duplicate, auth.Protected(s.duplicate))

	order := httpx.ProtectedOperation(http.MethodPut, p+"/tables/{tableId}/views/order", "reorderViews", "Set the order of a table's shared or personal views: send the view ids in the order they should have")
	order.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, order, auth.Protected(s.reorder))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPatch, p+"/views/{viewId}", "updateView",
			"Rename, lock, or configure a view"),
		auth.Protected(s.update))

	remove := httpx.ProtectedOperation(http.MethodDelete, p+"/views/{viewId}", "trashView", "Move a view to the trash, from where it can be restored")
	remove.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, remove, auth.Protected(s.trash))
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
		Name     string `json:"name" maxLength:"120" doc:"Name of the view."`
		Kind     string `json:"kind,omitempty" enum:"grid,kanban,calendar,gallery,form,list,chart,tree,network" doc:"View type. Defaults to grid."`
		Personal bool   `json:"personal,omitempty" doc:"Only the creator can see a personal view."`
	}
}

func (s *Service) create(ctx context.Context, input *createInput, actor auth.Actor) (*viewOutput, error) {
	v, err := s.Create(ctx, actor, input.TableID, CreateOptions{
		Name: input.Body.Name, Kind: input.Body.Kind, Personal: input.Body.Personal,
	})
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &viewOutput{Body: v}, nil
}

type duplicateInput struct {
	ViewID uuid.UUID `path:"viewId"`
	Body   struct {
		Name string `json:"name" maxLength:"120" doc:"Name of the duplicate."`
	}
}

func (s *Service) duplicate(ctx context.Context, input *duplicateInput, actor auth.Actor) (*viewOutput, error) {
	v, err := s.Duplicate(ctx, actor, input.ViewID, input.Body.Name)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &viewOutput{Body: v}, nil
}

type orderInput struct {
	TableID uuid.UUID `path:"tableId"`
	Body    struct {
		Personal bool        `json:"personal,omitempty"`
		IDs      []uuid.UUID `json:"ids" minItems:"1" uniqueItems:"true"`
	}
}

func (s *Service) reorder(ctx context.Context, input *orderInput, actor auth.Actor) (*httpx.NoContent, error) {
	if err := s.Reorder(ctx, actor, input.TableID, input.Body.Personal, input.Body.IDs); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

type updateInput struct {
	ViewID uuid.UUID `path:"viewId"`
	Body   struct {
		Name *string `json:"name,omitempty" maxLength:"120" doc:"New name of the view."`
		// Config replaces the saved configuration of the view.
		Config any   `json:"config,omitempty"`
		Locked *bool `json:"locked,omitempty" doc:"Whether the saved view configuration can be edited."`
	}
}

func (s *Service) update(ctx context.Context, input *updateInput, actor auth.Actor) (*viewOutput, error) {
	body := input.Body
	v, err := s.Update(ctx, actor, input.ViewID, Changes{Name: body.Name, Config: body.Config, Locked: body.Locked})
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

type tableInput struct {
	TableID uuid.UUID `path:"tableId"`
}

type viewsOutput struct {
	Body []api.View
}

func (s *Service) list(ctx context.Context, input *tableInput, actor auth.Actor) (*viewsOutput, error) {
	if _, err := s.tables.Get(ctx, actor, input.TableID, authz.ActionRead); err != nil {
		return nil, httpx.Err(err)
	}
	items, err := s.List(ctx, s.pool, input.TableID, actor.UserID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &viewsOutput{Body: items}, nil
}

func (s *Service) get(ctx context.Context, input *viewInput, actor auth.Actor) (*viewOutput, error) {
	v, err := s.Get(ctx, actor, input.ViewID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &viewOutput{Body: v}, nil
}
