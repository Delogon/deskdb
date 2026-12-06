package app

import (
	"context"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/auth"
)

// wireChanges connects change sets, undo and the safety snapshot (M6-A02): the
// records write path asks the snapshots module for a safety snapshot before a
// token's write, and an undo too large for its request runs as a job.
func (a *App) wireChanges(opts Options) error {
	a.Records.SetHistoryRetention(opts.Cfg.HistoryRetention)
	if err := a.Records.RegisterUndoJob(a.Jobs); err != nil {
		return err
	}
	a.Records.SetSafety(func(ctx context.Context, _ auth.Actor, baseID uuid.UUID, records int) error {
		return a.Snapshots.Safeguard(ctx, baseID, records)
	})
	return nil
}
