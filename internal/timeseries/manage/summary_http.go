package manage

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// SummaryState is a summary table's definition and how current it is.
type SummaryState struct {
	TableID       uuid.UUID  `json:"tableId"`
	SourceID      uuid.UUID  `json:"sourceId"`
	Bucket        string     `json:"bucket" enum:"minute,hour,day,week,month"`
	State         string     `json:"state" enum:"filling,current,failed" doc:"filling: computing (the first fill or a refresh); current: nothing waits; failed: the last refresh failed."`
	Error         string     `json:"error,omitempty"`
	CurrentUpTo   *time.Time `json:"currentUpTo,omitempty" doc:"The summary was complete up to this moment the last time it caught up."`
	FrozenBefore  *time.Time `json:"frozenBefore,omitempty" doc:"Raw records before this were removed by retention; the summary keeps what it had for them."`
	PendingRanges int        `json:"pendingRanges" doc:"Time ranges of the source that are waiting to be computed again."`
	Definition    Definition `json:"definition"`
}

func stateOf(x Summary) SummaryState {
	st := x.State
	if st == "current" && x.Pending > 0 {
		st = "filling"
	}
	return SummaryState{TableID: x.TableID, SourceID: x.SourceID, Bucket: x.Bucket, State: st, Error: x.Error,
		CurrentUpTo: x.CurrentUpTo, FrozenBefore: x.FrozenBefore, PendingRanges: x.Pending, Definition: x.Def}
}

type summaryCreateIn struct {
	BaseID  uuid.UUID `path:"baseId"`
	TableID uuid.UUID `path:"tableId"`
	Body    SummaryInput
}

type summaryCreateOut struct{ Body api.TableSummary }

type summariesOut struct {
	Body struct {
		Summaries []SummaryState `json:"summaries"`
	}
}

type summaryOut struct{ Body SummaryState }

// Register mounts the endpoints of summary tables.
func (s *Summaries) Register(srv *httpx.Server) {
	p := httpx.APIPrefix + "/bases/{baseId}/tables/{tableId}"
	create := httpx.ProtectedOperation(http.MethodPost, p+"/summaries", "createTableSummary",
		"Define a summary table of a time series: one record per time bucket and series, kept current by DeskDB")
	create.Errors = append(create.Errors, http.StatusNotFound)
	httpx.Register(srv, create, auth.Protected(s.create))
	list := httpx.ProtectedOperation(http.MethodGet, p+"/summaries", "listTableSummaries", "List the summary tables made from a time series")
	list.Errors = append(list.Errors, http.StatusNotFound)
	httpx.Register(srv, list, auth.Protected(s.list))
	get := httpx.ProtectedOperation(http.MethodGet, p+"/summary", "getTableSummary", "Read the definition of a summary table and how current it is")
	get.Errors = append(get.Errors, http.StatusNotFound)
	httpx.Register(srv, get, auth.Protected(s.get))
	del := httpx.ProtectedOperation(http.MethodDelete, p+"/summary", "deleteTableSummary", "Delete a summary table (it moves to the trash)")
	del.Errors = append(del.Errors, http.StatusNotFound)
	httpx.Register(srv, del, auth.Protected(s.del))
	re := httpx.ProtectedOperation(http.MethodPost, p+"/summary/refresh", "refreshTableSummary", "Compute every bucket of a summary table again")
	re.Errors = append(re.Errors, http.StatusNotFound)
	httpx.Register(srv, re, auth.Protected(s.recompute))
}

func (s *Summaries) create(ctx context.Context, in *summaryCreateIn, actor auth.Actor) (*summaryCreateOut, error) {
	t, err := s.Create(ctx, actor, in.TableID, in.Body)
	if err == nil {
		err = checkBase(t, in.BaseID)
	}
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &summaryCreateOut{Body: api.TableSummary{ID: t.ID, BaseID: t.BaseID, Name: t.Name, Ordinal: t.Ordinal,
		CreatedAt: t.CreatedAt, PersonalData: t.PersonalData, StorageKind: string(t.Storage.Kind)}}, nil
}

func (s *Summaries) list(ctx context.Context, in *tableIn, actor auth.Actor) (*summariesOut, error) {
	t, err := s.o.Tables.Get(ctx, actor, in.TableID, authz.ActionRead)
	if err == nil {
		err = checkBase(t, in.BaseID)
	}
	if err != nil {
		return nil, httpx.Err(err)
	}
	out := &summariesOut{}
	out.Body.Summaries = []SummaryState{}
	all, err := s.Of(ctx, in.TableID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	for _, x := range all {
		// A member who cannot see the summary table does not hear of it.
		if _, err := s.o.Tables.Get(ctx, actor, x.TableID, authz.ActionRead); err == nil {
			out.Body.Summaries = append(out.Body.Summaries, stateOf(x))
		}
	}
	return out, nil
}

func (s *Summaries) get(ctx context.Context, in *tableIn, actor auth.Actor) (*summaryOut, error) {
	t, err := s.o.Tables.Get(ctx, actor, in.TableID, authz.ActionRead)
	if err == nil {
		err = checkBase(t, in.BaseID)
	}
	var x Summary
	if err == nil {
		x, err = s.Get(ctx, in.TableID)
	}
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &summaryOut{Body: stateOf(x)}, nil
}

func (s *Summaries) del(ctx context.Context, in *tableIn, actor auth.Actor) (*struct{}, error) {
	ctx = tables.WithSummaryWriter(ctx) // the right to change a summary is checked below
	t, err := s.o.Tables.Get(ctx, actor, in.TableID, authz.ActionSchemaEdit)
	if err == nil {
		err = checkBase(t, in.BaseID)
	}
	if err == nil {
		err = s.Delete(ctx, actor, in.TableID)
	}
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &struct{}{}, nil
}

func (s *Summaries) recompute(ctx context.Context, in *tableIn, actor auth.Actor) (*summaryOut, error) {
	ctx = tables.WithSummaryWriter(ctx)
	t, err := s.o.Tables.Get(ctx, actor, in.TableID, authz.ActionSchemaEdit)
	if err == nil {
		err = checkBase(t, in.BaseID)
	}
	if err == nil && !t.IsSummary() {
		err = kernel.Invalid("This table is not a summary.")
	}
	if err != nil {
		return nil, httpx.Err(err)
	}
	err = pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
		// One full recomputation waiting is enough, however often it is asked for.
		if _, err := tx.Exec(ctx, `INSERT INTO deskdb.summary_dirty (summary_id, from_ts, to_ts)
			SELECT $1, 'epoch', '9999-01-01' WHERE NOT EXISTS (SELECT 1 FROM deskdb.summary_dirty
				WHERE summary_id = $1 AND from_ts <= 'epoch' AND to_ts >= '9999-01-01')`, in.TableID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.summaries SET state = 'filling', error = NULL WHERE table_id = $1`, in.TableID); err != nil {
			return err
		}
		return s.enqueueRefresh(ctx, tx, in.TableID)
	})
	if err != nil {
		return nil, httpx.Err(err)
	}
	x, err := s.Get(ctx, in.TableID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &summaryOut{Body: stateOf(x)}, nil
}
