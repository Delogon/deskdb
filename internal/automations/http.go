package automations

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
)

// Register mounts the automation endpoints.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/bases/{baseId}/automations", "listAutomations",
			"List a base's automations"),
		auth.Protected(s.list))

	create := httpx.ProtectedOperation(http.MethodPost, p+"/bases/{baseId}/automations", "createAutomation",
		"Create an automation")
	create.DefaultStatus = http.StatusCreated
	httpx.Register(srv, create, auth.Protected(s.create))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/automations/{automationId}", "getAutomation",
			"Get an automation"),
		auth.Protected(s.get))
	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPatch, p+"/automations/{automationId}", "updateAutomation",
			"Change, turn on or turn off an automation"),
		auth.Protected(s.update))

	remove := httpx.ProtectedOperation(http.MethodDelete, p+"/automations/{automationId}", "deleteAutomation",
		"Delete an automation and its run history")
	remove.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, remove, auth.Protected(s.remove))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/automations/{automationId}/runs", "listAutomationRuns",
			"List an automation's runs, newest first"),
		auth.Protected(s.runs))
}

type baseInput struct {
	BaseID uuid.UUID `path:"baseId"`
}

type listOutput struct {
	Body []api.Automation
}

func (s *Service) list(ctx context.Context, input *baseInput, actor auth.Actor) (*listOutput, error) {
	out, err := s.List(ctx, actor, input.BaseID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &listOutput{Body: out}, nil
}

type createInput struct {
	BaseID uuid.UUID `path:"baseId"`
	Body   api.AutomationInput
}

type automationOutput struct {
	Body api.Automation
}

func (s *Service) create(ctx context.Context, input *createInput, actor auth.Actor) (*automationOutput, error) {
	a, err := s.Create(ctx, actor, input.BaseID, input.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &automationOutput{Body: a}, nil
}

type automationInput struct {
	AutomationID uuid.UUID `path:"automationId"`
}

func (s *Service) get(ctx context.Context, input *automationInput, actor auth.Actor) (*automationOutput, error) {
	a, err := s.Get(ctx, actor, input.AutomationID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &automationOutput{Body: a}, nil
}

type updateInput struct {
	AutomationID uuid.UUID `path:"automationId"`
	Body         api.AutomationPatch
}

func (s *Service) update(ctx context.Context, input *updateInput, actor auth.Actor) (*automationOutput, error) {
	a, err := s.Update(ctx, actor, input.AutomationID, input.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &automationOutput{Body: a}, nil
}

func (s *Service) remove(ctx context.Context, input *automationInput, actor auth.Actor) (*httpx.NoContent, error) {
	if err := s.Delete(ctx, actor, input.AutomationID); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

type runsInput struct {
	AutomationID uuid.UUID `path:"automationId"`
	Limit        int       `query:"limit" minimum:"0" maximum:"100" doc:"Runs per page, 50 by default."`
	Cursor       string    `query:"cursor" maxLength:"64"`
}

type runsOutput struct {
	Body api.AutomationRunsPage
}

func (s *Service) runs(ctx context.Context, input *runsInput, actor auth.Actor) (*runsOutput, error) {
	page, err := s.Runs(ctx, actor, input.AutomationID, input.Limit, input.Cursor)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &runsOutput{Body: page}, nil
}
