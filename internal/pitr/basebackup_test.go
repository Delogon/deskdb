package pitr

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/kernel"
)

// fakeTools writes a base backup's three files and a manifest that starts in
// segment startSeg.
type fakeTools struct {
	sysid     string
	startSeg  uint64
	verifyErr error
	runs      int
}

func (f *fakeTools) CheckPhysical(context.Context) (*pgtools.PhysicalInfo, error) {
	return &pgtools.PhysicalInfo{Major: 19}, nil
}

func (f *fakeTools) BaseBackup(_ context.Context, o pgtools.BaseBackupOptions) error {
	f.runs++
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return err
	}
	lsn := fmt.Sprintf("%X/%X", f.startSeg*SegmentSize>>32, (f.startSeg*SegmentSize)&0xFFFFFFFF+0x28)
	manifest := fmt.Sprintf(`{"PostgreSQL-Backup-Manifest-Version": 2, "System-Identifier": %s,
		"WAL-Ranges": [{"Timeline": 1, "Start-LSN": "%s", "End-LSN": "%s"}]}`, f.sysid, lsn, lsn)
	for name, body := range map[string]string{FileBase: "base " + o.Label, FileWAL: "wal", FileManifest: manifest} {
		if err := os.WriteFile(filepath.Join(o.Dir, name), []byte(body), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeTools) VerifyBackup(context.Context, string) error { return f.verifyErr }

func TestBaseBackupsChainsAndRetention(t *testing.T) {
	e := newShipEnv(t)
	ctx := context.Background()
	sysid, err := SystemID(ctx, e.pool)
	if err != nil {
		t.Fatal(err)
	}
	tools := &fakeTools{sysid: sysid, startSeg: 1}
	setup := e.shipper.o.Setup
	ret := NewRetention(RetentionOptions{Pool: e.pool, Setup: setup, Now: func() time.Time { return e.now }})
	bb, err := NewBaseBackups(BaseBackupOptions{
		Pool: e.pool, Cfg: kernel.PITRConfig{ReplicationURL: "postgres://r:pw@db/x"}, Tools: tools, Setup: setup,
		WorkDir: t.TempDir(), FS: e.fs, Alerts: e.alerts, Retention: ret, Now: func() time.Time { return e.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	cat := &Catalog{Pool: e.pool}

	// Without a replication connection the job is skipped.
	bbOff, _ := NewBaseBackups(BaseBackupOptions{Pool: e.pool, Tools: tools, Setup: setup, WorkDir: t.TempDir()})
	var skip skipped
	if err := bbOff.Run(ctx, TriggerManual); !errors.As(err, &skip) {
		t.Fatalf("no replication: %v", err)
	}

	// A backup that does not verify fails, alerts and starts no chain.
	tools.verifyErr = errors.New("checksum mismatch for file base.tar")
	if err := bb.Run(ctx, TriggerFirst); err == nil {
		t.Fatal("an unverified backup succeeded")
	}
	if !e.alerts.has(KeyBaseBackupFailed) {
		t.Fatal("no base backup alert")
	}
	if bases, _ := cat.VerifiedBases(ctx, sysid); len(bases) != 0 {
		t.Fatalf("an unverified base counts: %+v", bases)
	}
	tools.verifyErr = nil

	// Three weeks of chains: base, then four segments.
	for week := range 3 {
		tools.startSeg = uint64(1 + week*4)
		if err := bb.Run(ctx, TriggerWeekly); err != nil {
			t.Fatalf("week %d: %v", week, err)
		}
		for n := tools.startSeg; n < tools.startSeg+4; n++ {
			e.now = e.now.Add(time.Hour)
			e.writeSegment(t, n, byte(n))
		}
		e.shipper.nextTry = time.Time{}
		if err := e.shipper.Pass(ctx); err != nil {
			t.Fatal(err)
		}
		e.now = e.now.Add(7 * 24 * time.Hour)
	}
	if e.alerts.has(KeyBaseBackupFailed) {
		t.Fatal("the base backup alert was not cleared")
	}
	// Retention ran after each base backup with keep_chains = 2: the first
	// chain is pruned with its WAL, on both targets.
	bases, err := cat.VerifiedBases(ctx, sysid)
	if err != nil || len(bases) != 2 {
		t.Fatalf("verified bases %d %v", len(bases), err)
	}
	objs, err := e.local.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var wal, base int
	for _, o := range objs {
		p, ok := ParseObjectName(o.Name)
		if !ok {
			t.Fatalf("foreign object %s", o.Name)
		}
		if p.WAL != nil {
			wal++
			if p.WAL.SegNo < 5 {
				t.Fatalf("WAL of the pruned chain is still there: %s", o.Name)
			}
		} else {
			base++
		}
	}
	if base != 6 || wal != 8 {
		t.Fatalf("objects after retention: %d base files, %d WAL", base, wal)
	}
	chains, err := cat.Chains(ctx, sysid)
	if err != nil || len(chains) != 2 {
		t.Fatalf("chains %+v %v", chains, err)
	}
	// A chain runs on through the WAL of the next one.
	if chains[0].Segments != 8 || chains[1].Segments != 4 || chains[0].Broken {
		t.Fatalf("chains %+v", chains)
	}

	// A restore plan from a target's listing alone sees the same.
	a, err := ReadArchive(objs, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Chains) != 2 || a.SysID != sysid {
		t.Fatalf("archive %+v", a.Chains)
	}
	p, err := a.PlanFor(a.Chains[1].From.Add(30 * time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(p.Chain.Base.Prefix, BasePrefix) || len(p.Segments) != 4 {
		t.Fatalf("plan %+v", p)
	}

	// Status reads the same chains.
	st, err := ReadStatus(ctx, StatusOptions{Pool: e.pool, Cfg: kernel.PITRConfig{Spool: e.spool, ReplicationURL: "postgres://r:pw@db/x"},
		Setup: setup, Now: func() time.Time { return e.now }})
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode != ModeShipping || len(st.Ranges) == 0 || st.LastBaseBackup == nil || st.Encryption != crypt.EncryptionRecoveryKey ||
		len(st.Targets) != 2 || !strings.Contains(st.RestoreCommand, "--kit") {
		t.Fatalf("status %+v", st)
	}
}
