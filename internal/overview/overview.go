// Package overview lists what a base holds: its tables, the views of each, and
// what of the base is in the trash. It is what the base overview page shows and
// what it restores from.
package overview

import (
	"context"
	"fmt"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/httpx"
)

// Bases, Tables, Views and Trash are the modules the overview reads from.
type Bases interface {
	Get(ctx context.Context, actor auth.Actor, baseID uuid.UUID) (api.Base, error)
}

type Tables interface {
	List(ctx context.Context, actor auth.Actor, baseID uuid.UUID) ([]api.TableSummary, error)
}

type Views interface {
	List(ctx context.Context, q db.Querier, tableID, userID uuid.UUID) ([]api.View, error)
}

type Trash interface {
	ListBase(ctx context.Context, actor auth.Actor, baseID uuid.UUID) ([]api.TrashItem, error)
}

// Service builds the overview of a base.
type Service struct {
	bases  Bases
	tables Tables
	views  Views
	trash  Trash
	// query reads the views, with the pool in place of a transaction.
	query db.Querier
}

// New creates the service.
func New(query db.Querier, bases Bases, tables Tables, views Views, trash Trash) *Service {
	return &Service{bases: bases, tables: tables, views: views, trash: trash, query: query}
}

// Get lists the base, its tables with the views the caller may open, and what
// of the base is in the trash. Permission is checked once, by reading the base:
// its tables, views and trash all belong to the same workspace.
func (s *Service) Get(ctx context.Context, actor auth.Actor, baseID uuid.UUID) (api.BaseOverview, error) {
	base, err := s.bases.Get(ctx, actor, baseID)
	if err != nil {
		return api.BaseOverview{}, err
	}
	tables, err := s.tables.List(ctx, actor, baseID)
	if err != nil {
		return api.BaseOverview{}, err
	}
	out := api.BaseOverview{Base: base, Tables: make([]api.TableOverview, 0, len(tables))}
	for _, table := range tables {
		views, err := s.views.List(ctx, s.query, table.ID, actor.UserID)
		if err != nil {
			return api.BaseOverview{}, fmt.Errorf("overview: read views of %s: %w", table.ID, err)
		}
		out.Tables = append(out.Tables, api.TableOverview{
			ID: table.ID, BaseID: table.BaseID, Name: table.Name, Ordinal: table.Ordinal,
			Views: views, CreatedAt: table.CreatedAt,
		})
	}
	if out.Trash, err = s.trash.ListBase(ctx, actor, baseID); err != nil {
		return api.BaseOverview{}, err
	}
	return out, nil
}

// Register mounts the overview endpoint.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix

	op := httpx.ProtectedOperation(http.MethodGet, p+"/bases/{baseId}/overview", "getBaseOverview",
		"List a base's tables with their views, and what of it is in the trash")
	op.Errors = append(op.Errors, http.StatusNotFound)
	httpx.Register(srv, op, auth.Protected(s.get))
}

type overviewInput struct {
	BaseID uuid.UUID `path:"baseId"`
}

type overviewOutput struct {
	Body api.BaseOverview
}

func (s *Service) get(ctx context.Context, input *overviewInput, actor auth.Actor) (*overviewOutput, error) {
	overview, err := s.Get(ctx, actor, input.BaseID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &overviewOutput{Body: overview}, nil
}
