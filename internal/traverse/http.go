package traverse

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
)

// Register mounts the endpoint of the walks.
func (s *Service) Register(srv *httpx.Server) {
	op := httpx.ProtectedOperation(http.MethodPost, httpx.APIPrefix+"/bases/{baseId}/traverse", "traverseBase",
		"Walk the links of a base: the records around a record, everything below it, the chain above it, or one shortest connection to another record")
	op.Errors = append(op.Errors, http.StatusNotFound)
	httpx.Register(srv, op, auth.Protected(s.traverse))
}

type traverseInput struct {
	BaseID uuid.UUID `path:"baseId"`
	Body   Request
}

type traverseOutput struct {
	Body Result
}

func (s *Service) traverse(ctx context.Context, input *traverseInput, actor auth.Actor) (*traverseOutput, error) {
	res, err := s.Run(ctx, actor, input.BaseID, input.Body, Options{})
	if err != nil {
		return nil, httpx.Err(err)
	}
	if res.Nodes == nil {
		res.Nodes = []Node{}
	}
	if res.Edges == nil {
		res.Edges = []Edge{}
	}
	return &traverseOutput{Body: res}, nil
}
