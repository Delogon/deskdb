package records

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
)

// Register mounts the record endpoints.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPost, p+"/tables/{tableId}/records/query", "queryRecords",
			"Select a page of records with filters, sorts and a cursor"),
		auth.Protected(s.query))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPost, p+"/tables/{tableId}/records/groups", "queryRecordGroups", "Summarize nested groups in the filtered record set"),
		auth.Protected(s.groups))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPost, p+"/tables/{tableId}/records/summaries", "queryRecordSummaries", "Aggregate columns over the full filtered record set"),
		auth.Protected(s.columnSummaries))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/tables/{tableId}/records/{recordId}", "getRecord", "Get one record"),
		auth.Protected(s.get))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/tables/{tableId}/records/{recordId}/history", "listRecordHistory",
			"List who changed what on a record, newest first"),
		auth.Protected(s.history))

	create := httpx.ProtectedOperation(http.MethodPost, p+"/tables/{tableId}/records", "createRecords", "Create records")
	create.DefaultStatus = http.StatusCreated
	httpx.Register(srv, create, auth.Protected(s.create))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPatch, p+"/tables/{tableId}/records", "updateRecords",
			"Change the given values of records"),
		auth.Protected(s.update))

	remove := httpx.ProtectedOperation(http.MethodPost, p+"/tables/{tableId}/records/delete", "deleteRecords",
		"Move records to the trash")
	httpx.Register(srv, remove, auth.Protected(s.delete))
}

type pageOutput struct {
	Body api.RecordsPage
}

type queryInput struct {
	TableID uuid.UUID `path:"tableId"`
	Body    api.RecordsQuery
}

func (s *Service) query(ctx context.Context, input *queryInput, actor auth.Actor) (*pageOutput, error) {
	body := input.Body
	page, err := s.Query(ctx, actor, input.TableID, Query{
		FieldIDs: body.FieldIds, Sorts: body.Sorts, Filter: body.Filter, Search: body.Search, SearchFieldIDs: body.SearchFieldIds,
		ColorByField: body.ColorByFieldID, ColorRules: body.ColorRules, CalendarWindow: body.CalendarWindow,
		Limit: body.Limit, Cursor: body.Cursor, IncludeCount: body.IncludeCount,
	})
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &pageOutput{Body: page}, nil
}

type groupsInput struct {
	TableID uuid.UUID `path:"tableId"`
	Body    api.RecordGroupsQuery
}

type groupsOutput struct {
	Body []api.RecordGroup
}

func (s *Service) groups(ctx context.Context, input *groupsInput, actor auth.Actor) (*groupsOutput, error) {
	groups, err := s.Groups(ctx, actor, input.TableID, input.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &groupsOutput{Body: groups}, nil
}

type summariesInput struct {
	TableID uuid.UUID `path:"tableId"`
	Body    api.RecordSummariesQuery
}

type summariesOutput struct {
	Body map[string]any
}

func (s *Service) columnSummaries(ctx context.Context, input *summariesInput, actor auth.Actor) (*summariesOutput, error) {
	out, err := s.Summarize(ctx, actor, input.TableID, input.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &summariesOutput{Body: out}, nil
}

type recordInput struct {
	TableID  uuid.UUID `path:"tableId"`
	RecordID uuid.UUID `path:"recordId"`
}

type recordOutput struct {
	Body api.Record
}

func (s *Service) get(ctx context.Context, input *recordInput, actor auth.Actor) (*recordOutput, error) {
	record, err := s.Get(ctx, actor, input.TableID, input.RecordID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &recordOutput{Body: record}, nil
}

type historyInput struct {
	TableID  uuid.UUID `path:"tableId"`
	RecordID uuid.UUID `path:"recordId"`
	Limit    int       `query:"limit,omitempty" doc:"Page size, 1 to 200. The default is 50."`
	Cursor   string    `query:"cursor,omitempty" doc:"Continues with the entries older than the page it came from."`
}

type historyOutput struct {
	Body api.RecordHistoryPage
}

func (s *Service) history(ctx context.Context, input *historyInput, actor auth.Actor) (*historyOutput, error) {
	page, err := s.History(ctx, actor, input.TableID, input.RecordID, input.Limit, input.Cursor)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &historyOutput{Body: page}, nil
}

type createInput struct {
	TableID uuid.UUID `path:"tableId"`
	Body    api.RecordsCreate
}

type recordsOutput struct {
	Body []api.Record
}

func (s *Service) create(ctx context.Context, input *createInput, actor auth.Actor) (*recordsOutput, error) {
	records, err := s.createRecords(ctx, actor, input.TableID, input.Body.Records, input.Body.FormViewID, nil)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &recordsOutput{Body: records}, nil
}

type updateInput struct {
	TableID uuid.UUID `path:"tableId"`
	Body    api.RecordsUpdate
}

func (s *Service) update(ctx context.Context, input *updateInput, actor auth.Actor) (*recordsOutput, error) {
	records, err := s.Update(ctx, actor, input.TableID, input.Body.Records)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &recordsOutput{Body: records}, nil
}

type deleteInput struct {
	TableID uuid.UUID `path:"tableId"`
	Body    struct {
		IDs []uuid.UUID `json:"ids" minItems:"1" maxItems:"5000" doc:"The records to delete, at most 5,000 in one request."`
	}
}

type deletedOutput struct {
	Body struct {
		// Deleted is how many records were moved to the trash.
		Deleted  int         `json:"deleted"`
		TrashIDs []uuid.UUID `json:"trashIds" doc:"Trash entries for the records that were deleted."`
	}
}

func (s *Service) delete(ctx context.Context, input *deleteInput, actor auth.Actor) (*deletedOutput, error) {
	trashIDs, err := s.Delete(ctx, actor, input.TableID, input.Body.IDs)
	if err != nil {
		return nil, httpx.Err(err)
	}
	out := &deletedOutput{}
	out.Body.Deleted = len(trashIDs)
	out.Body.TrashIDs = trashIDs
	return out, nil
}
