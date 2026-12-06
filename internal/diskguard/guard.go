// Package diskguard keeps a full disk from taking the instance down at the
// worst moment (M5-S08).
//
// A full WAL directory stops PostgreSQL with a PANIC; a full data volume
// takes the instance down. The guard works in three steps:
//
//   - A ballast file in the data directory (256 MB on the pi profile, 1 GB
//     otherwise, never more than 5% of the volume) is allocated for real at
//     start. Releasing it gives a stuck instance room to breathe.
//   - A watcher checks the data directory, the attachment directory and, when
//     the server can see it, the PostgreSQL data directory. Below the warning
//     line it raises an alert; below the critical line the instance goes
//     read-only: the HTTP middleware (httpx.WriteGate) answers writes with 503,
//     and background jobs that write pause. Backups to another volume go on.
//   - Read-only mode ends by itself when every volume is above the warning
//     line. The ballast is released only by an admin (the Disk section of the
//     admin panel or `deskdb ballast release`), and made again by the guard
//     when space is back above the warning line.
//
// Thresholds are in kernel.DiskGuardConfig. A Guard that is nil, or whose
// watcher never ran, is never read-only.
package diskguard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Options configure a Guard.
type Options struct {
	Cfg     kernel.DiskGuardConfig
	Profile kernel.Profile
	// DataDir holds the ballast and is watched.
	DataDir string
	// AttachmentDir is watched when set (local attachment backend).
	AttachmentDir string
	// PostgresDir reports the data directory of PostgreSQL. It may fail, or
	// return a directory this process cannot see (PostgreSQL in another
	// container): that volume is then not watched.
	PostgresDir func(ctx context.Context) (string, error)
	// BackupDir reports the directory a backup writes to when it is local,
	// and false for a remote target. Backups pause only when their
	// directory is on a volume below the critical line.
	BackupDir func(ctx context.Context) (dir string, local bool, err error)
	Alerts    alerts.Raiser
	// FS replaces the disk reading, for tests. Nil: the real one.
	FS  FS
	Log *slog.Logger
	// Interval is the time between checks while all is well. Default 30s.
	Interval time.Duration
	// Now replaces the clock, for tests.
	Now func() time.Time
}

// Guard watches the disks. Create it with New and run it with Run; the zero
// value is not usable, a nil *Guard is (it never refuses anything).
type Guard struct {
	o   Options
	fs  FS
	log *slog.Logger

	readOnly      atomic.Bool
	backupBlocked atomic.Bool

	mu     sync.Mutex // serialises checks and releases
	status Status
	failed map[string]bool // volumes whose reading failed, logged once
}

// VolumeStatus is one watched volume.
type VolumeStatus struct {
	// Names says what lives there: "data", "attachments", "database".
	Names []string `json:"names"`
	Path  string   `json:"path" doc:"One of the watched paths on this volume."`
	Free  int64    `json:"freeBytes"`
	Total int64    `json:"totalBytes"`
	Lines Lines    `json:"-"`
	Level Level    `json:"-"`
	// WarningBytes and CriticalBytes are the lines of this volume.
	WarningBytes  int64  `json:"warningBytes"`
	CriticalBytes int64  `json:"criticalBytes"`
	LevelName     string `json:"level" enum:"ok,warning,critical"`
}

// BallastStatus describes the ballast file.
type BallastStatus struct {
	Enabled bool `json:"enabled" doc:"False when the ballast is switched off or the volume is too small for one."`
	Exists  bool `json:"exists"`
	// Bytes is the size of the file; WantedBytes the size the guard makes.
	Bytes       int64  `json:"bytes"`
	WantedBytes int64  `json:"wantedBytes"`
	Path        string `json:"path"`
}

// Status is what the guard knows now.
type Status struct {
	Enabled bool `json:"enabled"`
	// Level is the worst level of any volume.
	Level     string         `json:"level" enum:"ok,warning,critical"`
	ReadOnly  bool           `json:"readOnly"`
	Since     time.Time      `json:"since,omitzero" doc:"When the instance last changed its level."`
	CheckedAt time.Time      `json:"checkedAt,omitzero"`
	Volumes   []VolumeStatus `json:"volumes"`
	Ballast   BallastStatus  `json:"ballast"`
	worst     Level
}

// New creates a guard. It does nothing until Check or Run.
func New(o Options) *Guard {
	if o.Interval <= 0 {
		o.Interval = 30 * time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	g := &Guard{o: o, fs: o.FS, log: o.Log, failed: map[string]bool{}}
	if g.fs == nil {
		g.fs = OS
	}
	if g.log == nil {
		g.log = slog.New(slog.DiscardHandler)
	}
	g.status = Status{Enabled: o.Cfg.Enabled, Level: LevelOK.String(), Volumes: []VolumeStatus{}}
	return g
}

// ReadOnly reports whether the instance refuses writes. Safe on nil.
func (g *Guard) ReadOnly() bool { return g != nil && g.readOnly.Load() }

// Status returns the result of the last check.
func (g *Guard) Status() Status {
	if g == nil {
		return Status{Level: LevelOK.String(), Volumes: []VolumeStatus{}}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	s := g.status
	s.Volumes = slices.Clone(s.Volumes)
	return s
}

// PausesJob says whether a background job of this kind waits while the
// instance is read-only. Jobs that only send a message out, or that shrink
// data, keep running; every other kind (including kinds added later) pauses.
// Backups pause only when their local directory is the full volume.
func (g *Guard) PausesJob(kind string) bool {
	if !g.ReadOnly() {
		return false
	}
	if kind == "backups.run" || kind == "backups.tick" {
		return g.backupBlocked.Load()
	}
	return !keepRunning[kind]
}

// keepRunning are the kinds that go on in read-only mode: they tell the
// admins, shrink what is stored, or are the scheduling of those.
var keepRunning = map[string]bool{
	"mail.send":             true, // the alert mails reach the admins
	"alerts.deliver":        true,
	"scorecard.tick":        true,
	"audit.prune":           true,
	"history.prune":         true,
	"automations.prune":     true,
	"webhooks.sweep":        true,
	"invitations.cleanup":   true,
	"notifications.cleanup": true,
}

// KeptKinds lists the job kinds that keep running in read-only mode, for
// tests and docs.
func KeptKinds() []string {
	out := make([]string, 0, len(keepRunning))
	for k := range keepRunning {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Run checks at start and then every interval until ctx ends. It blocks.
func (g *Guard) Run(ctx context.Context) {
	if g == nil || !g.o.Cfg.Enabled {
		return
	}
	for {
		g.Check(ctx)
		wait := g.o.Interval
		if g.Status().worst != LevelOK {
			wait = min(wait, 10*time.Second)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

type watched struct {
	name, path string
}

func (g *Guard) paths(ctx context.Context) []watched {
	w := []watched{{"data", g.o.DataDir}}
	if g.o.AttachmentDir != "" {
		w = append(w, watched{"attachments", g.o.AttachmentDir})
	}
	if g.o.PostgresDir != nil {
		dir, err := g.o.PostgresDir(ctx)
		if err == nil && dir != "" {
			if info, serr := os.Stat(dir); serr == nil && info.IsDir() {
				w = append(w, watched{"database", dir})
			}
		}
	}
	return w
}

// Check reads every volume once, updates the read-only mode, the alerts and
// the ballast, and returns the new status. The watcher calls it; so can tests
// and the release action.
func (g *Guard) Check(ctx context.Context) Status { return g.check(ctx, true) }

// CheckDisks is Check without making the ballast file: the server calls it
// before it listens, so that a start on a full disk is read-only from the
// first request, while writing the ballast (up to 1 GiB where the filesystem
// cannot preallocate) is left to Run.
func (g *Guard) CheckDisks(ctx context.Context) Status { return g.check(ctx, false) }

func (g *Guard) check(ctx context.Context, ballast bool) Status {
	if g == nil {
		return Status{}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.o.Cfg.Enabled {
		return g.status
	}
	now := g.o.Now()

	var vols []VolumeStatus
	byID := map[string]int{}
	worst := LevelOK
	for _, w := range g.paths(ctx) {
		u, err := g.fs.Usage(w.path)
		if err != nil {
			if !g.failed[w.path] {
				g.failed[w.path] = true
				g.log.Warn("the free space of a watched directory cannot be read; it is not watched", "dir", w.name, "path", w.path, "err", err)
			}
			continue
		}
		delete(g.failed, w.path)
		if u.ID != "" {
			if i, ok := byID[u.ID]; ok {
				vols[i].Names = append(vols[i].Names, w.name)
				continue
			}
			byID[u.ID] = len(vols)
		}
		lines := LinesFor(g.o.Cfg, u.Total)
		lvl := lines.LevelOf(u.Free)
		worst = max(worst, lvl)
		vols = append(vols, VolumeStatus{
			Names: []string{w.name}, Path: w.path, Free: u.Free, Total: u.Total, Lines: lines, Level: lvl,
			WarningBytes: lines.Warning, CriticalBytes: lines.Critical, LevelName: lvl.String(),
		})
	}

	was := g.readOnly.Load()
	switch worst {
	case LevelCritical:
		g.readOnly.Store(true)
	case LevelOK:
		g.readOnly.Store(false)
	}
	// Between the lines the mode stays as it was: it ends only above the
	// warning line.
	ro := g.readOnly.Load()
	if ro != was {
		if ro {
			g.log.Error("the disk is almost full: the instance is read-only", "volumes", describe(vols, false))
		} else {
			g.log.Info("disk space is back above the warning line: the instance accepts changes again")
		}
	}
	if worst != g.status.worst || ro != g.status.ReadOnly || g.status.Since.IsZero() {
		g.status.Since = now
	}

	g.backupBlocked.Store(g.backupVolumeFull(ctx))
	g.alert(ctx, worst, ro, vols)
	g.status.Volumes = vols
	g.status.worst = worst
	g.status.Level = worst.String()
	g.status.ReadOnly = ro
	g.status.CheckedAt = now
	if ballast {
		g.updateBallast(&g.status, vols, worst, ro)
	}
	return g.status
}

// backupVolumeFull is true when backups go to a local directory on a volume
// below the critical line.
func (g *Guard) backupVolumeFull(ctx context.Context) bool {
	if g.o.BackupDir == nil {
		return false
	}
	dir, local, err := g.o.BackupDir(ctx)
	if err != nil || !local || dir == "" {
		return false
	}
	// The directory may not exist yet: judge its nearest existing parent.
	for dir != "" {
		if _, err := os.Stat(dir); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
	u, err := g.fs.Usage(dir)
	if err != nil {
		return false
	}
	return LinesFor(g.o.Cfg, u.Total).LevelOf(u.Free) == LevelCritical
}

func (g *Guard) alert(ctx context.Context, worst Level, readOnly bool, vols []VolumeStatus) {
	if g.o.Alerts == nil {
		return
	}
	switch {
	case readOnly:
		g.raise(ctx, KeyCritical, alerts.SeverityCritical, vols)
		g.clear(ctx, KeyWarning)
	case worst == LevelWarning:
		g.raise(ctx, KeyWarning, alerts.SeverityWarning, vols)
		g.clear(ctx, KeyCritical)
	default:
		g.clear(ctx, KeyWarning)
		g.clear(ctx, KeyCritical)
	}
}

func (g *Guard) raise(ctx context.Context, key string, sev alerts.Severity, vols []VolumeStatus) {
	args := map[string]any{"volumes": describe(vols, false), "volumes_de": describe(vols, true)}
	if err := g.o.Alerts.Raise(ctx, key, sev, args); err != nil && ctx.Err() == nil {
		g.log.Warn("could not raise the disk alert", "key", key, "err", err)
	}
}

func (g *Guard) clear(ctx context.Context, key string) {
	if err := g.o.Alerts.Clear(ctx, key); err != nil && ctx.Err() == nil {
		g.log.Warn("could not clear the disk alert", "key", key, "err", err)
	}
}

// describe lists the volumes below a line, one per line. The numbers in it
// change with every check, so a repeated alert is updated, not duplicated.
func describe(vols []VolumeStatus, de bool) string {
	var lines []string
	for _, v := range vols {
		if v.Level == LevelOK {
			continue
		}
		names := make([]string, len(v.Names))
		for i, n := range v.Names {
			names[i] = volumeName(n, de)
		}
		of := "of"
		if de {
			of = "von"
		}
		free := "free"
		if de {
			free = "frei"
		}
		lines = append(lines, fmt.Sprintf("%s (%s): %s %s, %s %s", strings.Join(names, ", "), v.Path, HumanBytes(v.Free), free, of, HumanBytes(v.Total)))
	}
	return strings.Join(lines, "\n")
}

func volumeName(n string, de bool) string {
	if !de {
		return n
	}
	switch n {
	case "data":
		return "Daten"
	case "attachments":
		return "Anhänge"
	case "database":
		return "Datenbank"
	}
	return n
}

// HumanBytes writes a size with a binary unit, such as 1.5 GB.
func HumanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	f, exp := float64(n), 0
	for f >= unit && exp < 4 {
		f /= unit
		exp++
	}
	return fmt.Sprintf("%.1f %s", f, []string{"B", "KB", "MB", "GB", "TB"}[exp])
}

// updateBallast makes the ballast when there is room and reports on it.
// The caller holds g.mu.
func (g *Guard) updateBallast(s *Status, vols []VolumeStatus, worst Level, ro bool) {
	path := BallastPath(g.o.DataDir)
	b := BallastStatus{Path: path}
	var data *VolumeStatus
	for i := range vols {
		if slices.Contains(vols[i].Names, "data") {
			data = &vols[i]
		}
	}
	info, err := statBallast(path)
	if err != nil {
		g.log.Warn("cannot read the ballast file", "path", path, "err", err)
	}
	b.Exists, b.Bytes = info.Exists, info.Size
	if data != nil {
		b.WantedBytes = BallastSize(g.o.Cfg, g.o.Profile, data.Total)
		b.Enabled = b.WantedBytes > 0
	}
	s.Ballast = b
	if data == nil || !b.Enabled || b.Exists || ro || worst != LevelOK {
		return
	}
	// Make it only when the volume stays above the warning line with it.
	if data.Free-b.WantedBytes < data.Lines.Warning {
		return
	}
	if err := os.MkdirAll(g.o.DataDir, 0o700); err != nil {
		g.log.Warn("cannot make the data directory for the ballast", "path", g.o.DataDir, "err", err)
		return
	}
	if err := createBallast(path, b.WantedBytes); err != nil {
		g.log.Warn("could not make the ballast file", "path", path, "err", err)
		return
	}
	g.log.Info("ballast file made", "path", path, "bytes", b.WantedBytes)
	s.Ballast.Exists, s.Ballast.Bytes = true, b.WantedBytes
	if u, err := g.fs.Usage(data.Path); err == nil { // the free space the ballast took
		data.Free = u.Free
		s.Volumes = vols
	}
}

// ReleaseResult is what releasing the ballast did.
type ReleaseResult struct {
	// Released is false when there was no ballast.
	Released   bool  `json:"released"`
	FreedBytes int64 `json:"freedBytes"`
}

// ErrDisabled is returned when the guard is switched off.
var ErrDisabled = errors.New("the disk guard is switched off")

// ReleaseBallast deletes the ballast file, which gives its space back at
// once, and checks the disks again. The guard makes the ballast again when
// free space is above the warning line. Call it for an explicit admin action
// only.
func (g *Guard) ReleaseBallast(ctx context.Context) (ReleaseResult, Status, error) {
	if g == nil || !g.o.Cfg.Enabled {
		return ReleaseResult{}, Status{}, ErrDisabled
	}
	path := BallastPath(g.o.DataDir)
	g.mu.Lock()
	info, err := statBallast(path)
	var res ReleaseResult
	if err == nil && info.Exists {
		if err = os.Remove(path); err == nil {
			res = ReleaseResult{Released: true, FreedBytes: info.Size}
			g.log.Warn("the ballast file was released", "path", path, "bytes", info.Size)
		}
	}
	g.mu.Unlock()
	if err != nil {
		return res, Status{}, fmt.Errorf("diskguard: release the ballast: %w", err)
	}
	return res, g.Check(ctx), nil
}

// RecoverySteps are what an admin does after the disk filled up, in order.
// The admin panel shows them in the viewer's language; the command line
// prints these.
var RecoverySteps = []string{
	"Find what takes the room: the Storage section of the admin panel lists the largest workspaces and bases; `du -xh --max-depth=2 <data directory>` shows the files.",
	"Delete old local backups after copying them elsewhere, empty the trash of large bases, or remove files that are not DeskDB's.",
	"If the volume can be grown (cloud disk, LVM), grow it.",
	"Check that the ballast is not needed again: the guard makes it again by itself once free space is above the warning line.",
	"Read-only mode ends by itself, within about 30 seconds, once free space is above the warning line. Nothing needs restarting.",
}
