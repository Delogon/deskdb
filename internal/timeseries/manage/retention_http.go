package manage

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

type tableIn struct {
	BaseID  uuid.UUID `path:"baseId"`
	TableID uuid.UUID `path:"tableId"`
}

// RetentionState is a time series's retention and what the next run removes.
type RetentionState struct {
	Days           *int       `json:"days" doc:"Keep records for this many days; null keeps them forever."`
	PartitionWidth string     `json:"partitionWidth" enum:"day,week,month,year"`
	Next           *Preview   `json:"next,omitempty" doc:"What the next run removes, estimated."`
	NextRunAt      *time.Time `json:"nextRunAt,omitempty"`
}

type retentionOut struct{ Body RetentionState }

type previewIn struct {
	BaseID  uuid.UUID `path:"baseId"`
	TableID uuid.UUID `path:"tableId"`
	Days    int       `query:"days" minimum:"1" maximum:"36500"`
}

type previewOut struct{ Body Preview }

type retentionSetIn struct {
	BaseID  uuid.UUID `path:"baseId"`
	TableID uuid.UUID `path:"tableId"`
	Body    struct {
		Days    *int   `json:"days" minimum:"1" maximum:"36500" doc:"Keep records for this many days, or null to keep them forever."`
		Confirm string `json:"confirm,omitempty" doc:"The table's name, typed by the person. Needed for a number of days: what ages out is removed for good."`
	}
}

// Register mounts the endpoints of retention.
func (r *Retention) Register(srv *httpx.Server) {
	p := httpx.APIPrefix + "/bases/{baseId}/tables/{tableId}/retention"
	get := httpx.ProtectedOperation(http.MethodGet, p, "getTableRetention", "Read the retention of a time-series table and what the next run removes")
	get.Errors = append(get.Errors, http.StatusNotFound)
	httpx.Register(srv, get, auth.Protected(r.get))
	prev := httpx.ProtectedOperation(http.MethodGet, p+"/preview", "previewTableRetention", "Show what a retention of some days would remove at its first run")
	prev.Errors = append(prev.Errors, http.StatusNotFound)
	httpx.Register(srv, prev, auth.Protected(r.preview2))
	set := httpx.ProtectedOperation(http.MethodPut, p, "setTableRetention",
		"Set or change how long a time-series table keeps its records. Old partitions are removed for good; the table's name confirms it")
	set.Errors = append(set.Errors, http.StatusNotFound, http.StatusConflict)
	httpx.Register(srv, set, auth.Protected(r.set))
}

func checkBase(t tables.Table, baseID uuid.UUID) error {
	if t.BaseID != baseID {
		return kernel.NotFound("table")
	}
	return nil
}

func (r *Retention) state(ctx context.Context, t tables.Table) (RetentionState, error) {
	st := RetentionState{Days: t.Storage.RetentionDays, PartitionWidth: t.Storage.PartitionWidth}
	if st.Days != nil {
		p, err := r.preview(ctx, t, *st.Days)
		if err != nil {
			return st, err
		}
		st.Next = &p
		n := nextRun(r.now())
		st.NextRunAt = &n
	}
	return st, nil
}

// nextRun is the next 04:27 UTC after now.
func nextRun(now time.Time) time.Time {
	n := time.Date(now.Year(), now.Month(), now.Day(), 4, 27, 0, 0, time.UTC)
	if !n.After(now) {
		n = n.AddDate(0, 0, 1)
	}
	return n
}

func (r *Retention) get(ctx context.Context, in *tableIn, actor auth.Actor) (*retentionOut, error) {
	_, _, t, err := r.Get(ctx, actor, in.TableID)
	if err == nil {
		err = checkBase(t, in.BaseID)
	}
	if err != nil {
		return nil, httpx.Err(err)
	}
	st, err := r.state(ctx, t)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &retentionOut{Body: st}, nil
}

func (r *Retention) preview2(ctx context.Context, in *previewIn, actor auth.Actor) (*previewOut, error) {
	p, err := r.PreviewDays(ctx, actor, in.TableID, in.Days)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &previewOut{Body: p}, nil
}

func (r *Retention) set(ctx context.Context, in *retentionSetIn, actor auth.Actor) (*retentionOut, error) {
	t, err := r.Set(ctx, actor, in.TableID, in.Body.Days, in.Body.Confirm)
	if err == nil {
		err = checkBase(t, in.BaseID)
	}
	if err != nil {
		return nil, httpx.Err(err)
	}
	st, err := r.state(ctx, t.Unrestricted())
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &retentionOut{Body: st}, nil
}
