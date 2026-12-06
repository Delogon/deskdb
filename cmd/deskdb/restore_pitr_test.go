package main

import (
	"bytes"
	"context"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/pitr"
	"github.com/Delogon/deskdb/internal/recovery"
)

func TestIsPITRRestore(t *testing.T) {
	for args, want := range map[string]bool{
		"--to 2026-03-01":      true,
		"--to=2026-03-01":      true,
		"-list-points":         true,
		"--yes archive.tar.gz": false,
		"-- --to":              false,
	} {
		if got := isPITRRestore(strings.Fields(args)); got != want {
			t.Errorf("%q: %v", args, got)
		}
	}
}

func TestParseRestoreTime(t *testing.T) {
	want := time.Date(2026, 3, 4, 9, 12, 0, 0, time.UTC)
	for _, s := range []string{"2026-03-04 09:12:00", "2026-03-04T09:12:00Z", "2026-03-04T10:12:00+01:00", "2026-03-04 09:12", "2026-03-04 10:12:00+01:00"} {
		got, err := parseRestoreTime(s)
		if err != nil || !got.Equal(want) {
			t.Errorf("%q: %v %v", s, got, err)
		}
	}
	for _, s := range []string{"", "<time>", "yesterday"} {
		if _, err := parseRestoreTime(s); err == nil {
			t.Errorf("%q parsed", s)
		}
	}
}

func TestListPointsAndPickSource(t *testing.T) {
	t0 := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	var objs []targets.Object
	p := pitr.BaseObjectPrefix("9", t0, pitr.SegmentName(1, 2))
	for _, f := range pitr.BaseFiles {
		objs = append(objs, targets.Object{Name: pitr.BaseObjectName(p, f, true)})
	}
	for n := uint64(2); n <= 4; n++ {
		objs = append(objs, targets.Object{Name: pitr.WALObjectName("9", pitr.SegmentName(1, n), t0.Add(time.Duration(n)*time.Minute), true)})
	}
	a, err := pitr.ReadArchive(objs, "")
	if err != nil {
		t.Fatal(err)
	}
	sources := []pitrSource{{label: "nas", archive: a}, {label: "s3", err: errFake("offline")}}
	var out bytes.Buffer
	if err := listPoints(&out, sources); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "2026-03-01 12:00:00 -> 2026-03-01 12:04:00  (latest)") || !strings.Contains(out.String(), "not readable: offline") {
		t.Fatalf("list:\n%s", out.String())
	}
	src, plan, err := pickSource(sources, t0.Add(3*time.Minute))
	if err != nil || src.label != "nas" || len(plan.Segments) != 3 || !planEncrypted(plan) {
		t.Fatalf("pick %v %+v %v", src.label, plan, err)
	}
	if _, _, err := pickSource(sources, t0.Add(time.Hour)); err == nil || !strings.Contains(err.Error(), "nearest moment before it is 2026-03-01T12:04:00Z") {
		t.Fatalf("out of range: %v", err)
	}
}

type errFake string

func (e errFake) Error() string { return string(e) }

// D4: after a key rotation a restore needs the old kit and the new one, so
// --kit and --recovery-key-file may be repeated.
func TestPITRRecoveryKeysFromSeveralKits(t *testing.T) {
	dir := t.TempDir()
	old, cur, extra := newRecoveryKey(t), newRecoveryKey(t), newRecoveryKey(t)
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	kits := []string{
		write("old.txt", (&recovery.Kit{Instance: "i", SecretKey: "k", RecoveryKey: old}).Text()),
		write("new.txt", (&recovery.Kit{Instance: "i", SecretKey: "k", RecoveryKey: cur}).Text()),
	}
	keys, err := pitrRecoveryKeys(kits, []string{write("key.txt", extra.String())})
	if err != nil || len(keys) != 3 || keys[0].ID() != old.ID() || keys[1].ID() != cur.ID() || keys[2].ID() != extra.ID() {
		t.Fatalf("keys %v %v", keys, err)
	}
	var kitFlags fileList
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	fs.Var(&kitFlags, "kit", "")
	if err := fs.Parse([]string{"--kit", "a", "--kit=b"}); err != nil || len(kitFlags) != 2 || kitFlags[1] != "b" {
		t.Fatalf("flags %v %v", kitFlags, err)
	}
}

// O2: without the database the configured targets cannot be read; the
// command says so instead of searching the local directory silently.
func TestPITRSourcesSayWhenTheConfiguredTargetsAreUnreadable(t *testing.T) {
	dir := t.TempDir()
	cfg := &kernel.Config{DatabaseURL: "postgres://deskdb@127.0.0.1:1/deskdb?connect_timeout=2", DataDir: dir, Backup: map[string]string{}}
	var out bytes.Buffer
	sources, err := pitrSources(context.Background(), cfg, nil, &out, "", "")
	if err != nil || len(sources) != 1 || sources[0].label != "local" {
		t.Fatalf("sources %+v %v", sources, err)
	}
	if !strings.Contains(out.String(), "configured targets cannot be read") || !strings.Contains(out.String(), "--from") ||
		!strings.Contains(out.String(), "up -d postgres") {
		t.Fatalf("no hint:\n%s", out.String())
	}
}
