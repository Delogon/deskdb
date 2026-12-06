package pitr

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/diskguard"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Notifier raises, clears and announces alerts; *alerts.Store is one.
type Notifier interface {
	alerts.Raiser
	Notice(ctx context.Context, key string, args map[string]any) error
}

// ShipperOptions configure a Shipper.
type ShipperOptions struct {
	Pool    *pgxpool.Pool
	Cfg     kernel.PITRConfig
	Profile kernel.Profile
	// Setup says where objects go and with which key (backup.Scheduler).
	Setup func(ctx context.Context) (backup.PITRSetup, error)
	// Alerts may be nil.
	Alerts Notifier
	// Guard is the disk-full guard, read for PostgreSQL's volume; DiskCfg
	// gives the lines for the spool's own volume. FS reads the disk (tests).
	Guard   *diskguard.Guard
	DiskCfg kernel.DiskGuardConfig
	FS      diskguard.FS
	Metrics *Metrics
	Log     *slog.Logger
	Now     func() time.Time
	// Interval between passes. Default 5 s.
	Interval time.Duration
	// RequestBase asks for a base backup outside the schedule (the job).
	RequestBase func(ctx context.Context, trigger string) error
	// Retention runs retention and the local cap after shipping, at most
	// once an hour. Nil: never.
	Retention func(ctx context.Context) error
}

// Snapshot is what the shipper saw on its last pass.
type Snapshot struct {
	CheckedAt   time.Time
	SpoolBytes  int64
	SpoolFiles  int
	Cap         int64
	Lag         time.Duration
	Oldest      time.Time
	Paused      bool
	PauseReason string
	LastError   string
	FailingFor  time.Duration
	LastShipped time.Time
}

// Shipper empties the spool into the targets. Run it with Run.
type Shipper struct {
	o     ShipperOptions
	spool *Spool
	cat   *Catalog
	log   *slog.Logger
	wake  chan struct{}

	mu   sync.Mutex
	snap Snapshot

	zenc         *gzip.Writer
	sysid        string
	setup        *backup.PITRSetup
	setupAt      time.Time
	failingSince time.Time
	nextTry      time.Time
	backoff      time.Duration
	retentionAt  time.Time
}

// NewShipper creates a shipper for the configured spool.
func NewShipper(o ShipperOptions) *Shipper {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.Interval <= 0 {
		o.Interval = 5 * time.Second
	}
	if o.FS == nil {
		o.FS = diskguard.OS
	}
	return &Shipper{
		o: o, spool: &Spool{Dir: o.Cfg.Spool, Now: o.Now}, cat: &Catalog{Pool: o.Pool}, log: o.Log,
		wake: make(chan struct{}, 1),
	}
}

// Snapshot returns what the last pass saw.
func (s *Shipper) Snapshot() Snapshot {
	if s == nil {
		return Snapshot{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snap
}

// Wake makes the next pass start now.
func (s *Shipper) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run ships until ctx ends. It blocks.
func (s *Shipper) Run(ctx context.Context) {
	s.log.Info("shipping WAL from the spool", "spool", s.o.Cfg.Spool)
	for {
		if err := s.Pass(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("WAL shipping pass failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-time.After(s.o.Interval):
		}
	}
}

// Pass is one round: pressure, dropped segments, shipping, alerts. Tests call
// it directly.
func (s *Shipper) Pass(ctx context.Context) error {
	now := s.o.Now()
	l, err := s.spool.List()
	if err != nil {
		s.note(func(sn *Snapshot) { sn.LastError = err.Error() })
		return err
	}
	s.spool.CleanPartials(l)
	s.cleanRestoreStage(ctx)

	sysid, err := s.systemID(ctx)
	if err != nil {
		return err
	}
	paused, reason := s.pressure(ctx, l)
	if err := s.takeDropped(ctx, sysid); err != nil {
		s.log.Warn("could not record dropped WAL", "err", err)
	}

	var shipErr error
	if now.Before(s.nextTry) {
		shipErr = errors.New(s.Snapshot().LastError)
	} else {
		shipErr = s.shipAll(ctx, sysid, l)
		if shipErr != nil {
			s.o.Metrics.shipFailed()
			if s.failingSince.IsZero() {
				s.failingSince = now
			}
			s.backoff = min(max(s.backoff*2, 10*time.Second), 5*time.Minute)
			s.nextTry = now.Add(s.backoff)
			s.log.Warn("shipping WAL failed; it stays in the spool and is retried", "err", shipErr, "retry_in", s.backoff)
		} else {
			s.failingSince, s.backoff, s.nextTry = time.Time{}, 0, time.Time{}
		}
	}

	// What is left in the spool.
	after, err := s.spool.List()
	if err != nil {
		after = l
	}
	var oldest time.Time
	for _, f := range after.Files {
		if oldest.IsZero() || f.ModTime.Before(oldest) {
			oldest = f.ModTime
		}
	}
	var lag time.Duration
	if !oldest.IsZero() {
		lag = max(now.Sub(oldest), 0)
	}
	s.o.Metrics.setSpool(lag, after.Bytes)
	s.note(func(sn *Snapshot) {
		sn.CheckedAt, sn.SpoolBytes, sn.SpoolFiles, sn.Lag, sn.Oldest = now, after.Bytes, len(after.Files), lag, oldest
		sn.Paused, sn.PauseReason = paused, reason
		sn.LastError, sn.FailingFor = "", 0
		if shipErr != nil {
			sn.LastError = shipErr.Error()
			sn.FailingFor = now.Sub(s.failingSince)
		}
	})
	s.alertFailing(ctx, lag, shipErr, oldest)
	s.requestBaseIfNeeded(ctx, sysid, paused)
	if s.o.Retention != nil && now.Sub(s.retentionAt) > time.Hour && shipErr == nil {
		s.retentionAt = now
		if err := s.o.Retention(ctx); err != nil {
			s.log.Warn("point-in-time recovery retention failed", "err", err)
		}
	}
	return shipErr
}

func (s *Shipper) note(f func(*Snapshot)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.snap)
}

// systemID is the cluster's system identifier, which every object name
// carries so that two clusters never mix.
func (s *Shipper) systemID(ctx context.Context) (string, error) {
	if s.sysid != "" {
		return s.sysid, nil
	}
	id, err := SystemID(ctx, s.o.Pool)
	if err != nil {
		return "", err
	}
	s.sysid = id
	return id, nil
}

// SystemID reads pg_control_system(), which every role may call.
func SystemID(ctx context.Context, pool *pgxpool.Pool) (string, error) {
	var id string
	if err := pool.QueryRow(ctx, `SELECT system_identifier::text FROM pg_control_system()`).Scan(&id); err != nil {
		return "", fmt.Errorf("pitr: read the system identifier: %w", err)
	}
	return id, nil
}

// setupNow returns where objects go, read at most once a minute.
func (s *Shipper) setupNow(ctx context.Context) (backup.PITRSetup, error) {
	if s.setup != nil && s.o.Now().Sub(s.setupAt) < time.Minute {
		return *s.setup, nil
	}
	st, err := s.o.Setup(ctx)
	if err != nil {
		return backup.PITRSetup{}, err
	}
	s.setup, s.setupAt = &st, s.o.Now()
	return st, nil
}

// shipAll ships every finished file in order and stops at the first that
// fails: a later segment is no use without the earlier ones.
func (s *Shipper) shipAll(ctx context.Context, sysid string, l Listing) error {
	if len(l.Files) == 0 {
		return nil
	}
	setup, err := s.setupNow(ctx)
	if err != nil {
		return err
	}
	if s.zenc == nil {
		if s.zenc, err = newEncoder(); err != nil {
			return err
		}
	}
	for _, f := range l.Files {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.shipFile(ctx, sysid, setup, f); err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
	}
	return nil
}

// shipFile stores one WAL file on every target, records the copies and
// deletes the spool copy when every target has a verified one.
func (s *Shipper) shipFile(ctx context.Context, sysid string, setup backup.PITRSetup, f File) error {
	if f.Kind == KindSegment && f.Size != SegmentSize {
		return fmt.Errorf("the WAL file is %d bytes, not %d: DeskDB ships only 16 MiB segments (wal_segment_size)", f.Size, SegmentSize)
	}
	size, sum, data, err := fileSum(f.Path)
	if err != nil {
		return err
	}
	// A segment is stored without its zero tail; a restore pads it again.
	limit := int64(-1)
	if f.Kind == KindSegment {
		limit = data
	}
	rec, found, err := s.cat.Segment(ctx, sysid, f.Name)
	if err != nil {
		return err
	}
	if found && rec.ShippedAt != nil {
		if rec.PlainSHA256 == sum {
			// PostgreSQL archived it again after a crash: it is safe already.
			return s.spool.Remove(f)
		}
		return fmt.Errorf("a different file of this name was shipped before (checksum %s, now %s); it is kept in the spool", rec.PlainSHA256[:12], sum[:12])
	}
	segRec := SegmentRecord{SysID: sysid, Name: f.Name, Timeline: f.Timeline, ArchivedAt: f.ModTime.UTC(), PlainSize: size, PlainSHA256: sum}
	if f.Kind != KindHistory {
		n := f.SegNo
		segRec.SegNo = &n
	}
	copies, err := s.cat.SegmentCopies(ctx, sysid, f.Name)
	if err != nil {
		return err
	}
	enc := encoding{compress: true, key: setup.Key}
	name := WALObjectName(sysid, f.Name, f.ModTime, enc.encrypted())
	var failed []string
	for _, t := range setup.Targets {
		if _, ok := copies[t.Key]; ok {
			continue
		}
		if t.Err != nil || t.Target == nil {
			failed = append(failed, t.Label+": "+errText(t.Err))
			continue
		}
		rcpt, err := s.upload(ctx, t, name, f.Path, enc, sum, limit)
		if err != nil {
			failed = append(failed, t.Label+": "+err.Error())
			continue
		}
		s.o.Metrics.shipped()
		if err := s.cat.PutObject(ctx, ObjectRecord{
			TargetKey: t.Key, TargetLabel: t.Label, Name: name, SysID: sysid, SegmentName: f.Name, Size: rcpt.Size, SHA256: rcpt.SHA256,
		}); err != nil {
			return err
		}
	}
	if len(failed) > 0 {
		if err := s.cat.PutSegment(ctx, segRec); err != nil {
			return err
		}
		return errors.New(strings.Join(failed, "; "))
	}
	now := s.o.Now().UTC()
	segRec.ShippedAt = &now
	if err := s.cat.PutSegment(ctx, segRec); err != nil {
		return err
	}
	if f.Kind == KindSegment {
		s.o.Metrics.setLastShipped(f.ModTime)
		s.note(func(sn *Snapshot) {
			if f.ModTime.After(sn.LastShipped) {
				sn.LastShipped = f.ModTime
			}
		})
	}
	return s.spool.Remove(f)
}

func errText(err error) string {
	if err == nil {
		return "not available"
	}
	return err.Error()
}

// upload stores one file on one target. When the name exists already (a
// crash after the target's commit), the stored object is read back and
// accepted if its plain bytes are the file's.
func (s *Shipper) upload(ctx context.Context, t backup.PITRTarget, name, path string, enc encoding, sum string, limit int64) (targets.Receipt, error) {
	f, err := os.Open(path)
	if err != nil {
		return targets.Receipt{}, err
	}
	defer func() { _ = f.Close() }()
	var src io.Reader = f
	if limit >= 0 {
		src = io.LimitReader(f, limit)
	}
	rcpt, perr := putObject(ctx, t.Target, name, src, enc, s.zenc)
	if perr == nil {
		return rcpt, nil
	}
	if have, ok, err := existingCopy(ctx, t.Target, name, enc.key, sum); err == nil && ok {
		return have, nil
	}
	return targets.Receipt{}, perr
}

// pressure decides whether archiving pauses, writes or removes PAUSED and
// asks for a base backup when a pause ends.
func (s *Shipper) pressure(ctx context.Context, l Listing) (bool, string) {
	capBytes := s.o.Cfg.SpoolCap(s.o.Profile)
	in := PressureInput{SpoolBytes: l.Bytes, Paused: l.Paused}
	if u, err := s.o.FS.Usage(s.o.Cfg.Spool); err == nil {
		capBytes = EffectiveCap(capBytes, u.Total)
		in.SpoolLevel = diskguard.LinesFor(s.o.DiskCfg, u.Total).LevelOf(u.Free)
		if !s.o.DiskCfg.Enabled {
			in.SpoolLevel = diskguard.LevelOK
		}
	}
	in.Cap = capBytes
	if s.o.Guard != nil {
		for _, v := range s.o.Guard.Status().Volumes {
			for _, n := range v.Names {
				if n == "database" {
					in.DatabaseLevel = max(in.DatabaseLevel, v.Level)
				}
			}
		}
	}
	s.note(func(sn *Snapshot) { sn.Cap = capBytes })
	d := Decide(in)
	now := s.o.Now()
	switch {
	case d.Pause && !l.Paused:
		s.log.Warn("pausing WAL archiving: the chain of point-in-time recovery breaks until the next base backup", "reason", d.Reason)
		if err := s.spool.SetPaused(true, d.Reason); err != nil {
			s.log.Error("could not pause WAL archiving", "err", err)
			return false, ""
		}
		_ = s.cat.SetPaused(ctx, &now, d.Reason)
		return true, d.Reason
	case !d.Pause && l.Paused:
		s.log.Info("resuming WAL archiving; a base backup starts a new chain")
		if err := s.spool.SetPaused(false, ""); err != nil {
			s.log.Error("could not resume WAL archiving", "err", err)
			return true, "could not resume"
		}
		_ = s.cat.SetPaused(ctx, nil, "")
		if s.o.RequestBase != nil {
			if err := s.o.RequestBase(ctx, TriggerAfterGap); err != nil {
				s.log.Warn("could not start the base backup after the pause", "err", err)
			}
			_ = s.cat.SetRequested(ctx, now, TriggerAfterGap)
		}
		return false, ""
	case l.Paused:
		st, _ := s.cat.State(ctx)
		r := st.PauseReason
		if r == "" {
			r = "paused"
		}
		return true, r
	}
	return false, ""
}

// takeDropped records what the archive command dropped as a gap and raises
// the alert that names the window.
func (s *Shipper) takeDropped(ctx context.Context, sysid string) error {
	dropped, err := s.spool.TakeDropped()
	if err != nil {
		return err
	}
	if len(dropped) == 0 {
		return nil
	}
	s.o.Metrics.addDropped(len(dropped))
	var g Gap
	for _, d := range dropped {
		w, _ := ParseWALName(d.Name)
		from, _, err := s.cat.LastShippedBefore(ctx, sysid, w.Timeline, w.SegNo)
		if err != nil {
			return err
		}
		if from.IsZero() {
			from = d.At
		}
		if g, err = s.cat.AddDropped(ctx, sysid, d, from); err != nil {
			return err
		}
	}
	s.log.Warn("WAL segments were dropped: point-in-time recovery cannot reach a window", "first", g.FirstDropped, "last", g.LastDropped, "from", g.From)
	s.raiseGap(ctx, g)
	return nil
}

func (s *Shipper) raiseGap(ctx context.Context, g Gap) {
	if s.o.Alerts == nil {
		return
	}
	if err := s.o.Alerts.Raise(ctx, KeyChainBroken, alerts.SeverityWarning, GapArgs(g)); err != nil {
		s.log.Error("could not raise the chain-broken alert", "err", err)
	}
}

// GapArgs are the alert's values for a gap.
func GapArgs(g Gap) map[string]any {
	until := "the end of the next base backup"
	if g.Until != nil {
		until = g.Until.UTC().Format("2006-01-02 15:04:05 UTC")
	}
	return map[string]any{
		"reason": g.Reason, "count": g.Count, "first": g.FirstDropped, "last": g.LastDropped,
		"from": g.From.UTC().Format("2006-01-02 15:04:05 UTC"), "until": until,
	}
}

// alertFailing raises pitr.archive_failing when WAL has waited in the spool
// for 30 minutes, or shipping has failed for as long; it clears it when the
// spool is current again.
func (s *Shipper) alertFailing(ctx context.Context, lag time.Duration, shipErr error, oldest time.Time) {
	if s.o.Alerts == nil {
		return
	}
	const limit = 30 * time.Minute
	failingFor := time.Duration(0)
	if !s.failingSince.IsZero() {
		failingFor = s.o.Now().Sub(s.failingSince)
	}
	if lag > limit || failingFor > limit {
		detail := fmt.Sprintf("The oldest WAL file has waited in the spool for %s.", lag.Round(time.Minute))
		if shipErr != nil {
			detail += " Shipping fails: " + clip(shipErr.Error(), 500)
		}
		since := oldest
		if since.IsZero() {
			since = s.failingSince
		}
		if err := s.o.Alerts.Raise(ctx, KeyArchiveFailing, alerts.SeverityCritical, map[string]any{
			"detail": detail, "since": since.UTC().Format("2006-01-02 15:04 UTC"),
		}); err != nil {
			s.log.Error("could not raise the archive alert", "err", err)
		}
		return
	}
	if shipErr == nil && lag < limit/2 {
		_ = s.o.Alerts.Clear(ctx, KeyArchiveFailing)
	}
}

// Base backup triggers.
const (
	TriggerWeekly       = "weekly"
	TriggerFirst        = "first"
	TriggerAfterGap     = "after_gap"
	TriggerAfterRestore = "after_restore"
	TriggerLocalCap     = "local_cap"
	TriggerManual       = "manual"
	// TriggerNewTarget: a target holds no verified base backup of the
	// current timeline, such as one added since the last (a restore reads
	// one target, so its WAL alone is no use).
	TriggerNewTarget = "new_target"
	// TriggerKeyRotated: the recovery key changed since the newest base
	// backup, so that a restore after it needs the new kit only.
	TriggerKeyRotated = "key_rotated"
)

// requestBaseIfNeeded asks for a base backup when the current timeline has
// no verified one (the first start with archiving on, or after a restore),
// when a target lacks one, when the recovery key changed since the newest,
// or when a gap is open and archiving runs again. A request is repeated at
// most once an hour, so that a base backup that keeps failing does not run
// at every pass; its alert says why.
func (s *Shipper) requestBaseIfNeeded(ctx context.Context, sysid string, paused bool) {
	if s.o.RequestBase == nil || paused || !s.o.Cfg.HasReplication() {
		return
	}
	var tl int32
	if err := s.o.Pool.QueryRow(ctx, `SELECT timeline_id FROM pg_control_checkpoint()`).Scan(&tl); err != nil {
		return
	}
	bases, err := s.cat.VerifiedBases(ctx, sysid)
	if err != nil {
		return
	}
	var onTimeline []BaseRecord
	for _, b := range bases {
		if b.Timeline != nil && *b.Timeline == tl {
			onTimeline = append(onTimeline, b)
		}
	}
	trigger := ""
	switch {
	case len(bases) == 0:
		trigger = TriggerFirst
	case len(onTimeline) == 0:
		trigger = TriggerAfterRestore
	default:
		trigger = s.targetTrigger(ctx, sysid, onTimeline)
		if trigger == "" {
			if _, open, err := s.cat.OpenGap(ctx); err == nil && open {
				trigger = TriggerAfterGap
			}
		}
	}
	if trigger == "" {
		return
	}
	st, err := s.cat.State(ctx)
	if err != nil {
		return
	}
	now := s.o.Now()
	// A restore brings back the state of its moment, whose request may be
	// recent: only a request for the same reason holds a new one back.
	if st.RequestedAt != nil && st.RequestedReason == trigger && now.Sub(*st.RequestedAt) < time.Hour {
		return
	}
	if trigger == TriggerFirst && st.AnnouncedAt == nil && s.o.Alerts != nil {
		labels := []string{}
		if setup, err := s.setupNow(ctx); err == nil {
			for _, t := range setup.Targets {
				labels = append(labels, t.Label)
			}
		}
		if err := s.o.Alerts.Notice(ctx, KeyEnabled, map[string]any{"targets": strings.Join(labels, ", ")}); err == nil {
			_ = s.cat.SetAnnounced(ctx, now)
		}
	}
	if err := s.o.RequestBase(ctx, trigger); err != nil {
		s.log.Warn("could not start a base backup", "trigger", trigger, "err", err)
		return
	}
	_ = s.cat.SetRequested(ctx, now, trigger)
}

// targetTrigger says why the targets need a new base backup: the newest one
// of the timeline (bases, oldest first) is sealed with an older recovery key,
// or a target that works holds none of them. Empty: they need none.
func (s *Shipper) targetTrigger(ctx context.Context, sysid string, bases []BaseRecord) string {
	setup, err := s.setupNow(ctx)
	if err != nil {
		return ""
	}
	if newest := bases[len(bases)-1]; setup.RecoveryKeyID != "" && newest.RecoveryKeyID != setup.RecoveryKeyID {
		return TriggerKeyRotated
	}
	holders, err := s.cat.BaseHolders(ctx, sysid)
	if err != nil {
		return ""
	}
	for _, t := range setup.Targets {
		if t.Err != nil || t.Target == nil {
			continue // shipping fails and says so; a base backup would too
		}
		held := false
		for _, b := range bases {
			if holders[b.ID][t.Key] {
				held = true
				break
			}
		}
		if !held {
			return TriggerNewTarget
		}
	}
	return ""
}

// cleanRestoreStage removes the staging directory of a restore once the
// restored server runs on its own (no longer in recovery).
func (s *Shipper) cleanRestoreStage(ctx context.Context) {
	dir := filepath.Join(s.o.Cfg.Spool, RestoreDir)
	if _, err := os.Stat(dir); err != nil {
		return
	}
	var inRecovery bool
	if err := s.o.Pool.QueryRow(ctx, `SELECT pg_is_in_recovery()`).Scan(&inRecovery); err != nil || inRecovery {
		return
	}
	if _, err := os.Stat(filepath.Join(dir, readyFile)); err == nil {
		return // staged, not applied yet
	}
	if err := os.RemoveAll(dir); err != nil {
		s.log.Warn("could not remove the staging directory of the restore", "dir", dir, "err", err)
		return
	}
	s.log.Info("the restore is complete; removed its staging directory", "dir", dir)
}
