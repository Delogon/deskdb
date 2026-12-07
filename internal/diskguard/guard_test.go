package diskguard

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/kernel"
)

const (
	mb = int64(1 << 20)
	gb = int64(1 << 30)
)

// fakeFS answers from a table of directories to volumes.
type fakeFS struct {
	mu   sync.Mutex
	free map[string]int64 // by volume id
	size map[string]int64
	of   map[string]string // path -> volume id
}

func newFakeFS() *fakeFS {
	return &fakeFS{free: map[string]int64{}, size: map[string]int64{}, of: map[string]string{}}
}

func (f *fakeFS) volume(id string, total, free int64, paths ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.size[id], f.free[id] = total, free
	for _, p := range paths {
		f.of[p] = id
	}
}

func (f *fakeFS) setFree(id string, free int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.free[id] = free
}

func (f *fakeFS) Usage(path string) (Usage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id, ok := f.of[path]
	if !ok {
		return Usage{}, errors.New("unknown path")
	}
	return Usage{Free: f.free[id], Total: f.size[id], ID: id}, nil
}

type fakeAlerts struct {
	mu   sync.Mutex
	open map[string]alerts.Severity
}

func (a *fakeAlerts) Raise(_ context.Context, key string, sev alerts.Severity, _ map[string]any) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.open == nil {
		a.open = map[string]alerts.Severity{}
	}
	a.open[key] = sev
	return nil
}

func (a *fakeAlerts) Clear(_ context.Context, key string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.open, key)
	return nil
}

func (a *fakeAlerts) keys() map[string]alerts.Severity {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := map[string]alerts.Severity{}
	for k, v := range a.open {
		out[k] = v
	}
	return out
}

func TestLinesTakeTheSmallerOfPercentAndBytes(t *testing.T) {
	cfg := kernel.DefaultDiskGuard()
	for _, c := range []struct {
		name             string
		total            int64
		warning, critial int64
	}{
		// 2 TB: the byte figures win.
		{"large disk", 2048 * gb, 2 * gb, 500 * mb},
		// 10 GB: 10% is 1 GB, below 2 GB; 5% is 512 MB, above 500 MB.
		{"mid disk", 10 * gb, gb, 500 * mb},
		// 4 GB: the percentages win for both.
		{"small disk", 4 * gb, 4 * gb / 10, 4 * gb / 20},
	} {
		l := LinesFor(cfg, c.total)
		if l.Warning != c.warning || l.Critical != c.critial {
			t.Errorf("%s: lines %+v, want warning %d critical %d", c.name, l, c.warning, c.critial)
		}
	}
	l := LinesFor(cfg, 100*gb)
	for free, want := range map[int64]Level{
		3 * gb: LevelOK, 2 * gb: LevelOK, 2*gb - 1: LevelWarning, 500 * mb: LevelWarning, 500*mb - 1: LevelCritical, 0: LevelCritical,
	} {
		if got := l.LevelOf(free); got != want {
			t.Errorf("free %d: level %v, want %v", free, got, want)
		}
	}
}

func TestBallastSizeFollowsTheProfileAndNeverExceedsFivePercent(t *testing.T) {
	cfg := kernel.DefaultDiskGuard()
	for _, c := range []struct {
		profile kernel.Profile
		total   int64
		want    int64
	}{
		{kernel.ProfilePi, 100 * gb, 256 * mb},
		{kernel.ProfileStandard, 100 * gb, gb},
		{kernel.ProfileMini, 100 * gb, gb},
		{kernel.ProfileStandard, 10 * gb, 10 * gb / 20},
		{kernel.ProfilePi, 2 * gb, 2 * gb / 20},
	} {
		if got := BallastSize(cfg, c.profile, c.total); got != c.want {
			t.Errorf("%s on %d: ballast %d, want %d", c.profile, c.total, got, c.want)
		}
	}
	cfg.BallastBytes, cfg.BallastSet = 0, true
	if got := BallastSize(cfg, kernel.ProfileStandard, 100*gb); got != 0 {
		t.Errorf("ballast switched off: %d", got)
	}
}

type rig struct {
	t      *testing.T
	fs     *fakeFS
	alerts *fakeAlerts
	g      *Guard
	dir    string
}

// newRig has a 100 GB volume "d" with 50 GB free, holding the data and
// attachment directories, and a 1 MiB ballast.
func newRig(t *testing.T, mutate func(*Options)) *rig {
	t.Helper()
	dir := t.TempDir()
	fs := newFakeFS()
	fs.volume("d", 100*gb, 50*gb, dir, filepath.Join(dir, "attachments"))
	al := &fakeAlerts{}
	cfg := kernel.DefaultDiskGuard()
	cfg.BallastBytes, cfg.BallastSet = mb, true
	o := Options{Cfg: cfg, Profile: kernel.ProfileStandard, DataDir: dir, AttachmentDir: filepath.Join(dir, "attachments"), Alerts: al, FS: fs}
	if mutate != nil {
		mutate(&o)
	}
	return &rig{t: t, fs: fs, alerts: al, g: New(o), dir: dir}
}

func (r *rig) check() Status { return r.g.Check(context.Background()) }

func TestTheInstanceGoesReadOnlyBelowCriticalAndBackAboveWarning(t *testing.T) {
	r := newRig(t, nil)
	if st := r.check(); st.ReadOnly || st.Level != "ok" || len(r.alerts.keys()) != 0 {
		t.Fatalf("a roomy disk: %+v, alerts %v", st, r.alerts.keys())
	}
	if len(r.g.Status().Volumes) != 1 || len(r.g.Status().Volumes[0].Names) != 2 {
		t.Fatalf("data and attachments on one volume are judged once: %+v", r.g.Status().Volumes)
	}

	// Below the warning line: an alert, still writable.
	r.fs.setFree("d", 3*gb/2)
	if st := r.check(); st.ReadOnly || st.Level != "warning" || r.alerts.keys()[KeyWarning] != alerts.SeverityWarning {
		t.Fatalf("warning: %+v, alerts %v", st, r.alerts.keys())
	}
	if r.g.ReadOnly() {
		t.Fatal("read-only at the warning line")
	}

	// Below the critical line: read-only, a critical alert instead of the warning.
	r.fs.setFree("d", 400*mb)
	if st := r.check(); !st.ReadOnly || st.Level != "critical" {
		t.Fatalf("critical: %+v", st)
	}
	if k := r.alerts.keys(); len(k) != 1 || k[KeyCritical] != alerts.SeverityCritical {
		t.Fatalf("alerts %v, want only the critical one", k)
	}

	// Back between the lines: still read-only (it ends above the warning line).
	r.fs.setFree("d", gb)
	if st := r.check(); !st.ReadOnly {
		t.Fatalf("between the lines the mode stays: %+v", st)
	}
	if k := r.alerts.keys(); len(k) != 1 || k[KeyCritical] == "" {
		t.Fatalf("alerts %v: the critical alert stays while read-only", k)
	}

	// Above the warning line: writable, alerts cleared.
	r.fs.setFree("d", 3*gb)
	if st := r.check(); st.ReadOnly || st.Level != "ok" || r.g.ReadOnly() {
		t.Fatalf("recovered: %+v", st)
	}
	if k := r.alerts.keys(); len(k) != 0 {
		t.Fatalf("alerts %v, want none", k)
	}
}

func TestEveryWatchedVolumeCounts(t *testing.T) {
	db := t.TempDir() // stands for a visible PostgreSQL data directory
	r := newRig(t, func(o *Options) {
		o.PostgresDir = func(context.Context) (string, error) { return db, nil }
	})
	r.fs.volume("pg", 20*gb, 10*gb, db)
	if st := r.check(); st.ReadOnly || len(st.Volumes) != 2 {
		t.Fatalf("two volumes: %+v", st)
	}
	r.fs.setFree("pg", 100*mb) // the database volume is nearly full, the data volume is not
	st := r.check()
	if !st.ReadOnly || st.Volumes[1].LevelName != "critical" || st.Volumes[0].LevelName != "ok" {
		t.Fatalf("the database volume alone puts the instance read-only: %+v", st)
	}
}

func TestAnInvisibleDatabaseVolumeIsNotWatched(t *testing.T) {
	r := newRig(t, func(o *Options) {
		o.PostgresDir = func(context.Context) (string, error) { return "/nonexistent/pgdata", nil }
	})
	if st := r.check(); len(st.Volumes) != 1 {
		t.Fatalf("volumes %+v", st.Volumes)
	}
	r2 := newRig(t, func(o *Options) {
		o.PostgresDir = func(context.Context) (string, error) { return "", errors.New("permission denied") }
	})
	if st := r2.check(); len(st.Volumes) != 1 {
		t.Fatalf("volumes %+v", st.Volumes)
	}
}

func TestTheBallastIsMadeWhenThereIsRoomAndNotSparse(t *testing.T) {
	r := newRig(t, nil)
	st := r.check()
	path := BallastPath(r.dir)
	info, err := os.Stat(path)
	if err != nil || info.Size() != mb || !st.Ballast.Exists || st.Ballast.Bytes != mb {
		t.Fatalf("ballast: %v, size %v, status %+v", err, info, st.Ballast)
	}
	if a := allocated(info); a >= 0 && a < mb {
		t.Fatalf("the ballast is sparse: %d bytes allocated for %d", a, mb)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")); len(left) > 0 {
		t.Fatalf("temporary files were left behind: %v", left)
	}
}

func TestTheBallastIsNotMadeWhereItWouldCauseAWarning(t *testing.T) {
	r := newRig(t, nil)
	// 100 GB volume: warning line 2 GB. With 2 GB + 100 KB free the ballast
	// (1 MiB) would put it below the line.
	r.fs.setFree("d", 2*gb+100*1024)
	st := r.check()
	if st.Ballast.Exists || st.Level != "ok" {
		t.Fatalf("status %+v", st)
	}
	r.fs.setFree("d", 2*gb+2*mb)
	if st := r.check(); !st.Ballast.Exists {
		t.Fatalf("with room it is made: %+v", st.Ballast)
	}
}

func TestTheBallastIsNotMadeInReadOnlyMode(t *testing.T) {
	r := newRig(t, nil)
	r.fs.setFree("d", 100*mb)
	if st := r.check(); st.Ballast.Exists || !st.ReadOnly {
		t.Fatalf("status %+v", st)
	}
}

func TestReleasingTheBallastGivesRoomAndItComesBackWhenSpaceDoes(t *testing.T) {
	r := newRig(t, nil)
	r.check()
	r.fs.setFree("d", 100*mb)
	if !r.check().ReadOnly {
		t.Fatal("not read-only")
	}
	res, st, err := r.g.ReleaseBallast(context.Background())
	if err != nil || !res.Released || res.FreedBytes != mb || st.Ballast.Exists {
		t.Fatalf("release: %+v %+v %v", res, st, err)
	}
	if _, err := os.Stat(BallastPath(r.dir)); !os.IsNotExist(err) {
		t.Fatalf("the file is still there: %v", err)
	}
	// Releasing does not end read-only mode by itself.
	if !r.g.ReadOnly() {
		t.Fatal("releasing the ballast ended read-only mode")
	}
	if res, _, _ := r.g.ReleaseBallast(context.Background()); res.Released {
		t.Fatal("a second release found a ballast")
	}
	// Space comes back above the warning line: the ballast is made again.
	r.fs.setFree("d", 40*gb)
	if st := r.check(); st.ReadOnly || !st.Ballast.Exists {
		t.Fatalf("after recovery: %+v", st)
	}
}

func TestBallastReleaseNeedsTheGuard(t *testing.T) {
	r := newRig(t, func(o *Options) { o.Cfg.Enabled = false })
	if _, _, err := r.g.ReleaseBallast(context.Background()); !errors.Is(err, ErrDisabled) {
		t.Fatalf("err %v", err)
	}
	if r.check().ReadOnly {
		t.Fatal("a disabled guard is never read-only")
	}
	var nilGuard *Guard
	if nilGuard.ReadOnly() || nilGuard.PausesJob("x") {
		t.Fatal("a nil guard refuses nothing")
	}
}

func TestJobsThatWritePauseInReadOnlyMode(t *testing.T) {
	r := newRig(t, nil)
	if r.g.PausesJob("automations.run") {
		t.Fatal("paused while writable")
	}
	r.fs.setFree("d", 100*mb)
	r.check()
	for _, kind := range []string{"automations.run", "webhooks.deliver", "tables.convert_field", "snapshots.take", "kind.added.later"} {
		if !r.g.PausesJob(kind) {
			t.Errorf("%s keeps running in read-only mode", kind)
		}
	}
	for _, kind := range KeptKinds() {
		if r.g.PausesJob(kind) {
			t.Errorf("%s is paused", kind)
		}
	}
}

func TestBackupsPauseOnlyWhenTheirDirectoryIsOnTheFullVolume(t *testing.T) {
	other := t.TempDir()
	local := true
	r := newRig(t, nil)
	r.fs.volume("other", 100*gb, 50*gb, other)
	dir := other
	r.g.o.BackupDir = func(context.Context) (string, bool, error) { return dir, local, nil }

	r.fs.setFree("d", 100*mb) // the data volume is full
	r.check()
	if !r.g.ReadOnly() {
		t.Fatal("not read-only")
	}
	if r.g.PausesJob("backups.run") {
		t.Fatal("a backup to another volume must go on")
	}
	dir = r.dir // now the backup directory is on the full volume
	r.check()
	if !r.g.PausesJob("backups.run") {
		t.Fatal("a backup to the full volume must pause")
	}
	local = false // a remote target does not care
	r.check()
	if r.g.PausesJob("backups.run") {
		t.Fatal("a remote backup must go on")
	}
}

func TestAnUnreadableVolumeIsSkipped(t *testing.T) {
	r := newRig(t, nil)
	delete(r.fs.of, r.dir)
	delete(r.fs.of, filepath.Join(r.dir, "attachments"))
	if st := r.check(); st.ReadOnly || len(st.Volumes) != 0 {
		t.Fatalf("status %+v", st)
	}
}

func TestTheRealDiskIsReadAndAMissingDirectoryUsesItsParent(t *testing.T) {
	u, err := OS.Usage(filepath.Join(t.TempDir(), "not", "made", "yet"))
	if err != nil || u.Total <= 0 || u.Free < 0 || u.Free > u.Total {
		t.Fatalf("usage %+v, err %v", u, err)
	}
	if _, err := OS.Usage("/proc/1/nonexistent/x"); err == nil {
		t.Log("a path below a proc entry resolved to a parent; fine")
	}
}

func TestCreateBallastWritesRealBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ballast")
	if err := createBallast(path, 3*mb+17); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() != 3*mb+17 {
		t.Fatalf("%v %v", info, err)
	}
	if a := allocated(info); a >= 0 && a < info.Size() {
		t.Fatalf("sparse: %d allocated", a)
	}
}
