package pages

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/httpx"
)

// Register mounts the page endpoints.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix
	op := httpx.ProtectedOperation

	httpx.Register(srv, op(http.MethodGet, p+"/bases/{baseId}/pages", "listPages",
		"List the pages of a base that you may see, in order, without their documents"), auth.Protected(s.listHTTP))

	create := op(http.MethodPost, p+"/bases/{baseId}/pages", "createPage", "Add a page to a base")
	create.DefaultStatus = http.StatusCreated
	create.Description = "With dryRun nothing is saved: the answer is 200 with the page as it would be and its problems."
	httpx.Register(srv, create, auth.Protected(s.createHTTP))

	order := op(http.MethodPut, p+"/bases/{baseId}/pages/order", "reorderPages",
		"Set the order of a base's pages: send the ids of all pages you see in the order they should have")
	order.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, order, auth.Protected(s.reorderHTTP))

	httpx.Register(srv, op(http.MethodGet, p+"/pages/{pageId}", "getPage",
		"Get one page with its document"), auth.Protected(s.getHTTP))

	update := op(http.MethodPatch, p+"/pages/{pageId}", "updatePage",
		"Rename a page, change who sees it, or change its document as a whole or by operations")
	update.Description = "A document with problems is refused with 422 and the list problems. With dryRun nothing is saved: the answer is 200 with the page as it would be and its problems."
	httpx.Register(srv, update, auth.Protected(s.updateHTTP))

	remove := op(http.MethodDelete, p+"/pages/{pageId}", "trashPage", "Move a page to the trash, from where it can be restored")
	remove.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, remove, auth.Protected(s.deleteHTTP))

	httpx.Register(srv, op(http.MethodGet, p+"/pages/{pageId}/versions", "listPageVersions",
		"List the versions of a page, newest first"), auth.Protected(s.versionsHTTP))
	httpx.Register(srv, op(http.MethodGet, p+"/pages/{pageId}/versions/{version}", "getPageVersion",
		"Get one version of a page with its document"), auth.Protected(s.versionHTTP))
	httpx.Register(srv, op(http.MethodPost, p+"/pages/{pageId}/versions/{version}/restore", "restorePageVersion",
		"Give a page the name, icon and document of an older version, as a new version"), auth.Protected(s.restoreHTTP))

	httpx.Register(srv, op(http.MethodGet, p+"/page-blocks", "listPageBlocks",
		"List the kinds of block a page can have, with their properties and an example"), auth.Protected(s.blocksHTTP))
}

// refused turns an error of the service into the answer.
func refused(err error) error {
	var problems *ProblemsError
	if errors.As(err, &problems) {
		return problems
	}
	return httpx.Err(err)
}

// GetStatus makes the refusal a 422 answer.
func (e *ProblemsError) GetStatus() int { return http.StatusUnprocessableEntity }

// ContentType makes the answer a problem document.
func (e *ProblemsError) ContentType(string) string { return "application/problem+json" }

// MarshalJSON writes the refusal as problem details that list the problems.
func (e *ProblemsError) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Title    string    `json:"title"`
		Status   int       `json:"status"`
		Detail   string    `json:"detail"`
		Problems []Problem `json:"problems"`
	}{http.StatusText(http.StatusUnprocessableEntity), http.StatusUnprocessableEntity, e.Error(), e.Problems})
}

type baseInput struct {
	BaseID uuid.UUID `path:"baseId"`
}

type pageInput struct {
	PageID uuid.UUID `path:"pageId"`
}

type pageListOutput struct {
	Body struct {
		Pages []Summary `json:"pages" nullable:"false"`
	}
}

type pageOutput struct {
	Status int
	Change string `header:"DeskDB-Change" doc:"The change set this request made. Absent for a dry run, and when nothing changed that can be undone."`
	Body   Page
}

type listInput struct {
	BaseID   uuid.UUID `path:"baseId"`
	Problems bool      `query:"problems" doc:"Also say what no longer fits the base, for people who may change pages."`
}

func (s *Service) listHTTP(ctx context.Context, in *listInput, actor auth.Actor) (*pageListOutput, error) {
	list, err := s.List(ctx, actor, in.BaseID, in.Problems)
	if err != nil {
		return nil, httpx.Err(err)
	}
	out := &pageListOutput{}
	out.Body.Pages = list
	return out, nil
}

type createHTTPInput struct {
	BaseID uuid.UUID `path:"baseId"`
	DryRun bool      `query:"dryRun" doc:"Only check, save nothing."`
	Body   CreateInput
}

func (s *Service) createHTTP(ctx context.Context, in *createHTTPInput, actor auth.Actor) (*pageOutput, error) {
	ctx, change := history.NewChange(ctx, history.KindCreate, uuid.Nil)
	p, err := s.Create(ctx, actor, in.BaseID, in.Body, in.DryRun)
	if err != nil {
		return nil, refused(err)
	}
	status := http.StatusCreated
	if in.DryRun {
		status = http.StatusOK
	}
	return &pageOutput{Status: status, Change: change.Header(), Body: p}, nil
}

type pageOrderInput struct {
	BaseID uuid.UUID `path:"baseId"`
	Body   struct {
		IDs []uuid.UUID `json:"ids" maxItems:"200" uniqueItems:"true"`
	}
}

func (s *Service) reorderHTTP(ctx context.Context, in *pageOrderInput, actor auth.Actor) (*httpx.NoContent, error) {
	if err := s.Reorder(ctx, actor, in.BaseID, in.Body.IDs); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

func (s *Service) getHTTP(ctx context.Context, in *pageInput, actor auth.Actor) (*pageOutput, error) {
	p, err := s.Get(ctx, actor, in.PageID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &pageOutput{Status: http.StatusOK, Body: p}, nil
}

type updateHTTPInput struct {
	PageID uuid.UUID `path:"pageId"`
	DryRun bool      `query:"dryRun" doc:"Only check, save nothing."`
	Body   UpdateInput
}

func (s *Service) updateHTTP(ctx context.Context, in *updateHTTPInput, actor auth.Actor) (*pageOutput, error) {
	ctx, change := history.NewChange(ctx, history.KindUpdate, uuid.Nil)
	p, err := s.Update(ctx, actor, in.PageID, in.Body, in.DryRun)
	if err != nil {
		return nil, refused(err)
	}
	return &pageOutput{Status: http.StatusOK, Change: change.Header(), Body: p}, nil
}

type deleteOutput struct {
	Change string `header:"DeskDB-Change" doc:"The change set, to undo this."`
}

func (s *Service) deleteHTTP(ctx context.Context, in *pageInput, actor auth.Actor) (*deleteOutput, error) {
	ctx, change := history.NewChange(ctx, history.KindDelete, uuid.Nil)
	if err := s.Delete(ctx, actor, in.PageID); err != nil {
		return nil, httpx.Err(err)
	}
	return &deleteOutput{Change: change.Header()}, nil
}

type versionsInput struct {
	PageID uuid.UUID `path:"pageId"`
	Limit  int       `query:"limit" minimum:"1" maximum:"200" default:"50"`
	Cursor string    `query:"cursor" doc:"nextCursor of the page before."`
}

type versionsOutput struct {
	Body VersionList
}

func (s *Service) versionsHTTP(ctx context.Context, in *versionsInput, actor auth.Actor) (*versionsOutput, error) {
	list, err := s.Versions(ctx, actor, in.PageID, in.Limit, in.Cursor)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &versionsOutput{Body: list}, nil
}

type versionInput struct {
	PageID  uuid.UUID `path:"pageId"`
	Version int32     `path:"version" minimum:"1"`
}

type versionOutput struct {
	Body VersionDetail
}

func (s *Service) versionHTTP(ctx context.Context, in *versionInput, actor auth.Actor) (*versionOutput, error) {
	v, err := s.VersionOf(ctx, actor, in.PageID, int(in.Version))
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &versionOutput{Body: v}, nil
}

func (s *Service) restoreHTTP(ctx context.Context, in *versionInput, actor auth.Actor) (*pageOutput, error) {
	ctx, change := history.NewChange(ctx, history.KindUpdate, uuid.Nil)
	p, err := s.RestoreVersion(ctx, actor, in.PageID, int(in.Version))
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &pageOutput{Status: http.StatusOK, Change: change.Header(), Body: p}, nil
}

// BlockInfo describes a kind of block, for the editor and for agents.
type BlockInfo struct {
	Name    string `json:"name"`
	Summary string `json:"summary"`
	// HasData says whether the block shows something the page data gives.
	HasData bool           `json:"hasData"`
	Schema  map[string]any `json:"schema" doc:"The JSON Schema of the block's props."`
	Example any            `json:"example" doc:"The props of a small block. Its ids are made up."`
}

type pageBlocksOutput struct {
	Body struct {
		Blocks []BlockInfo `json:"blocks" nullable:"false"`
	}
}

// Catalogue lists every kind of block.
func Catalogue() []BlockInfo {
	out := []BlockInfo{}
	for _, t := range Types() {
		out = append(out, BlockInfo{Name: t.Name, Summary: t.Summary, HasData: t.HasData(), Schema: t.Schema, Example: t.Example})
	}
	return out
}

func (s *Service) blocksHTTP(context.Context, *struct{}, auth.Actor) (*pageBlocksOutput, error) {
	out := &pageBlocksOutput{}
	out.Body.Blocks = Catalogue()
	return out, nil
}
