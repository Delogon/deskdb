package records

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
)

// registerChanges mounts the endpoints of change sets (M6-A02).
func (s *Service) registerChanges(srv *httpx.Server) {
	p := httpx.APIPrefix
	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/bases/{baseId}/changes", "listChanges",
			"List the changes made to a base's records, newest first. mine=true lists only the caller's own"),
		auth.Protected(s.listChanges))
	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/changes/{changeId}", "getChange",
			"Read a change and a page of what it did to each record"),
		auth.Protected(s.getChange))
	undo := httpx.ProtectedOperation(http.MethodPost, p+"/changes/{changeId}/undo", "undoChange",
		"Reverse a change as a new change. A token may undo only its own changes; partial undoes what has no conflict")
	undo.Errors = append(undo.Errors, http.StatusConflict, http.StatusForbidden)
	httpx.Register(srv, undo, auth.Protected(s.undoChange))
}

type listChangesInput struct {
	BaseID uuid.UUID `path:"baseId"`
	Mine   bool      `query:"mine" doc:"Only the changes of the caller: those made with the caller's own token, or by the caller."`
	Limit  int       `query:"limit,omitempty" doc:"Page size, 1 to 200. The default is 50."`
	Cursor string    `query:"cursor,omitempty" doc:"Continues with the changes older than the page it came from."`
}

type changePageOutput struct {
	Body api.ChangePage
}

func (s *Service) listChanges(ctx context.Context, input *listChangesInput, actor auth.Actor) (*changePageOutput, error) {
	page, err := s.Changes(ctx, actor, input.BaseID, ChangeOptions{Mine: input.Mine, Limit: input.Limit, Cursor: input.Cursor})
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &changePageOutput{Body: page}, nil
}

type getChangeInput struct {
	ChangeID uuid.UUID `path:"changeId"`
	Limit    int       `query:"limit,omitempty" doc:"How many per-record diffs, 1 to 200. The default is 50."`
	Cursor   string    `query:"cursor,omitempty" doc:"Continues with the diffs after the page it came from."`
}

type changeDetailOutput struct {
	Body api.ChangeDetail
}

func (s *Service) getChange(ctx context.Context, input *getChangeInput, actor auth.Actor) (*changeDetailOutput, error) {
	detail, err := s.Change(ctx, actor, input.ChangeID, DiffOptions{Limit: input.Limit, Cursor: input.Cursor})
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &changeDetailOutput{Body: detail}, nil
}

type undoInput struct {
	ChangeID uuid.UUID `path:"changeId"`
	Body     api.UndoRequest
}

type undoOutput struct {
	Status  int
	Change  string `header:"DeskDB-Change" doc:"The undo, which is a change of its own."`
	Warning string `header:"DeskDB-Warning" doc:"Something the undo did not manage but went on without, such as a safety snapshot that could not be taken."`
	Body    api.UndoResult
}

func (s *Service) undoChange(ctx context.Context, input *undoInput, actor auth.Actor) (*undoOutput, error) {
	result, err := s.Undo(ctx, actor, input.ChangeID, input.Body.Partial)
	if err != nil {
		var refused *UndoConflictsError
		if errors.As(err, &refused) {
			return nil, refused
		}
		return nil, httpx.Err(err)
	}
	out := &undoOutput{Status: http.StatusOK, Body: result}
	if result.State == "running" {
		out.Status = http.StatusAccepted
	}
	if result.ChangeID != nil {
		out.Change = result.ChangeID.String()
	}
	out.Warning = result.Warning
	return out, nil
}

// GetStatus makes the refusal a 409 answer.
func (e *UndoConflictsError) GetStatus() int { return http.StatusConflict }

// ContentType makes the answer a problem document.
func (e *UndoConflictsError) ContentType(string) string { return "application/problem+json" }

// MarshalJSON writes the refusal as problem details that list the conflicts.
func (e *UndoConflictsError) MarshalJSON() ([]byte, error) {
	conflicts := e.Result.Conflicts
	if conflicts == nil {
		conflicts = []api.UndoConflict{}
	}
	return json.Marshal(struct {
		Title     string             `json:"title"`
		Status    int                `json:"status"`
		Detail    string             `json:"detail"`
		Conflicts []api.UndoConflict `json:"conflicts"`
	}{
		Title: http.StatusText(http.StatusConflict), Status: http.StatusConflict,
		Detail:    "Records changed since this change, so nothing was undone. Undo the rest with partial, or resolve the conflicts first.",
		Conflicts: conflicts,
	})
}
