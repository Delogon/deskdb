package templates

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/pages"
)

// Register mounts the endpoints of page templates.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix
	httpx.Register(srv, httpx.ProtectedOperation(http.MethodGet, p+"/bases/{baseId}/page-templates", "listPageTemplates",
		"List the built-in pages, which of them the tables of the base fit, and what would be created for the others"),
		auth.Protected(s.listHTTP))

	create := httpx.ProtectedOperation(http.MethodPost, p+"/bases/{baseId}/page-templates/{templateId}", "createPageFromTemplate",
		"Add a built-in page to a base, with the tables it needs when createTables says so")
	create.DefaultStatus = http.StatusCreated
	httpx.Register(srv, create, auth.Protected(s.createHTTP))
}

type listInput struct {
	BaseID   uuid.UUID `path:"baseId"`
	Language string    `query:"language" doc:"en or de. Without it, your own."`
}

type listOutput struct {
	Body Choices
}

func (s *Service) listHTTP(ctx context.Context, in *listInput, actor auth.Actor) (*listOutput, error) {
	out, err := s.Choices(ctx, actor, in.BaseID, in.Language)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &listOutput{Body: out}, nil
}

type createInput struct {
	BaseID     uuid.UUID `path:"baseId"`
	TemplateID string    `path:"templateId" enum:"task_tracker,crm,inventory,time_series,team_directory"`
	Body       struct {
		Name   string `json:"name,omitempty" maxLength:"120" doc:"Name of the page. Without it that of the template."`
		Access string `json:"access,omitempty" enum:"base,draft" doc:"base (the default) or draft, for you alone."`
		// Tables names the table of a slot instead of the one that fits best.
		Tables       map[string]uuid.UUID `json:"tables,omitempty" doc:"The table to use for a part of the template, such as tasks, contacts, deals, items, readings or people."`
		CreateTables bool                 `json:"createTables,omitempty" doc:"Create the tables that are missing. Needs the right to change the structure of the base."`
		Language     string               `json:"language,omitempty" doc:"en or de: the language of the names. Without it, your own."`
	}
}

type createOutput struct {
	Change string `header:"DeskDB-Change" doc:"The change set of the new page."`
	Body   struct {
		Page pages.Page `json:"page"`
		// CreatedTables are the ids of the tables that were made.
		CreatedTables []uuid.UUID `json:"createdTables" nullable:"false"`
	}
}

func (s *Service) createHTTP(ctx context.Context, in *createInput, actor auth.Actor) (*createOutput, error) {
	ctx, change := history.NewChange(ctx, history.KindCreate, uuid.Nil)
	got, err := s.Use(ctx, actor, in.BaseID, Request{
		Template: in.TemplateID, Name: in.Body.Name, Access: in.Body.Access, Tables: in.Body.Tables,
		CreateTables: in.Body.CreateTables, Language: in.Body.Language,
	}, false)
	var refused *pages.ProblemsError
	switch {
	case errors.As(err, &refused):
		return nil, refused
	case err != nil:
		return nil, httpx.Err(err)
	}
	out := &createOutput{Change: change.Header()}
	out.Body.Page, out.Body.CreatedTables = got.Page, []uuid.UUID{}
	for _, t := range got.Created {
		out.Body.CreatedTables = append(out.Body.CreatedTables, t.ID)
	}
	return out, nil
}
