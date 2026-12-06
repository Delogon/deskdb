package pitr

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/kernel"
)

// switchEnv is a shipper, base backups and retention whose setup the test
// changes, as an admin does in the Backups section.
type switchEnv struct {
	*shipEnv
	setup  backup.PITRSetup
	tools  *fakeTools
	bb     *BaseBackups
	sysid  string
	status func() Status
}

func newSwitchEnv(t *testing.T, setup backup.PITRSetup) *switchEnv {
	t.Helper()
	e := &switchEnv{shipEnv: newShipEnv(t), setup: setup}
	ctx := context.Background()
	var err error
	if e.sysid, err = SystemID(ctx, e.pool); err != nil {
		t.Fatal(err)
	}
	get := func(context.Context) (backup.PITRSetup, error) { return e.setup, nil }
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
	e := newSwitchEnv(t, backup.PITRSetup{LocalOnly: true, LocalDir: localDir, Targets: []backup.PITRTarget{
		{Key: backup.PITRPrimaryKey, Label: "local", Kind: targets.KindLocal, Target: local},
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
	e.setup = backup.PITRSetup{LocalDir: localDir, Targets: []backup.PITRTarget{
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
