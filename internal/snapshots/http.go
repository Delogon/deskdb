package snapshots

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
)

// Register mounts the snapshot endpoints. Owners and admins of the base's
// workspace may use all of them; a viewer, commenter or editor gets 403.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix
	httpx.Register(srv, httpx.ProtectedOperation(http.MethodGet, p+"/bases/{baseId}/snapshots", "listSnapshots", "List the snapshots of a base"),
		auth.Protected(s.list))
	take := httpx.ProtectedOperation(http.MethodPost, p+"/bases/{baseId}/snapshots", "takeSnapshot", "Take a snapshot of a base in the background")
	take.DefaultStatus = http.StatusAccepted
	httpx.Register(srv, take, auth.Protected(s.take))
	httpx.Register(srv, httpx.ProtectedOperation(http.MethodGet, p+"/bases/{baseId}/snapshot-runs", "listSnapshotRuns", "List the recent snapshot, restore and fork jobs of a base"),
		auth.Protected(s.runs))
	httpx.Register(srv, httpx.ProtectedOperation(http.MethodGet, p+"/bases/{baseId}/snapshot-settings", "getSnapshotSettings", "Get the automatic snapshot settings of a base"),
		auth.Protected(s.getSettings))
	httpx.Register(srv, httpx.ProtectedOperation(http.MethodPut, p+"/bases/{baseId}/snapshot-settings", "putSnapshotSettings", "Replace the automatic snapshot settings of a base: daily on or off, and how many daily snapshots to keep"),
		auth.Protected(s.putSettings))
	httpx.Register(srv, httpx.ProtectedOperation(http.MethodGet, p+"/snapshot-runs/{runId}", "getSnapshotRun", "Get the progress of a snapshot job"),
		auth.Protected(s.getRun))
	del := httpx.ProtectedOperation(http.MethodDelete, p+"/snapshots/{snapshotId}", "deleteSnapshot", "Delete a snapshot")
	del.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, del, auth.Protected(s.delete))
	restore := httpx.ProtectedOperation(http.MethodPost, p+"/snapshots/{snapshotId}/restore", "restoreSnapshot",
		"Restore a base from a snapshot in the background, after a snapshot of its current state")
	restore.DefaultStatus = http.StatusAccepted
	httpx.Register(srv, restore, auth.Protected(s.restore))
	fork := httpx.ProtectedOperation(http.MethodPost, p+"/snapshots/{snapshotId}/fork", "forkSnapshot",
		"Create a new base from a snapshot in the background")
	fork.DefaultStatus = http.StatusAccepted
	httpx.Register(srv, fork, auth.Protected(s.fork))
}

type baseInput struct {
	BaseID uuid.UUID `path:"baseId"`
}

type snapshotInput struct {
	SnapshotID uuid.UUID `path:"snapshotId"`
}

type runOutput struct{ Body SnapshotRun }

type listOutput struct{ Body []SnapshotInfo }

type emptyOutput struct{}

type runsOutput struct{ Body []SnapshotRun }

func (s *Service) list(ctx context.Context, in *baseInput, actor auth.Actor) (*listOutput, error) {
	items, err := s.List(ctx, actor, in.BaseID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	if items == nil {
		items = []SnapshotInfo{}
	}
	return &listOutput{Body: items}, nil
}

type takeInput struct {
	BaseID uuid.UUID `path:"baseId"`
	Body   struct {
		Name string `json:"name" maxLength:"120" doc:"What to call the snapshot."`
	}
}

func (s *Service) take(ctx context.Context, in *takeInput, actor auth.Actor) (*runOutput, error) {
	run, err := s.Take(ctx, actor, in.BaseID, in.Body.Name)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &runOutput{Body: run}, nil
}

func (s *Service) runs(ctx context.Context, in *baseInput, actor auth.Actor) (*runsOutput, error) {
	items, err := s.Runs(ctx, actor, in.BaseID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	if items == nil {
		items = []SnapshotRun{}
	}
	return &runsOutput{Body: items}, nil
}

type settingsOutput struct{ Body SnapshotSettings }

func (s *Service) getSettings(ctx context.Context, in *baseInput, actor auth.Actor) (*settingsOutput, error) {
	st, err := s.GetSettings(ctx, actor, in.BaseID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &settingsOutput{Body: st}, nil
}

type putSettingsInput struct {
	BaseID uuid.UUID `path:"baseId"`
	Body   SnapshotSettings
}

func (s *Service) putSettings(ctx context.Context, in *putSettingsInput, actor auth.Actor) (*settingsOutput, error) {
	st, err := s.PutSettings(ctx, actor, in.BaseID, in.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &settingsOutput{Body: st}, nil
}

type runInput struct {
	RunID uuid.UUID `path:"runId"`
}

func (s *Service) getRun(ctx context.Context, in *runInput, actor auth.Actor) (*runOutput, error) {
	run, err := s.GetRun(ctx, actor, in.RunID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &runOutput{Body: run}, nil
}

func (s *Service) delete(ctx context.Context, in *snapshotInput, actor auth.Actor) (*emptyOutput, error) {
	if err := s.Delete(ctx, actor, in.SnapshotID); err != nil {
		return nil, httpx.Err(err)
	}
	return &emptyOutput{}, nil
}

func (s *Service) restore(ctx context.Context, in *snapshotInput, actor auth.Actor) (*runOutput, error) {
	run, err := s.Restore(ctx, actor, in.SnapshotID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &runOutput{Body: run}, nil
}

type forkInput struct {
	SnapshotID uuid.UUID `path:"snapshotId"`
	Body       struct {
		WorkspaceID uuid.UUID `json:"workspaceId,omitempty" doc:"The workspace of the new base; the snapshot's own when empty."`
		Name        string    `json:"name,omitempty" maxLength:"120" doc:"Name of the new base; the snapshot's name when empty."`
	}
}

func (s *Service) fork(ctx context.Context, in *forkInput, actor auth.Actor) (*runOutput, error) {
	run, err := s.Fork(ctx, actor, in.SnapshotID, in.Body.WorkspaceID, in.Body.Name)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &runOutput{Body: run}, nil
}
