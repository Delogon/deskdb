package app

// M7 heavy lane (contracts section 5): one heavy job per instance at a time,
// with the disk guard checked before and while it runs, paused while a backup,
// snapshot or restore drill runs.

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/Delogon/deskdb/internal/diskguard"
	"github.com/Delogon/deskdb/internal/jobs"
)

// heavyPausingKinds are the job kinds during which heavy jobs wait: they read
// or copy the whole database, and a heavy job next to them makes both slow
// and the copy large.
var heavyPausingKinds = []string{
	"backups.run",
	"backups.verify_restore",
	"snapshots.take",
	"snapshots.restore",
	"snapshots.fork",
	"snapshots.daily",
}

func (a *App) wireHeavy(opts Options, log *slog.Logger) {
	guard := a.DiskGuard
	a.Heavy = jobs.NewRunner(opts.Pool, jobs.RunnerOptions{
		Log: log,
		Busy: func(ctx context.Context) (bool, error) {
			var busy bool
			err := opts.Pool.QueryRow(ctx, `
				SELECT EXISTS (SELECT 1 FROM deskdb.jobs WHERE state = 'running' AND kind = ANY($1))`,
				heavyPausingKinds).Scan(&busy)
			return busy, err
		},
		Disk: func(ctx context.Context, need int64) error {
			if guard == nil {
				return nil
			}
			if guard.ReadOnly() {
				return fmt.Errorf("%w: the instance is read-only because a disk is nearly full", jobs.ErrDiskGuard)
			}
			for _, v := range guard.Status().Volumes {
				if !slices.Contains(v.Names, "database") || v.Total == 0 {
					continue
				}
				if v.Free-v.CriticalBytes < need {
					return fmt.Errorf("%w: the job needs %s and the database volume has %s above its critical line",
						jobs.ErrDiskGuard, diskguard.HumanBytes(need), diskguard.HumanBytes(max(v.Free-v.CriticalBytes, 0)))
				}
			}
			return nil
		},
	})
}

// startHeavy marks heavy jobs left by a crash as failed and forgets finished
// ones after 30 days.
func (a *App) startHeavy(ctx context.Context) {
	if err := a.Heavy.Recover(ctx); err != nil {
		a.log.Warn("heavy lane: recover", "err", err)
	}
	if err := a.Heavy.Prune(ctx, 30*24*time.Hour); err != nil {
		a.log.Warn("heavy lane: prune", "err", err)
	}
}
