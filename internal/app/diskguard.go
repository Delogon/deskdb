package app

import (
	"context"
	"log/slog"
	"path/filepath"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/diskguard"
)

// newDiskGuard builds the disk-full guard (M5-S08, internal/diskguard).
func (a *App) newDiskGuard(opts Options, log *slog.Logger) *diskguard.Guard {
	o := diskguard.Options{
		Cfg: opts.Cfg.DiskGuard, Profile: opts.Cfg.Profile, DataDir: opts.Cfg.DataDir,
		Alerts: a.Alerts, FS: opts.DiskFS, Log: log,
	}
	if opts.Cfg.Attachments.Backend == "local" {
		o.AttachmentDir = filepath.Join(opts.Cfg.DataDir, "attachments")
	}
	if opts.Pool != nil {
		// PostgreSQL tells the path of its data directory to a role that may
		// read it; where it is not visible to this process, it is not watched.
		o.PostgresDir = func(ctx context.Context) (string, error) {
			// M5-S12: empty when deskdb_app lacks pg_read_all_settings (a managed
			// database), instead of an error in PostgreSQL's log at every check.
			return db.DataDirectory(ctx, opts.Pool)
		}
	}
	o.BackupDir = func(ctx context.Context) (string, bool, error) {
		if a.Destinations == nil {
			return "", false, nil
		}
		cfg, err := a.Destinations.Config(ctx)
		if err != nil {
			return "", false, err
		}
		return cfg.LocalDir, cfg.Target == "local", nil
	}
	o.OnCheck = a.noteDisk
	return diskguard.New(o)
}
