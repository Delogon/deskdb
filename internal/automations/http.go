package automations

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/danielgtaylor/huma/v2"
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

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPost, p+"/automations/{automationId}/test", "testAutomation",
			"Run an automation now with a sample record, as yourself, and return the finished run"),
		auth.Protected(s.test))
	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPost, p+"/automations/{automationId}/webhook/rotate", "rotateAutomationWebhook",
			"Give a webhook trigger a new URL and signing secret"),
		auth.Protected(s.rotate))

	receive := httpx.Operation(http.MethodPost, p+"/hooks/{token}", "receiveAutomationWebhook",
		"Start a run of the automation whose webhook trigger has this URL")
	receive.Tags = []string{"Automations"}
	receive.DefaultStatus = http.StatusAccepted
	receive.MaxBodyBytes = MaxHookBody
	receive.Errors = append(receive.Errors, http.StatusUnauthorized, http.StatusNotFound, http.StatusConflict,
		http.StatusRequestEntityTooLarge, http.StatusTooManyRequests)
	httpx.Register(srv, receive, s.receive)
}

type testInput struct {
	AutomationID uuid.UUID `path:"automationId"`
	Body         api.AutomationTestInput
}

type runOutput struct {
	Body api.AutomationRun
}

func (s *Service) test(ctx context.Context, input *testInput, actor auth.Actor) (*runOutput, error) {
	run, err := s.TestRun(ctx, actor, input.AutomationID, input.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &runOutput{Body: run}, nil
}

func (s *Service) rotate(ctx context.Context, input *automationInput, actor auth.Actor) (*automationOutput, error) {
	a, err := s.RotateWebhook(ctx, actor, input.AutomationID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &automationOutput{Body: a}, nil
}

type hookInput struct {
	Token       string `path:"token" maxLength:"128"`
	ContentType string `header:"Content-Type"`
	Timestamp   string `header:"Deskdb-Timestamp" doc:"Unix seconds, for a trigger that requires a signature."`
	Signature   string `header:"Deskdb-Signature" doc:"v1=<hex HMAC-SHA256 of timestamp.body>, for a trigger that requires a signature."`
	Chain       string `header:"Deskdb-Automation-Chain" doc:"Set by deskdb on calls its automations make, so loops through this URL are stopped."`
	RawBody     []byte
	query       url.Values
}

// Resolve keeps the query string, which the run can refer to.
func (h *hookInput) Resolve(ctx huma.Context) []error {
	u := ctx.URL()
	h.query = u.Query()
	return nil
}

func (s *Service) receive(ctx context.Context, input *hookInput) (*httpx.NoContent, error) {
	err := s.Receive(ctx, Hook{
		Token: input.Token, ContentType: input.ContentType, Timestamp: input.Timestamp,
		Signature: input.Signature, Chain: input.Chain, Body: input.RawBody, Query: input.query,
	})
	if errors.Is(err, ErrHookSignature) {
		return nil, huma.Error401Unauthorized("The request is not signed with the webhook's signing secret.")
	}
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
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
