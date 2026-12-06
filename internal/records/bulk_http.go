package records

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
)

// registerBulk mounts the endpoints of edits and deletes over a filter (M7-D08).
func (s *Service) registerBulk(srv *httpx.Server) {
	p := httpx.APIPrefix
	start := httpx.ProtectedOperation(http.MethodPost, p+"/tables/{tableId}/bulk-jobs", "startBulkRecords",
		"Edit or delete every record that matches a filter, as a job in batches under one change set that can be undone")
	start.DefaultStatus = http.StatusAccepted
	start.Errors = append(start.Errors, http.StatusConflict)
	httpx.Register(srv, start, auth.Protected(s.startBulk))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/tables/{tableId}/bulk-jobs/{jobId}", "getBulkRecords",
			"Read the progress of an edit or delete over a filter"),
		auth.Protected(s.getBulk))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPost, p+"/tables/{tableId}/bulk-jobs/{jobId}/cancel", "cancelBulkRecords",
			"Stop an edit or delete over a filter after its current batch; what it changed stays one change"),
		auth.Protected(s.cancelBulk))
}

type bulkStartInput struct {
	TableID uuid.UUID `path:"tableId"`
	Body    api.BulkRecordsRequest
}

type bulkOutput struct {
	Change string `header:"DeskDB-Change" doc:"The change set the job writes under."`
	Body   api.BulkJob
}

type bulkJobInput struct {
	TableID uuid.UUID `path:"tableId"`
	JobID   uuid.UUID `path:"jobId"`
}

func (s *Service) startBulk(ctx context.Context, in *bulkStartInput, actor auth.Actor) (*bulkOutput, error) {
	job, err := s.StartBulk(ctx, actor, in.TableID, in.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &bulkOutput{Change: job.ID.String(), Body: job}, nil
}

func (s *Service) getBulk(ctx context.Context, in *bulkJobInput, actor auth.Actor) (*bulkOutput, error) {
	job, err := s.BulkJob(ctx, actor, in.TableID, in.JobID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &bulkOutput{Change: job.ID.String(), Body: job}, nil
}

func (s *Service) cancelBulk(ctx context.Context, in *bulkJobInput, actor auth.Actor) (*bulkOutput, error) {
	job, err := s.CancelBulk(ctx, actor, in.TableID, in.JobID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &bulkOutput{Change: job.ID.String(), Body: job}, nil
}
