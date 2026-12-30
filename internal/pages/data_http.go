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
	Body   DataInput
}

// DataInput asks for the data of a page as it is stored, or as somebody who
// edits it has it on screen.
type DataInput struct {
	api.PageDataRequest
	Document *Document `json:"document,omitempty" doc:"Answers for this document instead of the saved one, for a preview. Only for people who may change the page. Nothing is saved."`
}

type pageDataOutput struct {
	Body PageData
}

func (d *DataService) dataHTTP(ctx context.Context, in *pageDataInput, actor auth.Actor) (*pageDataOutput, error) {
	data, err := d.Preview(ctx, actor, in.PageID, in.Body.Document, in.Body.PageDataRequest)
	if errors.Is(err, context.DeadlineExceeded) || db.IsStatementTimeout(err) {
		return nil, huma.Error503ServiceUnavailable("The page took too long to read. Try again.")
	}
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &pageDataOutput{Body: data}, nil
}
