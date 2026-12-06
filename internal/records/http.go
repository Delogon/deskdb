package records

import (
	"context"
	"net/http"
	"reflect"
	"strconv"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/history"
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

	s.registerAggregate(srv)

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/tables/{tableId}/records/{recordId}", "getRecord", "Get one record"),
		auth.Protected(s.get))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/tables/{tableId}/records/{recordId}/history", "listRecordHistory",
			"List who changed what on a record, newest first"),
		auth.Protected(s.history))

	create := httpx.ProtectedOperation(http.MethodPost, p+"/tables/{tableId}/records", "createRecords", "Create records. With ?dryRun=true nothing is written and the answer says what would happen")
	create.DefaultStatus = http.StatusCreated
	create.Responses = writeResponses(srv, []api.Record{}, http.StatusCreated)
	httpx.Register(srv, create, auth.Protected(s.create))

	update := httpx.ProtectedOperation(http.MethodPatch, p+"/tables/{tableId}/records", "updateRecords",
		"Change the given values of records; other values stay. With ?dryRun=true nothing is written")
	update.Responses = writeResponses(srv, []api.Record{}, http.StatusOK)
	httpx.Register(srv, update, auth.Protected(s.update))

	remove := httpx.ProtectedOperation(http.MethodPost, p+"/tables/{tableId}/records/delete", "deleteRecords",
		"Move records to the trash, where they can be restored. With ?dryRun=true nothing is moved")
	remove.Responses = writeResponses(srv, Deleted{}, http.StatusOK)
	httpx.Register(srv, remove, auth.Protected(s.delete))

	// M6-A02: change sets, undo.
	s.registerChanges(srv)

	// M7-D08: edits and deletes over a filter.
	s.registerBulk(srv)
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
	Body api.RecordGroupsResult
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
	DryRun  bool      `query:"dryRun" doc:"Check the request and answer what it would do, with up to 20 sample diffs and the problems, without writing anything."`
	Body    api.RecordsCreate
}

// writeOutput is the answer of a write that can also be a dry run: the
// records it wrote, or what a dry run says it would write. The response
// schemas are set on the operation (writeResponses).
type writeOutput struct {
	Status  int
	Change  string `header:"DeskDB-Change" doc:"The change set this request made. Absent for a dry run."`
	Warning string `header:"DeskDB-Warning" doc:"Something the request did not manage but went on without, such as a safety snapshot that could not be taken."`
	Body    any
}

func (s *Service) create(ctx context.Context, input *createInput, actor auth.Actor) (*writeOutput, error) {
	if input.DryRun {
		result, err := s.DryRunCreate(ctx, actor, input.TableID, input.Body.Records)
		if err != nil {
			return nil, httpx.Err(err)
		}
		return &writeOutput{Status: http.StatusOK, Body: result}, nil
	}
	ctx, change := history.NewChange(ctx, history.KindCreate, input.TableID)
	records, err := s.createRecords(ctx, actor, input.TableID, input.Body.Records, input.Body.FormViewID, nil)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &writeOutput{Status: http.StatusCreated, Change: change.Header(), Warning: change.Warning(), Body: records}, nil
}

type updateInput struct {
	TableID uuid.UUID `path:"tableId"`
	DryRun  bool      `query:"dryRun" doc:"Check the request and answer what it would do, with up to 20 sample diffs and the problems, without writing anything."`
	Body    api.RecordsUpdate
}

func (s *Service) update(ctx context.Context, input *updateInput, actor auth.Actor) (*writeOutput, error) {
	if input.DryRun {
		result, err := s.DryRunUpdate(ctx, actor, input.TableID, input.Body.Records)
		if err != nil {
			return nil, httpx.Err(err)
		}
		return &writeOutput{Status: http.StatusOK, Body: result}, nil
	}
	ctx, change := history.NewChange(ctx, history.KindUpdate, input.TableID)
	records, err := s.Update(ctx, actor, input.TableID, input.Body.Records)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &writeOutput{Status: http.StatusOK, Change: change.Header(), Warning: change.Warning(), Body: records}, nil
}

type deleteInput struct {
	TableID uuid.UUID `path:"tableId"`
	DryRun  bool      `query:"dryRun" doc:"Check the request and answer what it would do, with up to 20 sample diffs and the problems, without writing anything."`
	Body    struct {
		IDs []uuid.UUID `json:"ids" minItems:"1" maxItems:"5000" doc:"The records to delete, at most 5,000 in one request."`
	}
}

// Deleted is the answer of a delete.
type Deleted struct {
	// Deleted is how many records were moved to the trash.
	Deleted  int         `json:"deleted"`
	TrashIDs []uuid.UUID `json:"trashIds" doc:"Trash entries for the records that were deleted."`
}

func (s *Service) delete(ctx context.Context, input *deleteInput, actor auth.Actor) (*writeOutput, error) {
	if input.DryRun {
		result, err := s.DryRunDelete(ctx, actor, input.TableID, input.Body.IDs)
		if err != nil {
			return nil, httpx.Err(err)
		}
		return &writeOutput{Status: http.StatusOK, Body: result}, nil
	}
	ctx, change := history.NewChange(ctx, history.KindDelete, input.TableID)
	trashIDs, err := s.Delete(ctx, actor, input.TableID, input.Body.IDs)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &writeOutput{Status: http.StatusOK, Change: change.Header(), Warning: change.Warning(),
		Body: Deleted{Deleted: len(trashIDs), TrashIDs: trashIDs}}, nil
}

// writeResponses documents the answers of a write that has a dry run: the
// real answer under its status, and the dry-run answer.
func writeResponses(srv *httpx.Server, real any, status int) map[string]*huma.Response {
	reg := srv.API().OpenAPI().Components.Schemas
	schema := func(v any) *huma.Schema { return huma.SchemaFromType(reg, reflect.TypeOf(v)) }
	body := func(desc string, v any) *huma.Response {
		return &huma.Response{Description: desc, Content: map[string]*huma.MediaType{
			"application/json": {Schema: schema(v)},
		}}
	}
	out := map[string]*huma.Response{}
	if status == http.StatusOK {
		out["200"] = &huma.Response{Description: "The records written, or with dryRun=true what the request would do", Content: map[string]*huma.MediaType{
			"application/json": {Schema: &huma.Schema{OneOf: []*huma.Schema{schema(real), schema(api.DryRunResult{})}}},
		}}
		return out
	}
	out[strconv.Itoa(status)] = body("Created", real)
	out["200"] = body("What the request would do (dryRun=true); nothing was written", api.DryRunResult{})
	return out
}
