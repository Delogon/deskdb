package search

// M7-D16: the endpoints of search by meaning.

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
)

func (s *Service) registerMeaning(srv *httpx.Server) {
	tag := []string{"Search by meaning"}
	modes := httpx.ProtectedOperation(http.MethodGet, httpx.APIPrefix+"/bases/{baseId}/search/modes", "getSearchModes",
		"Say which searches the caller has in a base: text, and meaning and hybrid where a field they may read in full has vectors")
	modes.Tags = tag
	modes.Errors = append(modes.Errors, http.StatusNotFound)
	httpx.Register(srv, modes, auth.Protected(s.getModes))

	similar := httpx.ProtectedOperation(http.MethodGet, httpx.APIPrefix+"/tables/{tableId}/records/{recordId}/similar", "getSimilarRecords",
		"List the records most like one by meaning, from its stored vectors; no provider is asked")
	similar.Tags = tag
	similar.Errors = append(similar.Errors, http.StatusNotFound)
	httpx.Register(srv, similar, auth.Protected(s.getSimilar))
}

type modesInput struct {
	BaseID uuid.UUID `path:"baseId"`
}

type modesOutput struct{ Body api.SearchModes }

func (s *Service) getModes(ctx context.Context, in *modesInput, actor auth.Actor) (*modesOutput, error) {
	m, err := s.Modes(ctx, actor, in.BaseID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &modesOutput{Body: m}, nil
}

type similarInput struct {
	TableID  uuid.UUID `path:"tableId"`
	RecordID uuid.UUID `path:"recordId"`
	Limit    int       `query:"limit,omitempty" doc:"How many records, 1 to 50. The default is 10."`
}

type similarOutput struct{ Body api.SimilarRecords }

func (s *Service) getSimilar(ctx context.Context, in *similarInput, actor auth.Actor) (*similarOutput, error) {
	out, err := s.SimilarTo(ctx, actor, in.TableID, in.RecordID, in.Limit)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &similarOutput{Body: out}, nil
}
