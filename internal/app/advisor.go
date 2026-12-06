package app

// M7-D02: the index advisor and the managed indexes.

import (
	"context"
	"log/slog"
	"time"

	"github.com/Delogon/deskdb/internal/advisor"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tablehealth"
)

// wireAdvisor builds the advisor, gives the records service its recorder,
// tells the tables service to drop the indexes of a field that goes away, and
// registers the advisor as a table health source.
func (a *App) wireAdvisor(opts Options, log *slog.Logger) error {
	advisor.DefineSettings(a.Settings)
	svc, err := advisor.New(advisor.Options{
		Pool: opts.Pool, Tables: a.Tables, Settings: a.Settings, Queue: a.Jobs, Heavy: a.Heavy,
		Log: log, Authz: a.Authz,
		// The health service decides the size class (storage.large_rows) and
		// sums the partitions of a partitioned table.
		Snapshot: a.TableHealth.SnapshotOf,
		// M7-D12: vector index builds stay within the profile's memory.
		VectorMemoryMB: kernel.EmbeddingIndexMemory(opts.Cfg.Profile),
	})
	if err != nil {
		return err
	}
	a.Advisor = svc
	a.Records.SetShapeRecorder(svc.Shapes)
	a.Tables.SetFieldIndexes(svc)
	tablehealth.Register(svc.Source())
	return nil
}

// startAdvisor finishes what a crash left (builds, drops, invalid indexes).
func (a *App) startAdvisor(ctx context.Context) {
	rctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := a.Advisor.Recover(rctx); err != nil {
		a.log.Warn("advisor: recover", "err", err)
	}
}
