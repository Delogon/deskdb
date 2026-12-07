package pitr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/diskguard"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
)

// KindBaseBackup is the job kind of a base backup.
const KindBaseBackup = "pitr.base_backup"

// WeeklySchedule is when the weekly base backup runs: Sundays at 03:10 UTC,
// before the weekly restore drill of the dump backups.
const WeeklySchedule = "10 3 * * 0"

// PhysicalTools runs pg_basebackup and pg_verifybackup; *pgtools.Tools is one.
type PhysicalTools interface {
	CheckPhysical(ctx context.Context) (*pgtools.PhysicalInfo, error)
	BaseBackup(ctx context.Context, o pgtools.BaseBackupOptions) error
	VerifyBackup(ctx context.Context, dir string) error
}

// BaseBackupOptions configure the base backup job.
type BaseBackupOptions struct {
	Pool  *pgxpool.Pool
	Queue *jobs.Queue
	Cfg   kernel.PITRConfig
	Tools PhysicalTools
	Setup func(ctx context.Context) (backup.PITRSetup, error)
	// WorkDir holds the backup while it is verified and shipped
	// (DESKDB_DATA_DIR/pitr).
	WorkDir   string
	FS        diskguard.FS
	Alerts    Notifier
	Metrics   *Metrics
	Retention *Retention
	Log       *slog.Logger
	Now       func() time.Time
}

// BaseBackups takes base backups.
type BaseBackups struct {
	o   BaseBackupOptions
	cat *Catalog
	job jobs.Kind[baseArgs]
}

type baseArgs struct {
	Trigger string `json:"trigger"`
}

// NewBaseBackups registers the job and its weekly schedule. Call it before
// the queue starts.
func NewBaseBackups(o BaseBackupOptions) (*BaseBackups, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.FS == nil {
		o.FS = diskguard.OS
	}
	b := &BaseBackups{o: o, cat: &Catalog{Pool: o.Pool}}
	if o.Queue == nil {
		return b, nil
	}
	b.job = jobs.Register(o.Queue, KindBaseBackup, jobs.KindOptions{
		MaxAttempts: 2, Timeout: 12 * time.Hour, Backoff: 10 * time.Minute, MaxConcurrent: 1,
		PausesHeavy: true, // pg_basebackup copies the whole cluster
	}, func(ctx context.Context, job jobs.Job[baseArgs]) error {
		err := b.Run(ctx, job.Args.Trigger)
		var skip skipped
		if errors.As(err, &skip) {
			return jobs.Skip(skip.reason)
		}
		if err != nil && job.Attempt >= job.MaxAttempts {
			return jobs.Permanent(err)
		}
		return err
	})
	if err := b.job.Every("pitr-base-weekly", WeeklySchedule, baseArgs{Trigger: TriggerWeekly}); err != nil {
		return nil, err
	}
	return b, nil
}

type skipped struct{ reason string }

func (s skipped) Error() string { return s.reason }

// Request queues a base backup unless one is queued or running already.
func (b *BaseBackups) Request(ctx context.Context, trigger string) error {
	if b.o.Queue == nil {
		return errors.New("pitr: no job queue")
	}
	return pgx.BeginFunc(ctx, b.o.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('deskdb.pitr_base_backup'))`); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM deskdb.jobs WHERE kind = $1 AND schedule IS NULL
			AND state IN ('queued', 'running', 'failed')`, KindBaseBackup).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		_, err := b.job.Enqueue(ctx, tx, baseArgs{Trigger: trigger})
		return err
	})
}

// manifest is the part of backup_manifest a chain needs.
type manifest struct {
	SystemIdentifier json.Number `json:"System-Identifier"`
	WALRanges        []struct {
		Timeline uint32 `json:"Timeline"`
		StartLSN string `json:"Start-LSN"`
		EndLSN   string `json:"End-LSN"`
	} `json:"WAL-Ranges"`
}

func readManifest(path string) (manifest, error) {
	var m manifest
	raw, err := os.ReadFile(path)
	if err != nil {
		return m, err
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil {
		return m, fmt.Errorf("pitr: read the backup manifest: %w", err)
	}
	if len(m.WALRanges) == 0 {
		return m, errors.New("pitr: the backup manifest names no WAL range")
	}
	return m, nil
}

// Run takes one base backup: space check, pg_basebackup, pg_verifybackup,
// encrypt and store every file on every target, record it, close the open
// gaps, run retention. Only one runs at a time.
func (b *BaseBackups) Run(ctx context.Context, trigger string) (err error) {
	if !b.o.Cfg.HasReplication() {
		return skipped{"no replication connection (DESKDB_REPLICATION_DATABASE_URL)"}
	}
	conn, err := b.o.Pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	var got bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtext('deskdb.pitr_base_backup_run'))`).Scan(&got); err != nil {
		return err
	}
	if !got {
		return skipped{"another base backup is running"}
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext('deskdb.pitr_base_backup_run'))`)
	}()

	sysid, err := SystemID(ctx, b.o.Pool)
	if err != nil {
		return err
	}
	rec, err := b.cat.StartBase(ctx, sysid, trigger)
	if err != nil {
		return err
	}
	b.cleanWork()
	err = b.take(ctx, sysid, &rec)
	if err != nil {
		if rec.Status == "running" {
			rec.Status = "failed"
		}
		rec.Reason = err.Error()
		b.o.Metrics.baseFailed()
		b.o.Log.Error("base backup failed", "trigger", trigger, "err", err)
		if rec.Status == "failed" && b.o.Alerts != nil {
			_ = b.o.Alerts.Raise(context.WithoutCancel(ctx), KeyBaseBackupFailed, alerts.SeverityCritical, map[string]any{
				"trigger": trigger, "started": rec.StartedAt.UTC().Format("2006-01-02 15:04 UTC"), "error": clip(err.Error(), 1000),
			})
		}
	}
	if eerr := b.cat.EndBase(context.WithoutCancel(ctx), rec); eerr != nil && err == nil {
		err = eerr
	}
	if rec.Status == "skipped" {
		return skipped{rec.Reason}
	}
	return err
}

// cleanWork removes what a killed run left: a partial pg_basebackup leaves
// files but no manifest, which pg_verifybackup refuses anyway.
func (b *BaseBackups) cleanWork() {
	entries, err := os.ReadDir(b.o.WorkDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".partial-") || strings.HasPrefix(e.Name(), "base-") {
			_ = os.RemoveAll(filepath.Join(b.o.WorkDir, e.Name()))
		}
	}
}

func (b *BaseBackups) take(ctx context.Context, sysid string, rec *BaseRecord) error {
	if _, err := b.o.Tools.CheckPhysical(ctx); err != nil {
		return err
	}
	setup, err := b.o.Setup(ctx)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(b.o.WorkDir, 0o700); err != nil {
		return fmt.Errorf("pitr: create %s: %w", b.o.WorkDir, err)
	}
	// Room for one compressed copy: about a fifth of the cluster, measured;
	// 0.3 of it and 1 GiB to spare.
	var clusterBytes int64
	if err := b.o.Pool.QueryRow(ctx, `SELECT coalesce(sum(pg_database_size(oid)), 0)::bigint FROM pg_database
		WHERE datallowconn AND has_database_privilege(oid, 'CONNECT')`).Scan(&clusterBytes); err != nil {
		return err
	}
	need := int64(float64(clusterBytes)*0.3) + 1<<30
	if u, err := b.o.FS.Usage(b.o.WorkDir); err == nil && u.Free < need {
		rec.Status = "skipped"
		return fmt.Errorf("not enough room in %s: a base backup needs about %s, %s is free", b.o.WorkDir,
			diskguard.HumanBytes(need), diskguard.HumanBytes(u.Free))
	}

	dir := filepath.Join(b.o.WorkDir, ".partial-"+rec.ID.String())
	if err := b.o.Tools.BaseBackup(ctx, pgtools.BaseBackupOptions{ReplicationURL: b.o.Cfg.ReplicationURL, Dir: dir, Label: rec.Label}); err != nil {
		_ = os.RemoveAll(dir)
		return err
	}
	end := b.o.Now().UTC()
	defer func() { _ = os.RemoveAll(dir) }()
	if err := b.o.Tools.VerifyBackup(ctx, dir); err != nil {
		rec.Verify, rec.VerifyError = "failed", clip(err.Error(), 2000)
		return fmt.Errorf("the base backup did not verify: %w", err)
	}
	rec.Verify = "ok"
	m, err := readManifest(filepath.Join(dir, FileManifest))
	if err != nil {
		return err
	}
	if id := m.SystemIdentifier.String(); id != "" && id != sysid {
		return fmt.Errorf("the base backup is of cluster %s, but the server is %s", id, sysid)
	}
	wr := m.WALRanges[0]
	startSeg, err := SegNoOfLSN(wr.StartLSN)
	if err != nil {
		return err
	}
	if wr.Timeline < 1 || wr.Timeline > math.MaxInt32 {
		return fmt.Errorf("pitr: the backup manifest names timeline %d", wr.Timeline)
	}
	tl := int32(wr.Timeline)
	rec.Timeline = &tl
	rec.StartSegment = SegmentName(wr.Timeline, startSeg)
	rec.FinishedAt = &end
	rec.RecoveryKeyID = setup.RecoveryKeyID
	rec.Prefix = BaseObjectPrefix(sysid, end, rec.StartSegment)

	var total int64
	enc := encoding{key: setup.Key}
	var failed []string
	for _, file := range BaseFiles {
		path := filepath.Join(dir, file)
		st, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("pitr: the base backup has no %s: %w", file, err)
		}
		total += st.Size()
		name := BaseObjectName(rec.Prefix, file, enc.encrypted())
		for _, t := range setup.Targets {
			if t.Err != nil || t.Target == nil {
				failed = append(failed, t.Label+": "+errText(t.Err))
				continue
			}
			rcpt, err := b.putFile(ctx, t, name, path, enc)
			if err != nil {
				failed = append(failed, t.Label+": "+file+": "+err.Error())
				continue
			}
			b.o.Metrics.shipped()
			id := rec.ID
			if err := b.cat.PutObject(ctx, ObjectRecord{
				TargetKey: t.Key, TargetLabel: t.Label, Name: name, SysID: sysid, BaseBackupID: &id, Size: rcpt.Size, SHA256: rcpt.SHA256,
			}); err != nil {
				return err
			}
		}
	}
	rec.SizeBytes = &total
	if len(failed) > 0 {
		return errors.New("storing the base backup failed: " + strings.Join(failed, "; "))
	}
	rec.Status = "done"
	rec.Reason = ""
	b.o.Log.Info("base backup verified and stored", "label", rec.Label, "start", rec.StartSegment, "bytes", total, "targets", len(setup.Targets))
	b.o.Metrics.setWindow(end, time.Time{})
	if b.o.Alerts != nil {
		_ = b.o.Alerts.Clear(ctx, KeyBaseBackupFailed)
	}
	if err := b.cat.EndBase(ctx, *rec); err != nil {
		return err
	}
	b.closeGaps(ctx, end)
	if b.o.Retention != nil {
		if err := b.o.Retention.Run(ctx); err != nil {
			b.o.Log.Warn("point-in-time recovery retention failed", "err", err)
		}
	}
	return nil
}

func (b *BaseBackups) putFile(ctx context.Context, t backup.PITRTarget, name, path string, enc encoding) (targets.Receipt, error) {
	f, err := os.Open(path)
	if err != nil {
		return targets.Receipt{}, err
	}
	defer func() { _ = f.Close() }()
	return putObject(ctx, t.Target, name, f, enc, nil)
}

// closeGaps ends the open gaps at the end of this base backup, and replaces
// the chain-broken alert by its final window before clearing it.
func (b *BaseBackups) closeGaps(ctx context.Context, end time.Time) {
	closed, err := b.cat.CloseGaps(ctx, end)
	if err != nil {
		b.o.Log.Warn("could not close the gaps", "err", err)
		return
	}
	if len(closed) == 0 || b.o.Alerts == nil {
		return
	}
	g := closed[len(closed)-1]
	_ = b.o.Alerts.Raise(ctx, KeyChainBroken, alerts.SeverityWarning, GapArgs(g))
	_ = b.o.Alerts.Clear(ctx, KeyChainBroken)
	b.o.Log.Info("a new chain started; the gap is closed", "from", g.From, "until", end)
}
