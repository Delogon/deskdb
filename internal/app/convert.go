package app

// M7-D15: converting a table between standard and time series
// (internal/timeseries/convert). The job runs in the heavy lane; the module
// words the refusal of writes while a table is blocked, sweeps conversions
// whose job is gone, and proposes the conversion in the table health view.

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/notifications"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/timeseries/convert"
)

// convertService is the type of App.Convert.
type convertService = convert.Service

func (a *App) wireConvert(opts Options) error {
	svc, err := convert.New(convert.Options{
		Pool: opts.Pool, Tables: a.Tables, Series: a.TimeSeries, Advisor: a.Advisor, Heavy: a.Heavy, Queue: a.Jobs,
		Settings: a.Settings, Profile: opts.Cfg.Profile, Log: a.log.With("module", "convert"),
		Safeguard: func(ctx context.Context, baseID uuid.UUID) error {
			// As many records as a whole table: a fresh safety snapshot,
			// unless one was taken in the last minute.
			return a.Snapshots.Safeguard(ctx, baseID, 1<<30)
		},
		FreeBytes: func(context.Context) int64 {
			if a.DiskGuard == nil {
				return -1
			}
			for _, v := range a.DiskGuard.Status().Volumes {
				if slices.Contains(v.Names, "database") && v.Total > 0 {
					return max(v.Free-v.CriticalBytes, 0)
				}
			}
			return -1
		},
		// The notification is sent as the system's, so it reaches the
		// person who started the job. Until a kind of its own exists it
		// uses the kind of an automation's "notify a user".
		Notify: func(ctx context.Context, tx pgx.Tx, n convert.Notice) error {
			_, err := a.Notifications.Notify(ctx, tx, notifications.Notification{
				Recipient: n.Recipient, Kind: notifications.KindAutomationNotify,
				Target: notifications.Target{WorkspaceID: n.WorkspaceID, TableID: n.TableID},
				Title:  n.Title, Excerpt: n.Excerpt,
			})
			return err
		},
	})
	if err != nil {
		return err
	}
	a.Convert = svc
	tablehealth.Register(svc.Source())
	return nil
}

// startConvert ends what a crash left behind: conversions whose job is gone,
// and blocks that no conversion holds.
func (a *App) startConvert(ctx context.Context) {
	go func() {
		sctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		if err := a.Convert.Sweep(sctx); err != nil && sctx.Err() == nil {
			a.log.Warn("convert: sweep at start", "err", err)
		}
	}()
}

func (a *App) registerConvert(s *httpx.Server) { a.Convert.Register(s) }
