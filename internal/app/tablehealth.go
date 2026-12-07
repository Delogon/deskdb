package app

// M7-D01: table health. The service builds a snapshot per table from
// PostgreSQL's statistics, takes the daily sample, and serves the health
// views of a base and of the instance (docs/guide/table-health.md).

import (
	"context"
	"slices"

	"github.com/Delogon/deskdb/internal/tablehealth"
)

func (a *App) wireTableHealth(opts Options) error {
	tablehealth.DefineSettings(a.Settings, a.cfg.Profile)
	guard := a.DiskGuard
	svc, err := tablehealth.New(tablehealth.Options{
		Pool: opts.Pool, Tables: a.Tables, Authz: a.Authz, Settings: a.Settings,
		Heavy: a.Heavy, Queue: a.Jobs, Log: a.log.With("module", "tablehealth"),
		// The room the database volume has before the disk guard turns the
		// instance read-only: the same figure the heavy lane checks.
		DiskRoom: func(context.Context) (int64, bool) {
			if guard == nil {
				return 0, false
			}
			for _, v := range guard.Status().Volumes {
				if slices.Contains(v.Names, "database") && v.Total > 0 {
					return max(v.Free-v.CriticalBytes, 0), true
				}
			}
			return 0, false
		},
	})
	if err != nil {
		return err
	}
	a.TableHealth = svc
	if a.Snapshots != nil {
		// A snapshot restore writes no history rows for tables of this size.
		settings := a.Settings
		a.Snapshots.SetLargeRows(func(ctx context.Context) int64 {
			n, err := settings.Int(ctx, tablehealth.KeyLargeRows)
			if err != nil {
				return 0
			}
			return n
		})
	}
	return nil
}
