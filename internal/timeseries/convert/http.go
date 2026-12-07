package convert

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
)

type tableInput struct {
	TableID uuid.UUID `path:"tableId"`
}

type preflightInput struct {
	TableID uuid.UUID `path:"tableId"`
	Body    ConversionRequest
}

type startInput struct {
	TableID uuid.UUID `path:"tableId"`
	Body    ConversionStart
}

type preflightOutput struct{ Body ConversionPreflight }

type conversionOutput struct{ Body Conversion }

// Register adds the REST endpoints. None is an MCP tool: only a person
// converts a table.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix + "/tables/{tableId}/convert"
	tag := []string{"Table conversion"}
	reg := func(method, path, id, summary string, status ...int) huma.Operation {
		op := httpx.ProtectedOperation(method, path, id, summary)
		op.Tags = tag
		op.Errors = append(op.Errors, http.StatusNotFound, http.StatusConflict)
		if len(status) > 0 {
			op.DefaultStatus = status[0]
		}
		return op
	}
	httpx.Register(srv, reg(http.MethodPost, p+"/preflight", "previewTableConversion",
		"Say what blocks converting a table to a time series (or back), what changes, and what it needs"), auth.Protected(s.preflightHTTP))
	start := reg(http.MethodPost, p, "startTableConversion",
		"Convert a table to a time series or back; confirmed by typing the table's name", http.StatusAccepted)
	start.Description = "To a time series, every record gets a new id made from its time. Webhook deliveries and automation runs " +
		"queued before the swap still name the old ids, and ids kept outside DeskDB stop working."
	httpx.Register(srv, start, auth.Protected(s.startHTTP))
	httpx.Register(srv, reg(http.MethodGet, p, "getTableConversion",
		"The latest conversion of a table and how far it is"), auth.Protected(s.getHTTP))
	httpx.Register(srv, reg(http.MethodPost, p+"/cancel", "cancelTableConversion",
		"Cancel the running conversion of a table; until the tables are swapped nothing changes"), auth.Protected(s.cancelHTTP))
}

func (s *Service) preflightHTTP(ctx context.Context, in *preflightInput, actor auth.Actor) (*preflightOutput, error) {
	out, err := s.Preflight(ctx, actor, in.TableID, in.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &preflightOutput{Body: out}, nil
}

func (s *Service) startHTTP(ctx context.Context, in *startInput, actor auth.Actor) (*conversionOutput, error) {
	out, err := s.Start(ctx, actor, in.TableID, in.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &conversionOutput{Body: out}, nil
}

func (s *Service) getHTTP(ctx context.Context, in *tableInput, actor auth.Actor) (*conversionOutput, error) {
	out, err := s.Latest(ctx, actor, in.TableID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &conversionOutput{Body: out}, nil
}

func (s *Service) cancelHTTP(ctx context.Context, in *tableInput, actor auth.Actor) (*conversionOutput, error) {
	out, err := s.Cancel(ctx, actor, in.TableID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &conversionOutput{Body: out}, nil
}
