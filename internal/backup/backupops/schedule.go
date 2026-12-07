package backupops

// Scheduled backups (#83, docs/BACKUP.md): the job that performs a run,
// retention, alerts and what the admin panel needs. The archive itself is the
// engine's and where it goes is destinations'; this file decides when and for
// how long.

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/settings"
)

const (
	kindRun  = "backups.run"
	kindTick = "backups.tick"
	// MaxAttempts is how often a run is tried before admins are told.
	MaxAttempts = 3
	// archivePrefix starts the name of every archive this feature writes.
	archivePrefix = "deskdb-backup-"
)

// Recorder is told how runs end; internal/metrics implements it.
type Recorder interface {
	RecordBackupSuccess(at time.Time, sizeBytes int64)
	RecordBackupFailure()
}

// SchedulerOptions are what NewScheduler needs.
type SchedulerOptions struct {
	Pool   *pgxpool.Pool
	Engine *backup.Engine
	Queue  *jobs.Queue
	// Settings holds the backup settings (destinations.DefineSettings).
	Settings *settings.Store
	// Destinations says where archives go and with which key.
	Destinations *destinations.Store
	// Alerts raises "backup.failed" and pings the heartbeat URL (M5-S05).
	// Nil: failures are logged and counted only.
	Alerts  alerts.Sink
	Metrics Recorder
	Log     *slog.Logger
	// Check reads archives back after every backup and runs the weekly
	// restore drill (M5-S06). Nil: no verification.
	Check *backup.Checker
	// Now is the clock; zero means time.Now.
	Now func() time.Time
}

// Scheduler runs backups on a schedule and on demand.
type Scheduler struct {
	o       SchedulerOptions
	dest    *destinations.Store
	run     jobs.Kind[runArgs]
	tick    jobs.Kind[struct{}]
	drill   jobs.Kind[struct{}] // M5-S06
	signing [32]byte
	log     *slog.Logger
}

type runArgs struct {
	RunID uuid.UUID `json:"runId"`
}

// NewScheduler registers the job kinds and the one-minute tick that starts scheduled runs. Call it before the
// queue starts.
func NewScheduler(o SchedulerOptions) (*Scheduler, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	s := &Scheduler{o: o, dest: o.Destinations, log: o.Log}
	if _, err := rand.Read(s.signing[:]); err != nil {
		return nil, fmt.Errorf("backup: random: %w", err)
	}
	s.run = jobs.Register(o.Queue, kindRun, jobs.KindOptions{
		MaxAttempts: MaxAttempts, Timeout: 12 * time.Hour, Backoff: 2 * time.Minute, MaxBackoff: 10 * time.Minute,
		MaxConcurrent: 1, PausesHeavy: true, ReadOnly: jobs.ReadOnlyBackup,
	}, s.runJob)
	s.tick = jobs.Register(o.Queue, kindTick, jobs.KindOptions{MaxAttempts: 1, Timeout: time.Minute, Priority: 10, ReadOnly: jobs.ReadOnlyBackup},
		func(ctx context.Context, _ jobs.Job[struct{}]) error { return s.Tick(ctx) })
	if err := s.tick.Every("backups-tick", "@every 1m", struct{}{}); err != nil {
		return nil, err
	}
	if o.Check != nil { // M5-S06
		if err := s.registerVerify(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Destinations is where archives go.
func (s *Scheduler) Destinations() *destinations.Store { return s.dest }

// archiveName names an archive: time and run keep it unique and sortable.
func archiveName(at time.Time, id uuid.UUID, encrypted bool) string {
	name := archivePrefix + at.UTC().Format("20060102T150405Z") + "-" + id.String()[:8] + ".tar.gz"
	if encrypted {
		name += ".enc"
	}
	return name
}
