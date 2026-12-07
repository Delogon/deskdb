package app

// M5-S12: point-in-time recovery (docs/PITR.md, internal/pitr). The base
// backup job and retention always exist, so that the job kind is known and
// the panel can show the state; the shipper runs only when the WAL spool is
// configured (DESKDB_PITR_SPOOL).

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/pitr"
)

// wirePITR builds the shipper, the base backups and the admin endpoint.
// Call it after the backup scheduler and the disk guard exist.
func (a *App) wirePITR(opts Options, tools *pgtools.Tools, log *slog.Logger) error {
	cfg := opts.Cfg
	pitr.DefineSettings(a.Settings)
	m := pitr.NewMetrics(a.Metrics.Registry())
	ret := pitr.NewRetention(pitr.RetentionOptions{
		Pool: opts.Pool, Settings: a.Settings, Setup: a.Destinations.PITRSetup, Cfg: cfg.PITR, Profile: cfg.Profile,
		FS: opts.DiskFS, Log: log,
	})
	var err error
	a.PITRBase, err = pitr.NewBaseBackups(pitr.BaseBackupOptions{
		Pool: opts.Pool, Queue: a.Jobs, Cfg: cfg.PITR, Tools: tools, Setup: a.Destinations.PITRSetup,
		WorkDir: filepath.Join(cfg.DataDir, "pitr"), FS: opts.DiskFS, Alerts: a.Alerts, Metrics: m,
		Retention: ret, Log: log,
	})
	if err != nil {
		return err
	}
	ret.SetRequestBase(a.PITRBase.Request)
	if cfg.PITR.Enabled() {
		a.PITRShipper = pitr.NewShipper(pitr.ShipperOptions{
			Pool: opts.Pool, Cfg: cfg.PITR, Profile: cfg.Profile, Setup: a.Destinations.PITRSetup, Alerts: a.Alerts,
			Guard: a.DiskGuard, DiskCfg: cfg.DiskGuard, FS: opts.DiskFS, Metrics: m, Log: log,
			RequestBase: a.PITRBase.Request, Retention: ret.Run,
		})
	}
	// The all-in-one image sets PGDATA; its restore command differs.
	allInOne := os.Getenv("PGDATA") != ""
	a.PITRAdmin = admin.NewPITR(func(ctx context.Context) (pitr.Status, error) {
		return pitr.ReadStatus(ctx, pitr.StatusOptions{
			Pool: opts.Pool, Cfg: cfg.PITR, Profile: cfg.Profile, Settings: a.Settings,
			Setup: a.Destinations.PITRTargets, Shipper: a.PITRShipper, AllInOne: allInOne,
		})
	})
	return nil
}

// startPITR runs the shipper until ctx ends.
func (a *App) startPITR(ctx context.Context) {
	if a.PITRShipper == nil {
		return
	}
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		a.PITRShipper.Run(ctx)
	}()
}
