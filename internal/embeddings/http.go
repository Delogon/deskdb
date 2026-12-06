package embeddings

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
)

type fieldInput struct {
	FieldID uuid.UUID `path:"fieldId"`
}

type enableInput struct {
	FieldID uuid.UUID `path:"fieldId"`
	Body    EmbeddingInput
}

type statusOutput struct{ Body EmbeddingStatus }

type estimateOutput struct{ Body EmbeddingEstimate }

// Register adds the REST endpoints under a field. None is an MCP tool: a
// backfill can only be started by a person.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix + "/fields/{fieldId}/embedding"
	tag := []string{"Search by meaning"}
	reg := func(method, path, id, summary string) huma.Operation {
		op := httpx.ProtectedOperation(method, path, id, summary)
		op.Tags = tag
		return op
	}
	httpx.Register(srv, reg(http.MethodGet, p, "getFieldEmbedding",
		"Say whether a field is or can be searchable by meaning, and how far its vectors are"), auth.Protected(s.getStatus))
	httpx.Register(srv, reg(http.MethodGet, p+"/estimate", "estimateFieldEmbedding",
		"Estimate what making a field searchable by meaning sends and costs, with the consent text"), auth.Protected(s.getEstimate))
	httpx.Register(srv, reg(http.MethodPut, p, "enableFieldEmbedding",
		"Make a field searchable by meaning, or embed it again with the instance's current model"), auth.Protected(s.enable))
	httpx.Register(srv, reg(http.MethodDelete, p, "disableFieldEmbedding",
		"Switch search by meaning off for a field and drop its vectors"), auth.Protected(s.disable))
	httpx.Register(srv, reg(http.MethodPost, p+"/pause", "pauseFieldEmbedding",
		"Pause making the vectors of a field"), auth.Protected(s.pauseHTTP))
	httpx.Register(srv, reg(http.MethodPost, p+"/resume", "resumeFieldEmbedding",
		"Go on making the vectors of a paused field where it stopped"), auth.Protected(s.resumeHTTP))
}

func (s *Service) getStatus(ctx context.Context, in *fieldInput, actor auth.Actor) (*statusOutput, error) {
	st, err := s.Status(ctx, actor, in.FieldID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &statusOutput{Body: st}, nil
}

func (s *Service) getEstimate(ctx context.Context, in *fieldInput, actor auth.Actor) (*estimateOutput, error) {
	est, err := s.Estimate(ctx, actor, in.FieldID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &estimateOutput{Body: est}, nil
}

func (s *Service) enable(ctx context.Context, in *enableInput, actor auth.Actor) (*statusOutput, error) {
	st, err := s.Enable(ctx, actor, in.FieldID, in.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &statusOutput{Body: st}, nil
}

func (s *Service) disable(ctx context.Context, in *fieldInput, actor auth.Actor) (*httpx.NoContent, error) {
	if err := s.Disable(ctx, actor, in.FieldID); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

func (s *Service) pauseHTTP(ctx context.Context, in *fieldInput, actor auth.Actor) (*statusOutput, error) {
	st, err := s.Pause(ctx, actor, in.FieldID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &statusOutput{Body: st}, nil
}

func (s *Service) resumeHTTP(ctx context.Context, in *fieldInput, actor auth.Actor) (*statusOutput, error) {
	st, err := s.Resume(ctx, actor, in.FieldID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &statusOutput{Body: st}, nil
}
