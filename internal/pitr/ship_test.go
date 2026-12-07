package pitr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/diskguard"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/testutil"
)

// fakeAlerts records what was raised.
type fakeAlerts struct {
	mu      sync.Mutex
	raised  map[string]map[string]any
	notices []string
}

func (f *fakeAlerts) Raise(_ context.Context, key string, _ alerts.Severity, args map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.raised == nil {
		f.raised = map[string]map[string]any{}
	}
	f.raised[key] = args
	return nil
}

func (f *fakeAlerts) Clear(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.raised, key)
	return nil
}

func (f *fakeAlerts) Notice(_ context.Context, key string, _ map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notices = append(f.notices, key)
	return nil
}

func (f *fakeAlerts) has(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.raised[key]
	return ok
}

// failingTarget fails every upload while fail is set.
type failingTarget struct {
	*targets.Local
	fail bool
}

func (f *failingTarget) Create(ctx context.Context, name string) (targets.Upload, error) {
	if f.fail {
		return nil, errors.New("the bucket is unreachable")
	}
	return f.Local.Create(ctx, name)
}

// fixedFS reports one volume of the given size for every path.
type fixedFS struct{ total, free int64 }

func (f fixedFS) Usage(string) (diskguard.Usage, error) {
	return diskguard.Usage{Total: f.total, Free: f.free}, nil
}

type shipEnv struct {
	pool     *pgxpool.Pool
	spool    string
	local    *targets.Local
	remote   *failingTarget
	alerts   *fakeAlerts
	now      time.Time
	requests []string
	shipper  *Shipper
	fs       *fixedFS
}

func newShipEnv(t *testing.T) *shipEnv {
	t.Helper()
	pool := testutil.DB(t)
	owner := testutil.OwnerPool(t, pool)
	if _, err := owner.Exec(context.Background(), `TRUNCATE deskdb.pitr_objects, deskdb.pitr_segments, deskdb.pitr_base_backups, deskdb.pitr_gaps, deskdb.pitr_state`); err != nil {
		t.Fatal(err)
	}
	e := &shipEnv{
		pool: pool, spool: t.TempDir(), local: &targets.Local{Dir: t.TempDir()},
		remote: &failingTarget{Local: &targets.Local{Dir: t.TempDir()}}, alerts: &fakeAlerts{},
		now: time.Now().UTC().Truncate(time.Second), fs: &fixedFS{total: 100 << 30, free: 90 << 30},
	}
	keys := testKeys(t)
	e.shipper = NewShipper(ShipperOptions{
		Pool: pool,
		Cfg:  kernel.PITRConfig{Spool: e.spool, SpoolCapBytes: 1 << 30, ReplicationURL: "postgres://r:pw@db/x"},
		Setup: func(context.Context) (destinations.PITRSetup, error) {
			return destinations.PITRSetup{Encryption: crypt.EncryptionRecoveryKey, Key: keys, Targets: []destinations.PITRTarget{
				{Key: destinations.PITRPrimaryKey, Label: "S3 (primary)", Target: e.remote},
				{Key: "11111111-1111-1111-1111-111111111111", Label: "nas", Target: e.local},
			}}, nil
		},
		Alerts:      e.alerts,
		DiskCfg:     kernel.DefaultDiskGuard(),
		FS:          e.fs,
		Now:         func() time.Time { return e.now },
		RequestBase: func(_ context.Context, trigger string) error { e.requests = append(e.requests, trigger); return nil },
	})
	return e
}

func (e *shipEnv) writeSegment(t *testing.T, segno uint64, fill byte) string {
	t.Helper()
	name := SegmentName(1, segno)
	b := make([]byte, SegmentSize)
	for i := range 4096 {
		b[i] = fill
	}
	p := filepath.Join(e.spool, name)
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, e.now, e.now); err != nil {
		t.Fatal(err)
	}
	return name
}

func spoolNames(t *testing.T, dir string) []string {
	t.Helper()
	l, err := (&Spool{Dir: dir}).List()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range l.Files {
		out = append(out, f.Name)
	}
	return out
}

func TestShipperShipsToEveryTargetAndKeepsTheSpoolUntilThen(t *testing.T) {
	e := newShipEnv(t)
	ctx := context.Background()
	s1 := e.writeSegment(t, 1, 1)
	s2 := e.writeSegment(t, 2, 2)

	// One target fails: nothing leaves the spool, the other copy is recorded.
	e.remote.fail = true
	if err := e.shipper.Pass(ctx); err == nil || !strings.Contains(err.Error(), "unreachable") {
		t.Fatalf("pass with a failing target: %v", err)
	}
	if got := spoolNames(t, e.spool); len(got) != 2 {
		t.Fatalf("spool after a failed pass: %v", got)
	}
	snap := e.shipper.Snapshot()
	if snap.LastError == "" || snap.SpoolFiles != 2 {
		t.Fatalf("snapshot %+v", snap)
	}
	// Backoff: the next pass right away does not try again.
	e.remote.fail = false
	if err := e.shipper.Pass(ctx); err == nil {
		t.Fatal("the pass did not wait for the backoff")
	}
	// After 30 minutes of failing, the alert is raised; then the target is back.
	e.remote.fail = true
	e.now = e.now.Add(31 * time.Minute)
	_ = e.shipper.Pass(ctx)
	if !e.alerts.has(KeyArchiveFailing) {
		t.Fatal("no archive alert after 30 minutes")
	}
	e.remote.fail = false
	e.now = e.now.Add(10 * time.Minute)
	if err := e.shipper.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if got := spoolNames(t, e.spool); len(got) != 0 {
		t.Fatalf("spool after shipping: %v", got)
	}
	if e.alerts.has(KeyArchiveFailing) {
		t.Fatal("the archive alert was not cleared")
	}
	// Two segments on two targets, encrypted, and read back as they were.
	for _, tg := range []targets.Target{e.local, e.remote.Local} {
		objs, err := tg.List(ctx)
		if err != nil || len(objs) != 2 {
			t.Fatalf("objects: %+v %v", objs, err)
		}
		for _, o := range objs {
			if !strings.HasSuffix(o.Name, ".gz.enc") {
				t.Fatalf("not encrypted: %s", o.Name)
			}
			rc, err := openObject(ctx, tg, o.Name, testKeys(t))
			if err != nil {
				t.Fatal(err)
			}
			b, err := io.ReadAll(rc)
			_ = rc.Close()
			// Stored without the zero tail.
			if err != nil || len(b) != 4096 {
				t.Fatalf("read back %s: %d %v", o.Name, len(b), err)
			}
		}
	}
	var shipped int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.pitr_segments WHERE shipped_at IS NOT NULL AND name IN ($1, $2)`, s1, s2).Scan(&shipped); err != nil || shipped != 2 {
		t.Fatalf("catalogue: %d %v", shipped, err)
	}
	// No verified base backup yet: the first one is asked for, and the
	// "enabled" notice goes out once.
	if len(e.requests) == 0 || e.requests[0] != TriggerFirst || len(e.alerts.notices) != 1 {
		t.Fatalf("requests %v notices %v", e.requests, e.alerts.notices)
	}

	// PostgreSQL archives the same segment again after a crash: it is
	// recognised and removed. Different content under a shipped name stays.
	e.writeSegment(t, 1, 1)
	if err := e.shipper.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if got := spoolNames(t, e.spool); len(got) != 0 {
		t.Fatalf("a re-archived segment stayed: %v", got)
	}
	e.writeSegment(t, 2, 9)
	if err := e.shipper.Pass(ctx); err == nil || !strings.Contains(err.Error(), "different file") {
		t.Fatalf("a different file under a shipped name: %v", err)
	}
	if got := spoolNames(t, e.spool); len(got) != 1 {
		t.Fatalf("the different file was not kept: %v", got)
	}
}

func TestShipperRefusesAnOddSegmentSize(t *testing.T) {
	e := newShipEnv(t)
	if err := os.WriteFile(filepath.Join(e.spool, SegmentName(1, 1)), make([]byte, 100), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.shipper.Pass(context.Background()); err == nil || !strings.Contains(err.Error(), "16 MiB") {
		t.Fatalf("odd size: %v", err)
	}
}

func TestBackpressurePausesRecordsTheGapAndResumes(t *testing.T) {
	e := newShipEnv(t)
	ctx := context.Background()
	e.writeSegment(t, 1, 1)
	if err := e.shipper.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	// The disk of the spool runs low: the guard's warning line pauses.
	e.fs.free = 1 << 30
	if err := e.shipper.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.spool, PausedFile)); err != nil {
		t.Fatal("PAUSED was not written")
	}
	if snap := e.shipper.Snapshot(); !snap.Paused || !strings.Contains(snap.PauseReason, "disk guard") {
		t.Fatalf("snapshot %+v", snap)
	}
	// The archive command drops two segments while paused.
	dropped := SegmentName(1, 2) + " " + e.now.Format(time.RFC3339) + " paused\n" +
		SegmentName(1, 3) + " " + e.now.Format(time.RFC3339) + " paused\n"
	if err := os.WriteFile(filepath.Join(e.spool, DroppedFile), []byte(dropped), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = e.shipper.Pass(ctx) // takes DROPPED over
	e.now = e.now.Add(5 * time.Second)
	_ = e.shipper.Pass(ctx) // reads it after the grace period
	if !e.alerts.has(KeyChainBroken) {
		t.Fatal("no chain-broken alert")
	}
	cat := &Catalog{Pool: e.pool}
	g, open, err := cat.OpenGap(ctx)
	if err != nil || !open || g.Count != 2 || g.FirstDropped != SegmentName(1, 2) || g.LastDropped != SegmentName(1, 3) {
		t.Fatalf("gap %+v %v %v", g, open, err)
	}
	args := GapArgs(g)
	if args["until"] != "the end of the next base backup" {
		t.Fatalf("gap args %v", args)
	}
	// The disk recovers: archiving resumes and a base backup is asked for.
	e.fs.free = 90 << 30
	e.requests = nil
	if err := e.shipper.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.spool, PausedFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("PAUSED was not removed")
	}
	if len(e.requests) == 0 || e.requests[0] != TriggerAfterGap {
		t.Fatalf("requests %v", e.requests)
	}
	// The next verified base backup closes the gap.
	closed, err := cat.CloseGaps(ctx, e.now.Add(time.Hour))
	if err != nil || len(closed) != 1 {
		t.Fatalf("close %+v %v", closed, err)
	}
	if _, open, _ := cat.OpenGap(ctx); open {
		t.Fatal("the gap is still open")
	}
}

func TestSpoolCapPauses(t *testing.T) {
	e := newShipEnv(t)
	e.shipper.o.Cfg.SpoolCapBytes = 4 * SegmentSize
	e.remote.fail = true
	for n := uint64(1); n <= 3; n++ {
		e.writeSegment(t, n, byte(n))
	}
	_ = e.shipper.Pass(context.Background())
	if snap := e.shipper.Snapshot(); !snap.Paused || !strings.Contains(snap.PauseReason, "spool at") {
		t.Fatalf("snapshot %+v", snap)
	}
}

// A file goes to many targets at once: every healthy target holds it and has
// a catalogue row, and a broken or failing one is named without stopping the rest.
func TestStoreOnTargetsRunsEveryTargetAndNamesTheFailures(t *testing.T) {
	e := newShipEnv(t)
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	var ts []destinations.PITRTarget
	for i := range 6 {
		ts = append(ts, destinations.PITRTarget{Key: fmt.Sprintf("k%d", i), Label: fmt.Sprintf("t%d", i), Target: &targets.Local{Dir: t.TempDir()}})
	}
	ts[2].Target = &failingTarget{Local: &targets.Local{Dir: t.TempDir()}, fail: true}
	ts[4] = destinations.PITRTarget{Key: "k4", Label: "t4", Err: errors.New("no credentials")}
	name := WALObjectName("1", SegmentName(1, 7), e.now, true)
	failed, err := storeOnTargets(ctx, e.shipper.cat, nil, ts, storeSpec{
		Name: name, Path: path, Limit: -1, Enc: encoding{compress: true, key: testKeys(t)},
		Record: func(tg destinations.PITRTarget, r targets.Receipt) ObjectRecord {
			return ObjectRecord{TargetKey: tg.Key, TargetLabel: tg.Label, Name: name, SysID: "1", SegmentName: SegmentName(1, 7), Size: r.Size, SHA256: r.SHA256}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"t2: the bucket is unreachable", "t4: no credentials"}
	if !slices.Equal(failed, want) {
		t.Fatalf("failed %q, want %q", failed, want)
	}
	copies, err := e.shipper.cat.SegmentCopies(ctx, "1", SegmentName(1, 7))
	if err != nil || len(copies) != 4 {
		t.Fatalf("catalogue rows: %v %v", copies, err)
	}
}
