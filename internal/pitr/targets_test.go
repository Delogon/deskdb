package pitr

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/kernel"
)

// switchEnv is a shipper, base backups and retention whose setup the test
// changes, as an admin does in the Backups section.
type switchEnv struct {
	*shipEnv
	setup  destinations.PITRSetup
	tools  *fakeTools
	bb     *BaseBackups
	sysid  string
	status func() Status
}

func newSwitchEnv(t *testing.T, setup destinations.PITRSetup) *switchEnv {
	t.Helper()
	e := &switchEnv{shipEnv: newShipEnv(t), setup: setup}
	ctx := context.Background()
	var err error
	if e.sysid, err = SystemID(ctx, e.pool); err != nil {
		t.Fatal(err)
	}
	get := func(context.Context) (destinations.PITRSetup, error) { return e.setup, nil }
	e.shipper.o.Setup = get
	e.tools = &fakeTools{sysid: e.sysid, startSeg: 1}
	ret := NewRetention(RetentionOptions{Pool: e.pool, Setup: get, Now: func() time.Time { return e.now }})
	if e.bb, err = NewBaseBackups(BaseBackupOptions{
		Pool: e.pool, Cfg: kernel.PITRConfig{ReplicationURL: "postgres://r:pw@db/x"}, Tools: e.tools, Setup: get,
		WorkDir: t.TempDir(), FS: e.fs, Alerts: e.alerts, Retention: ret, Now: func() time.Time { return e.now },
	}); err != nil {
		t.Fatal(err)
	}
	e.status = func() Status {
		st, err := ReadStatus(ctx, StatusOptions{Pool: e.pool, Cfg: kernel.PITRConfig{Spool: e.spool, ReplicationURL: "postgres://r:pw@db/x"},
			Setup: get, Now: func() time.Time { return e.now }})
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	return e
}

// base takes a base backup that starts in segment start.
func (e *switchEnv) base(t *testing.T, start uint64, trigger string) {
	t.Helper()
	e.tools.startSeg = start
	if err := e.bb.Run(context.Background(), trigger); err != nil {
		t.Fatal(err)
	}
}

// ship archives segments from..to and ships them; it returns the base
// backups the pass asked for.
func (e *switchEnv) ship(t *testing.T, from, to uint64) []string {
	t.Helper()
	for n := from; n <= to; n++ {
		e.now = e.now.Add(time.Hour)
		e.writeSegment(t, n, byte(n))
	}
	e.requests = nil
	e.shipper.setup, e.shipper.nextTry = nil, time.Time{}
	if err := e.shipper.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	return e.requests
}

func objectNames(t *testing.T, tg targets.Target) []string {
	t.Helper()
	objs, err := tg.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, o := range objs {
		out = append(out, o.Name)
	}
	return out
}

// D1: when the first off-site target replaces the local-only directory, the
// new target holds WAL but no base backup. A base backup is asked for, the
// window and the targets say what each target alone restores, and the old
// local directory is still pruned.
func TestANewTargetGetsABaseBackupAndIsJudgedOnItsOwn(t *testing.T) {
	localDir := t.TempDir()
	local := &targets.Local{Dir: localDir}
	e := newSwitchEnv(t, destinations.PITRSetup{LocalOnly: true, LocalDir: localDir, Targets: []destinations.PITRTarget{
		{Key: destinations.PITRPrimaryKey, Label: "local", Kind: targets.KindLocal, Target: local},
	}})
	e.base(t, 1, TriggerFirst)
	if got := e.ship(t, 1, 3); len(got) != 0 {
		t.Fatalf("requests with a complete local chain: %v", got)
	}
	st := e.status()
	if len(st.Targets) != 1 || st.Targets[0].Offsite || !st.Targets[0].Current || st.Window == nil {
		t.Fatalf("local-only status %+v", st.Targets)
	}

	// The admin adds an S3 target: it replaces the local directory.
	e.setup = destinations.PITRSetup{LocalDir: localDir, Targets: []destinations.PITRTarget{
		{Key: "22222222-2222-2222-2222-222222222222", Label: "s3", Kind: targets.KindS3, Target: e.remote},
	}}
	if got := e.ship(t, 4, 4); !slices.Contains(got, TriggerNewTarget) {
		t.Fatalf("no base backup asked for the new target: %v", got)
	}
	st = e.status()
	if len(st.Targets) != 1 || !st.Targets[0].Offsite || st.Targets[0].Window != nil || st.Targets[0].Current {
		t.Fatalf("the new target is shown as holding a chain: %+v", st.Targets)
	}
	if st.Window != nil {
		t.Fatalf("a window no configured target restores: %+v", st.Window)
	}

	// Its base backup starts a chain there.
	e.now = e.now.Add(time.Hour)
	e.base(t, 4, TriggerNewTarget)
	if got := e.ship(t, 5, 5); len(got) != 0 {
		t.Fatalf("requests once the target has its base: %v", got)
	}
	st = e.status()
	if tg := st.Targets[0]; tg.Window == nil || !tg.Current {
		t.Fatalf("the new target's chain: %+v", tg)
	}

	// The next weekly base prunes the first chain, which only the old
	// local directory holds: its files go too.
	e.now = e.now.Add(7 * 24 * time.Hour)
	e.base(t, 6, TriggerWeekly)
	if left := objectNames(t, local); len(left) != 0 {
		t.Fatalf("the old local directory keeps %v", left)
	}
}

// D4: after the recovery key changed, a base backup is asked for, so that a
// restore after it needs the new kit only.
func TestARotatedRecoveryKeyAsksForABaseBackup(t *testing.T) {
	keys := testKeys(t)
	e := newSwitchEnv(t, destinations.PITRSetup{Encryption: crypt.EncryptionRecoveryKey, Key: keys, RecoveryKeyID: "rk-old",
		Targets: []destinations.PITRTarget{{Key: "n", Label: "nas", Kind: targets.KindSFTP, Target: e0(t)}}})
	e.base(t, 1, TriggerFirst)
	if got := e.ship(t, 1, 2); len(got) != 0 {
		t.Fatalf("requests: %v", got)
	}
	e.setup.RecoveryKeyID = "rk-new"
	if got := e.ship(t, 3, 3); !slices.Contains(got, TriggerKeyRotated) {
		t.Fatalf("no base backup after the rotation: %v", got)
	}
	e.base(t, 3, TriggerKeyRotated)
	if got := e.ship(t, 4, 4); len(got) != 0 {
		t.Fatalf("requests after the new base: %v", got)
	}
}

func e0(t *testing.T) targets.Target { return &targets.Local{Dir: t.TempDir()} }

// D5: objects the catalogue does not know (it was rolled back by a restore)
// are deleted once they are older than the oldest kept base backup; other
// clusters' objects, history files and newer objects stay.
func TestRetentionDeletesObjectsTheCatalogueLost(t *testing.T) {
	e := newSwitchEnv(t, destinations.PITRSetup{Targets: []destinations.PITRTarget{
		{Key: "n", Label: "nas", Kind: targets.KindSFTP, Target: nil},
	}})
	tg := &targets.Local{Dir: t.TempDir()}
	e.setup.Targets[0].Target = tg
	ctx := context.Background()
	old := time.Now().Add(-3 * time.Hour)
	put := func(name string) {
		if err := os.WriteFile(filepath.Join(tg.Dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	lostWAL := WALObjectName(e.sysid, SegmentName(1, 900), old, true)
	lostBase := BaseObjectName(BaseObjectPrefix(e.sysid, old, SegmentName(1, 899)), FileBase, true)
	otherCluster := WALObjectName("123", SegmentName(1, 900), old, true)
	history := WALObjectName(e.sysid, "00000002.history", old, true)
	newer := WALObjectName(e.sysid, SegmentName(1, 901), time.Now().Add(time.Hour), true)
	for _, n := range []string{lostWAL, lostBase, otherCluster, history, newer, "notes.txt"} {
		put(n)
	}
	e.base(t, 1, TriggerFirst) // runs retention
	left := objectNames(t, tg)
	for _, n := range []string{lostWAL, lostBase} {
		if slices.Contains(left, n) {
			t.Errorf("%s was kept", n)
		}
	}
	for _, n := range []string{otherCluster, history, newer, "notes.txt"} {
		if !slices.Contains(left, n) {
			t.Errorf("%s was deleted", n)
		}
	}
	// The base backup's own objects are recorded and stay.
	var n int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.pitr_objects WHERE target_key = 'n' AND deleted_at IS NULL`).Scan(&n); err != nil || n != len(BaseFiles) {
		t.Fatalf("recorded objects %d %v", n, err)
	}
	for _, o := range left {
		if p, ok := ParseObjectName(o); ok && p.BaseFile != "" && p.BaseEnd.Before(old.Add(time.Hour)) {
			t.Fatalf("a lost base file stayed: %s", o)
		}
	}
}

func TestOrphaned(t *testing.T) {
	cut := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	before, after := cut.Add(-time.Minute), cut.Add(time.Minute)
	for name, want := range map[string]bool{
		WALObjectName("7", SegmentName(1, 5), before, true):                                   true,
		WALObjectName("7", SegmentName(1, 5), after, true):                                    false,
		WALObjectName("8", SegmentName(1, 5), before, true):                                   false,
		WALObjectName("7", "00000003.history", before, false):                                 false,
		BaseObjectName(BaseObjectPrefix("7", before, SegmentName(1, 4)), FileManifest, false): true,
		BaseObjectName(BaseObjectPrefix("7", after, SegmentName(1, 4)), FileManifest, false):  false,
		"deskdb-20260101T000000Z-abcd.tar.gz.enc":                                             false,
	} {
		if got := Orphaned(name, "7", cut); got != want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
