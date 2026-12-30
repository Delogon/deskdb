package tablehealth

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
)

// Register mounts the table health endpoints of a base.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix

	baseOp := httpx.ProtectedOperation(http.MethodGet, p+"/bases/{baseId}/health", "getBaseHealth",
		"Health of the base's tables: records, size, growth, size class, findings and running heavy jobs")
	baseOp.Errors = append(baseOp.Errors, http.StatusNotFound)
	httpx.Register(srv, baseOp, auth.Protected(s.getBase))

	tableOp := httpx.ProtectedOperation(http.MethodGet, p+"/bases/{baseId}/tables/{tableId}/health", "getTableHealth",
		"Health of one table")
	tableOp.Errors = append(tableOp.Errors, http.StatusNotFound)
	httpx.Register(srv, tableOp, auth.Protected(s.getTable))

	apply := httpx.ProtectedOperation(http.MethodPost, p+"/bases/{baseId}/tables/{tableId}/health/actions", "applyHealthAction",
		"Apply the action of a finding, named by its kind and fields")
	apply.Errors = append(apply.Errors, http.StatusNotFound, http.StatusConflict)
	httpx.Register(srv, apply, auth.Protected(s.apply))

	dismiss := httpx.ProtectedOperation(http.MethodPost, p+"/bases/{baseId}/tables/{tableId}/health/dismissals", "dismissHealthFinding",
		"Dismiss a kind of finding for a table until its severity rises")
	dismiss.Errors = append(dismiss.Errors, http.StatusNotFound)
	httpx.Register(srv, dismiss, auth.Protected(s.dismiss))

	// M8-P20
	count := httpx.ProtectedOperation(http.MethodGet, p+"/bases/{baseId}/suggestions/count", "countSuggestions",
		"How many open suggestions of the base the caller can act on")
	count.Errors = append(count.Errors, http.StatusNotFound)
	httpx.Register(srv, count, auth.Protected(s.count))

	hide := httpx.ProtectedOperation(http.MethodPost, p+"/bases/{baseId}/tables/{tableId}/suggestions/dismissals", "hideSuggestion",
		"Hide one suggestion for 30 days or for good, or show it again")
	hide.Errors = append(hide.Errors, http.StatusNotFound)
	httpx.Register(srv, hide, auth.Protected(s.hideSuggestion))

	cancel := httpx.ProtectedOperation(http.MethodPost, p+"/bases/{baseId}/health/jobs/{jobId}/cancel", "cancelHealthJob",
		"Ask a running heavy job of the base to stop")
	cancel.DefaultStatus = http.StatusNoContent
	cancel.Errors = append(cancel.Errors, http.StatusNotFound, http.StatusConflict)
	httpx.Register(srv, cancel, auth.Protected(s.cancel))
}

type baseInput struct {
	BaseID uuid.UUID `path:"baseId"`
}

type tableInput struct {
	BaseID  uuid.UUID `path:"baseId"`
	TableID uuid.UUID `path:"tableId"`
}

type baseHealthOutput struct{ Body BaseHealth }

type tableHealthOutput struct{ Body TableHealth }

func (s *Service) getBase(ctx context.Context, in *baseInput, actor auth.Actor) (*baseHealthOutput, error) {
	h, err := s.BaseHealth(ctx, actor, in.BaseID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &baseHealthOutput{Body: h}, nil
}

func (s *Service) getTable(ctx context.Context, in *tableInput, actor auth.Actor) (*tableHealthOutput, error) {
	h, err := s.TableHealth(ctx, actor, in.BaseID, in.TableID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &tableHealthOutput{Body: h}, nil
}

// ActionRequest names a finding by its kind and the fields it is about.
type ActionRequest struct {
	Kind     string      `json:"kind" minLength:"1" maxLength:"100" doc:"The kind of the finding, such as index.missing."`
	FieldIDs []uuid.UUID `json:"fieldIds,omitempty" maxItems:"50" doc:"The fields the finding is about, as the health view lists them."`
}

type applyInput struct {
	BaseID  uuid.UUID `path:"baseId"`
	TableID uuid.UUID `path:"tableId"`
	Body    ActionRequest
}

func (s *Service) apply(ctx context.Context, in *applyInput, actor auth.Actor) (*tableHealthOutput, error) {
	h, err := s.Apply(ctx, actor, in.BaseID, in.TableID, in.Body.Kind, in.Body.FieldIDs)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &tableHealthOutput{Body: h}, nil
}

// DismissRequest names the kind of finding to dismiss.
type DismissRequest struct {
	Kind string `json:"kind" minLength:"1" maxLength:"100" doc:"The kind of the finding, such as table.bloat."`
}

type dismissInput struct {
	BaseID  uuid.UUID `path:"baseId"`
	TableID uuid.UUID `path:"tableId"`
	Body    DismissRequest
}

func (s *Service) dismiss(ctx context.Context, in *dismissInput, actor auth.Actor) (*tableHealthOutput, error) {
	h, err := s.Dismiss(ctx, actor, in.BaseID, in.TableID, in.Body.Kind)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &tableHealthOutput{Body: h}, nil
}

type cancelInput struct {
	BaseID uuid.UUID `path:"baseId"`
	JobID  uuid.UUID `path:"jobId"`
}

func (s *Service) cancel(ctx context.Context, in *cancelInput, actor auth.Actor) (*httpx.NoContent, error) {
	if err := s.CancelJob(ctx, actor, in.BaseID, in.JobID); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

// SuggestionCount is the number in the badge of a base.
type SuggestionCount struct {
	Count int `json:"count" doc:"Open suggestions the caller can act on. It follows the daily check, so a new one may take a day."`
}

type countOutput struct{ Body SuggestionCount }

func (s *Service) count(ctx context.Context, in *baseInput, actor auth.Actor) (*countOutput, error) {
	n, err := s.Count(ctx, actor, in.BaseID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &countOutput{Body: SuggestionCount{Count: n}}, nil
}

// HideRequest names one suggestion and what to do with it.
type HideRequest struct {
	Kind     string      `json:"kind" minLength:"1" maxLength:"60" doc:"The kind of the finding."`
	FieldIDs []uuid.UUID `json:"fieldIds,omitempty" maxItems:"50" doc:"Its fields, as the health view lists them."`
	How      string      `json:"how" enum:"later,never,restore" doc:"later: hidden for 30 days. never: for good, for this field. restore: shown again."`
}

type hideInput struct {
	BaseID  uuid.UUID `path:"baseId"`
	TableID uuid.UUID `path:"tableId"`
	Body    HideRequest
}

func (s *Service) hideSuggestion(ctx context.Context, in *hideInput, actor auth.Actor) (*tableHealthOutput, error) {
	h, err := s.HideSuggestion(ctx, actor, in.BaseID, in.TableID, in.Body.Kind, in.Body.FieldIDs, in.Body.How)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &tableHealthOutput{Body: h}, nil
}
