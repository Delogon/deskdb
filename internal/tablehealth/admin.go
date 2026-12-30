package tablehealth

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/admin/adminroute"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/pgconn"
)

// The instance-wide list for administrators: the largest tables, the tables
// with findings that need attention, and every running heavy job. An
// administrator is not narrowed by field rules, and sees the same numbers
// and names as a base owner: never a value.

const (
	adminLargest   = 20
	adminAttention = 100
)

// AdminTable is a table of the instance with its base.
type AdminTable struct {
	TableHealth
	BaseName    string    `json:"baseName"`
	WorkspaceID uuid.UUID `json:"workspaceId"`
}

// AdminOverview is the instance-wide table health.
type AdminOverview struct {
	// Tables is how many live tables the instance has; TotalBytes what they take.
	Tables     int   `json:"tables"`
	TotalBytes int64 `json:"totalBytes"`
	LargeRows  int64 `json:"largeRows"`
	// Largest are the biggest tables by size on disk.
	Largest []AdminTable `json:"largest" nullable:"false"`
	// Attention are the tables with a finding of severity attention that no
	// one dismissed (or that rose above its dismissal).
	Attention []AdminTable `json:"attention" nullable:"false"`
	// Jobs are the queued and running heavy jobs of the whole instance.
	Jobs []jobs.HeavyStatus `json:"jobs" nullable:"false"`
	// AppDatabases are the app databases with size and growth (PC07).
	AppDatabases []pgconn.AppSize `json:"appDatabases" nullable:"false"`
}

// Overview builds the instance-wide view.
func (s *Service) Overview(ctx context.Context) (AdminOverview, error) {
	es, err := s.snapshotsOf(ctx, nil)
	if err != nil {
		return AdminOverview{}, err
	}
	ids := make([]uuid.UUID, 0, len(es))
	for _, e := range es {
		ids = append(ids, e.Table.ID)
	}
	dis, err := s.readDismissals(ctx, ids)
	if err != nil {
		return AdminOverview{}, err
	}
	heavy, err := s.openJobs(ctx, nil)
	if err != nil {
		return AdminOverview{}, err
	}
	type baseInfo struct {
		name string
		ws   uuid.UUID
	}
	bases := map[uuid.UUID]baseInfo{}
	rows, err := s.o.Pool.Query(ctx, `SELECT id, name, workspace_id FROM deskdb.bases WHERE deleted_at IS NULL`)
	if err != nil {
		return AdminOverview{}, err
	}
	for rows.Next() {
		var id uuid.UUID
		var b baseInfo
		if err := rows.Scan(&id, &b.name, &b.ws); err != nil {
			rows.Close()
			return AdminOverview{}, err
		}
		bases[id] = b
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return AdminOverview{}, err
	}

	out := AdminOverview{Tables: len(es), LargeRows: s.largeRows(ctx), Largest: []AdminTable{}, Attention: []AdminTable{}, Jobs: []jobs.HeavyStatus{}}
	all := make([]AdminTable, 0, len(es))
	for _, e := range es {
		h := view(e, nil, dis[e.Table.ID], heavy)
		out.TotalBytes += h.TotalBytes
		b := bases[e.Table.BaseID]
		all = append(all, AdminTable{TableHealth: h, BaseName: b.name, WorkspaceID: b.ws})
	}
	for _, t := range all {
		for _, f := range t.Findings {
			if f.Severity == Attention.String() && !f.Dismissed {
				out.Attention = append(out.Attention, t)
				break
			}
		}
	}
	slices.SortStableFunc(all, func(a, b AdminTable) int {
		switch {
		case a.TotalBytes > b.TotalBytes:
			return -1
		case a.TotalBytes < b.TotalBytes:
			return 1
		}
		return 0
	})
	out.Largest = all[:min(len(all), adminLargest)]
	if len(out.Attention) > adminAttention {
		out.Attention = out.Attention[:adminAttention]
	}
	out.Jobs = append(out.Jobs, heavy...)
	if out.AppDatabases, err = pgconn.AppSizes(ctx, s.o.Pool); err != nil {
		return AdminOverview{}, err
	}
	return out, nil
}

// AdminCancelJob asks any heavy job to stop (instance administrators).
func (s *Service) AdminCancelJob(ctx context.Context, actor auth.Actor, jobID uuid.UUID) error {
	if s.o.Heavy == nil {
		return kernel.NotFound("job")
	}
	j, err := s.o.Heavy.Get(ctx, jobID)
	if errors.Is(err, pgx.ErrNoRows) {
		return kernel.NotFound("job")
	}
	if err != nil {
		return err
	}
	ok, err := s.o.Heavy.Cancel(ctx, jobID)
	if err != nil {
		return err
	}
	if !ok {
		return kernel.Conflict("The job is not running or queued any more.")
	}
	details := map[string]any{"kind": j.Kind}
	if j.BaseID != nil {
		details["baseId"] = *j.BaseID
	}
	if j.TableID != nil {
		details["tableId"] = *j.TableID
	}
	return audit.Add(ctx, s.o.Pool, audit.Entry{
		ActorID: actorID(actor), Action: audit.AdminHeavyJobCancel,
		ObjectType: "job", ObjectID: jobID.String(), Details: details,
	})
}

// RegisterAdmin mounts the administrators' endpoints.
func (s *Service) RegisterAdmin(srv *httpx.Server) {
	httpx.Register(srv,
		adminroute.Operation(http.MethodGet, adminroute.Path+"/table-health", "getAdminTableHealth",
			"The largest tables, the tables with findings that need attention, and the running heavy jobs"),
		adminroute.Guard(s.adminOverview))
	cancel := adminroute.Operation(http.MethodPost, adminroute.Path+"/table-health/jobs/{jobId}/cancel", "cancelAdminHeavyJob",
		"Ask a running heavy job to stop")
	cancel.DefaultStatus = http.StatusNoContent
	cancel.Errors = append(cancel.Errors, http.StatusConflict)
	httpx.Register(srv, cancel, adminroute.Guard(s.adminCancel))
}

type adminOverviewOutput struct{ Body AdminOverview }

func (s *Service) adminOverview(ctx context.Context, _ *struct{}, _ auth.Actor) (*adminOverviewOutput, error) {
	o, err := s.Overview(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &adminOverviewOutput{Body: o}, nil
}

type adminCancelInput struct {
	JobID uuid.UUID `path:"jobId"`
}

func (s *Service) adminCancel(ctx context.Context, in *adminCancelInput, actor auth.Actor) (*httpx.NoContent, error) {
	if err := s.AdminCancelJob(ctx, actor, in.JobID); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}
