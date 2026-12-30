package pages

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/httpx"
)

// Register mounts the page data endpoint.
func (d *DataService) Register(srv *httpx.Server) {
	op := httpx.ProtectedOperation(http.MethodPost, httpx.APIPrefix+"/pages/{pageId}/data", "readPageData",
		"Read the data of a page's blocks, with your own rights")
	op.Description = "Every block is answered by itself: one that you may not see, or that takes too long, does not fail the others."
	httpx.Register(srv, op, auth.Protected(d.dataHTTP))
}

type pageDataInput struct {
	PageID uuid.UUID `path:"pageId"`
	Body   api.PageDataRequest
}

type pageDataOutput struct {
	Body api.PageData
}

func (d *DataService) dataHTTP(ctx context.Context, in *pageDataInput, actor auth.Actor) (*pageDataOutput, error) {
	data, err := d.Data(ctx, actor, in.PageID, in.Body)
	if errors.Is(err, context.DeadlineExceeded) || db.IsStatementTimeout(err) {
		return nil, huma.Error503ServiceUnavailable("The page took too long to read. Try again.")
	}
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &pageDataOutput{Body: data}, nil
}
