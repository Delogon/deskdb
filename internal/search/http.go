package search

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
)

// Register mounts the search endpoint.
func (s *Service) Register(srv *httpx.Server) {
	search := httpx.ProtectedOperation(http.MethodGet, httpx.APIPrefix+"/bases/{baseId}/search", "searchBase",
		"Search the records and the table, view and field names of a base")
	search.Errors = append(search.Errors, http.StatusNotFound)
	httpx.Register(srv, search, auth.Protected(s.search))
	s.registerMeaning(srv) // M7-D16
}

type searchInput struct {
	BaseID uuid.UUID `path:"baseId"`
	Q      string    `query:"q" doc:"Text to find in record values and in the names of tables, views and fields. At most 200 characters."`
	// Limit is the page size, 1 to maxLimit. The default is defaultLimit.
	Limit int `query:"limit,omitempty" doc:"Page size, 1 to 50. The default is 20."`
	// Cursor comes from the previous page's nextCursor.
	Cursor string `query:"cursor,omitempty" doc:"Continues after the page it came from."`
	// Mode is the kind of search (M7-D16).
	Mode string `query:"mode,omitempty" enum:"text,meaning,hybrid" doc:"text (the default) finds the text in names and values. meaning finds records by what they are about, and hybrid combines both; both need a field made searchable by meaning, send the search text to the AI provider and spend the workspace's AI budget, and answer with records only, at most 100 in all pages."`
}

type searchOutput struct {
	Body api.SearchPage
}

func (s *Service) search(ctx context.Context, input *searchInput, actor auth.Actor) (*searchOutput, error) {
	page, err := s.Search(ctx, actor, input.BaseID, Query{Text: input.Q, Limit: input.Limit, Cursor: input.Cursor, Mode: input.Mode})
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &searchOutput{Body: page}, nil
}
