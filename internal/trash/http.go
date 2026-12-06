package trash

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/httpx"
)

// Register mounts the trash endpoints.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/workspaces/{workspaceId}/trash", "listTrash",
			"List what a workspace has in its trash"),
		auth.Protected(s.list))

	restore := httpx.ProtectedOperation(http.MethodPost, p+"/trash/{trashId}/restore", "restoreFromTrash",
		"Put something back from the trash")
	httpx.Register(srv, restore, auth.Protected(s.restore))
	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPost, p+"/tables/{tableId}/trash/restore-records", "restoreTrashedRecords",
			"Restore a batch of records to a table atomically"),
		auth.Protected(s.restoreRecords))

	purge := httpx.ProtectedOperation(http.MethodDelete, p+"/trash/{trashId}", "purgeFromTrash",
		"Delete an item from the trash permanently. This cannot be undone: use restoreFromTrash to get it back instead")
	purge.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, purge, auth.Protected(s.purge))
}

type workspaceInput struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
}

type listOutput struct {
	Body []api.TrashItem
}

func (s *Service) list(ctx context.Context, input *workspaceInput, actor auth.Actor) (*listOutput, error) {
	items, err := s.List(ctx, actor, input.WorkspaceID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &listOutput{Body: items}, nil
}

type trashInput struct {
	TrashID uuid.UUID `path:"trashId"`
}

type restoreOutput struct {
	// Change is the change set of a restored record (M6-A02); restoring a table
	// or a field writes no records and names none.
	Change string `header:"DeskDB-Change" doc:"The change set a restored record made."`
	Body   api.TrashItem
}

func (s *Service) restore(ctx context.Context, input *trashInput, actor auth.Actor) (*restoreOutput, error) {
	ctx, change := history.NewChange(ctx, history.KindRestore, uuid.Nil)
	item, err := s.Restore(ctx, actor, input.TrashID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &restoreOutput{Change: change.Header(), Body: item}, nil
}

type restoreRecordsInput struct {
	TableID uuid.UUID `path:"tableId"`
	Body    struct {
		TrashIDs []uuid.UUID `json:"trashIds" minItems:"1" maxItems:"500" uniqueItems:"true"`
	}
}

type restoredRecordsOutput struct {
	Change string `header:"DeskDB-Change" doc:"The change set this restore made."`
	Body   []api.TrashItem
}

func (s *Service) restoreRecords(ctx context.Context, input *restoreRecordsInput, actor auth.Actor) (*restoredRecordsOutput, error) {
	ctx, change := history.NewChange(ctx, history.KindRestore, input.TableID)
	items, err := s.RestoreRecords(ctx, actor, input.TableID, input.Body.TrashIDs)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &restoredRecordsOutput{Change: change.Header(), Body: items}, nil
}

func (s *Service) purge(ctx context.Context, input *trashInput, actor auth.Actor) (*httpx.NoContent, error) {
	if err := s.Purge(ctx, actor, input.TrashID); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}
