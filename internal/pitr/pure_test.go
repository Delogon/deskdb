package pitr

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/diskguard"
	"github.com/Delogon/deskdb/internal/secrets"
)

var t0 = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func TestParseWALName(t *testing.T) {
	cases := []struct {
		name string
		ok   bool
		kind string
		tl   uint32
		seg  uint64
	}{
		{"000000010000000000000001", true, KindSegment, 1, 1},
		{"0000000200000001000000FF", true, KindSegment, 2, 256 + 255},
		{"00000002.history", true, KindHistory, 2, 0},
		{"000000010000000000000003.00000028.backup", true, KindBackup, 1, 3},
		{"000000010000000000000004.partial", true, KindPartial, 1, 4},
		{"000000010000000000000100", false, "", 0, 0}, // seg part over 0xFF
		{"PAUSED", false, "", 0, 0},
		{"00000001000000000000000g", false, "", 0, 0},
		{"../000000010000000000000001", false, "", 0, 0},
	}
	for _, c := range cases {
		w, ok := ParseWALName(c.name)
		if ok != c.ok || (ok && (w.Kind != c.kind || w.Timeline != c.tl || w.SegNo != c.seg)) {
			t.Errorf("%s: got %+v %v", c.name, w, ok)
		}
	}
	if got := SegmentName(2, 256+255); got != "0000000200000001000000FF" {
		t.Fatalf("SegmentName = %s", got)
	}
	n, err := SegNoOfLSN("1/FF000028")
	if err != nil || n != 256+255 {
		t.Fatalf("SegNoOfLSN = %d %v", n, err)
	}
	if _, err := SegNoOfLSN("nope"); err == nil {
		t.Fatal("SegNoOfLSN accepted garbage")
	}
}

func TestObjectNamesRoundTrip(t *testing.T) {
	at := time.Date(2026, 3, 1, 12, 0, 0, 500, time.UTC)
	n := WALObjectName("7345", "000000010000000000000002", at, true)
	if n != "deskdb-wal-7345-000000010000000000000002-20260301T120000Z.gz.enc" {
		t.Fatalf("wal name %s", n)
	}
	o, ok := ParseObjectName(n)
	if !ok || !o.Encrypted || o.WAL.SegNo != 2 || o.SysID != "7345" || !o.ArchivedAt.Equal(at.Truncate(time.Second)) {
		t.Fatalf("parse %+v %v", o, ok)
	}
	if err := targets.ValidName(n); err != nil {
		t.Fatal(err)
	}
	p := BaseObjectPrefix("7345", at, "000000010000000000000002")
	if !strings.Contains(p, "20260301T120001Z") {
		t.Fatalf("base prefix does not round the end up: %s", p)
	}
	for _, f := range BaseFiles {
		name := BaseObjectName(p, f, false)
		o, ok := ParseObjectName(name)
		if !ok || o.BaseFile != f || o.BasePrefix != p || o.Encrypted || o.StartSegment.SegNo != 2 {
			t.Fatalf("parse %s: %+v %v", name, o, ok)
		}
		if err := targets.ValidName(name); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{"deskdb-backup-x.tar.gz", "deskdb-wal-1-PAUSED-20260301T120000Z.gz", "deskdb-base-1-20260301T120000Z-000000010000000000000002-other"} {
		if _, ok := ParseObjectName(bad); ok {
			t.Errorf("%s parsed", bad)
		}
	}
}

func seg(tl uint32, n uint64, at time.Time) Segment {
	return Segment{Timeline: tl, SegNo: n, ArchivedAt: at}
}

func TestBuildChainsAndRanges(t *testing.T) {
	b1 := Base{Prefix: "a", Timeline: 1, StartSeg: 10, End: t0}
	b2 := Base{Prefix: "b", Timeline: 1, StartSeg: 20, End: t0.Add(7 * 24 * time.Hour)}
	var segs []Segment
	for n := uint64(10); n < 30; n++ {
		if n == 15 {
			continue // a hole: chain 1 ends at 14
		}
		segs = append(segs, seg(1, n, t0.Add(time.Duration(n)*24*time.Hour/2)))
	}
	chains := BuildChains([]Base{b2, b1}, segs)
	if len(chains) != 2 || chains[0].Base.Prefix != "a" {
		t.Fatalf("chains %+v", chains)
	}
	c1, c2 := chains[0], chains[1]
	if c1.LastSeg != 14 || c1.Segments != 5 || !c1.Broken || !c1.To.Equal(t0.Add(7*24*time.Hour)) {
		t.Fatalf("chain 1 %+v", c1)
	}
	if c2.LastSeg != 29 || c2.Segments != 10 || c2.Broken {
		t.Fatalf("chain 2 %+v", c2)
	}
	r := Ranges(chains)
	// Chain 1 ends exactly where chain 2 starts: one range.
	if len(r) != 1 || !r[0].From.Equal(t0) || !r[0].To.Equal(c2.To) {
		t.Fatalf("ranges %+v", r)
	}
	// Restoring inside both chains prefers the newer base.
	if c, ok := ChainFor(chains, c2.From); !ok || c.Base.Prefix != "b" {
		t.Fatalf("ChainFor picked %+v", c)
	}
	if c, ok := ChainFor(chains, t0.Add(time.Hour)); !ok || c.Base.Prefix != "a" {
		t.Fatalf("ChainFor picked %+v", c)
	}
	if _, ok := ChainFor(chains, t0.Add(-time.Second)); ok {
		t.Fatal("ChainFor reached a moment before the first base")
	}
	// Another timeline's segments do not extend a chain.
	other := BuildChains([]Base{{Timeline: 2, StartSeg: 10, End: t0}}, segs)
	if other[0].Segments != 0 || !other[0].To.Equal(t0) {
		t.Fatalf("timeline 2 chain %+v", other[0])
	}
}

func TestRangesWithAGapAndNearest(t *testing.T) {
	chains := []Chain{
		{From: t0, To: t0.Add(time.Hour)},
		{From: t0.Add(3 * time.Hour), To: t0.Add(5 * time.Hour)},
	}
	r := Ranges(chains)
	if len(r) != 2 {
		t.Fatalf("ranges %+v", r)
	}
	before, after := Nearest(r, t0.Add(2*time.Hour))
	if !before.Equal(t0.Add(time.Hour)) || !after.Equal(t0.Add(3*time.Hour)) {
		t.Fatalf("nearest %v %v", before, after)
	}
}

func TestDecide(t *testing.T) {
	gib := int64(1 << 30)
	cases := []struct {
		name  string
		in    PressureInput
		pause bool
	}{
		{"empty", PressureInput{SpoolBytes: 0, Cap: gib}, false},
		{"three quarters", PressureInput{SpoolBytes: gib * 3 / 4, Cap: gib}, true},
		{"spool disk warning", PressureInput{Cap: gib, SpoolLevel: diskguard.LevelWarning}, true},
		{"database disk critical", PressureInput{Cap: gib, DatabaseLevel: diskguard.LevelCritical}, true},
		{"paused, still at 60%", PressureInput{SpoolBytes: gib * 6 / 10, Cap: gib, Paused: true}, true},
		{"paused, below half", PressureInput{SpoolBytes: gib / 4, Cap: gib, Paused: true}, false},
		{"paused, below half, disk warning", PressureInput{SpoolBytes: 0, Cap: gib, Paused: true, DatabaseLevel: diskguard.LevelWarning}, true},
	}
	for _, c := range cases {
		d := Decide(c.in)
		if d.Pause != c.pause {
			t.Errorf("%s: pause=%v (%s)", c.name, d.Pause, d.Reason)
		}
		if d.Pause && d.Reason == "" {
			t.Errorf("%s: no reason", c.name)
		}
	}
	if got := EffectiveCap(2*gib, 10*gib); got != gib/2 {
		t.Fatalf("EffectiveCap = %d", got)
	}
	if got := EffectiveCap(2*gib, 0); got != 2*gib {
		t.Fatalf("EffectiveCap unknown volume = %d", got)
	}
	if got := EffectiveCap(2*gib, 100<<20); got != 4*SegmentSize {
		t.Fatalf("EffectiveCap tiny volume = %d", got)
	}
}

func TestPlanRetention(t *testing.T) {
	bases := []BaseRecord{{Label: "1"}, {Label: "2"}, {Label: "3"}, {Label: "4"}}
	if p := PlanRetention(nil, 2, false, 0, 0, nil); p.Oldest != nil || len(p.Prune) != 0 {
		t.Fatalf("empty plan %+v", p)
	}
	p := PlanRetention(bases, 2, false, 0, 0, nil)
	if len(p.Prune) != 2 || p.Prune[0].Label != "1" || p.Oldest.Label != "3" || p.NeedBase {
		t.Fatalf("keep 2: %+v", p)
	}
	if p := PlanRetention(bases, 0, false, 0, 0, nil); len(p.Prune) != 3 || p.Oldest.Label != "4" {
		t.Fatalf("keep 0 keeps one: %+v", p)
	}
	if p := PlanRetention(bases, 10, false, 0, 0, nil); len(p.Prune) != 0 || p.Oldest.Label != "1" {
		t.Fatalf("keep 10: %+v", p)
	}
	// Local-only: 4 chains of 100 each, cap 250. Keep 2 already leaves 200.
	sizes := []int64{100, 100, 100, 100}
	if p := PlanRetention(bases, 2, true, 400, 250, sizes); len(p.Prune) != 2 || p.NeedBase {
		t.Fatalf("local under cap: %+v", p)
	}
	// Cap 150: one more chain goes.
	if p := PlanRetention(bases, 2, true, 400, 150, sizes); len(p.Prune) != 3 || p.Oldest.Label != "4" || p.NeedBase {
		t.Fatalf("local over cap: %+v", p)
	}
	// Cap 50: the newest chain alone is over it; an early base is asked for.
	if p := PlanRetention(bases, 2, true, 400, 50, sizes); len(p.Prune) != 3 || !p.NeedBase {
		t.Fatalf("local newest over cap: %+v", p)
	}
}

func TestSpool(t *testing.T) {
	dir := t.TempDir()
	now := t0
	s := &Spool{Dir: dir, Now: func() time.Time { return now }}
	write := func(name string, size int) {
		if err := os.WriteFile(filepath.Join(dir, name), make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("000000010000000000000003", 100)
	write("000000010000000000000002", 100)
	write("00000002.history", 10)
	write(".partial.000000010000000000000004.123", 50)
	write("stray", 1)
	if err := os.Mkdir(filepath.Join(dir, RestoreDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPaused(true, "test"); err != nil {
		t.Fatal(err)
	}
	l, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Files) != 3 || l.Files[0].Kind != KindHistory || l.Files[1].SegNo != 2 || l.Files[2].SegNo != 3 {
		t.Fatalf("files %+v", l.Files)
	}
	if !l.Paused || len(l.Partials) != 1 || len(l.Other) != 1 || l.Bytes < 261 {
		t.Fatalf("listing %+v", l)
	}
	// Partials go only once they are old.
	old := now.Add(-time.Hour)
	for name := range l.Partials {
		l.Partials[name] = old
	}
	if n := s.CleanPartials(l); n != 1 {
		t.Fatalf("CleanPartials = %d", n)
	}
	if err := s.SetPaused(false, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPaused(false, ""); err != nil {
		t.Fatal("resume twice:", err)
	}
	// DROPPED is taken over at once and read after the grace period.
	body := "000000010000000000000005 2026-03-01T11:59:00Z spool full\n" +
		"garbage\n000000010000000000000006 2026-03-01T11:59:30Z paused\n"
	if err := os.WriteFile(filepath.Join(dir, DroppedFile), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := s.TakeDropped()
	if err != nil || len(got) != 0 {
		t.Fatalf("within grace: %+v %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, DroppedFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("DROPPED was not taken")
	}
	now = now.Add(3 * time.Second)
	got, err = s.TakeDropped()
	if err != nil || len(got) != 2 || got[0].Name != "000000010000000000000005" || got[1].Reason != "paused" || !got[0].At.Equal(t0.Add(-time.Minute)) {
		t.Fatalf("after grace: %+v %v", got, err)
	}
	if got, _ := s.TakeDropped(); len(got) != 0 {
		t.Fatalf("read twice: %+v", got)
	}
	if err := s.Remove(l.Files[1]); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove(l.Files[1]); err != nil {
		t.Fatal("remove twice:", err)
	}
	if _, err := (&Spool{Dir: filepath.Join(dir, "missing")}).List(); err == nil {
		t.Fatal("a missing spool listed")
	}
}

func TestCopyTrimmedAndPad(t *testing.T) {
	seg := make([]byte, SegmentSize)
	copy(seg, "head")
	copy(seg[1<<20:], "middle") // zeros in between stay
	var out bytes.Buffer
	n, err := copyTrimmed(&out, bytes.NewReader(seg))
	if err != nil || n != int64(1<<20+6) || out.Len() != 1<<20+6 {
		t.Fatalf("copyTrimmed = %d %v", n, err)
	}
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "s"), filepath.Join(dir, "d")
	if err := os.WriteFile(src, out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := padSegment(src, dst); err != nil {
		t.Fatal(err)
	}
	back, _ := os.ReadFile(dst)
	if !bytes.Equal(back, seg) {
		t.Fatal("padded segment differs")
	}
	// A segment shipped without its zero tail restores as well.
	out.Reset()
	if n, err := copyTrimmed(&out, bytes.NewReader(seg[:100])); err != nil || n != 4 {
		t.Fatalf("copyTrimmed of a trimmed segment = %d %v", n, err)
	}
	if _, err := copyTrimmed(io.Discard, io.MultiReader(bytes.NewReader(seg), strings.NewReader("x"))); err == nil {
		t.Fatal("a long segment was accepted")
	}
}

func testKeys(t *testing.T) crypt.KeySource {
	t.Helper()
	k, err := secrets.NewKeyring(1, bytes.Repeat([]byte{3}, secrets.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return crypt.KeySource{Keyring: k}
}

func TestObjectRoundTripAndExistingCopy(t *testing.T) {
	ctx := context.Background()
	tg := &targets.Local{Dir: t.TempDir()}
	keys := testKeys(t)
	full := make([]byte, SegmentSize)
	_, _ = rand.Read(full[:64<<10])
	for i := 64 << 10; i < 1<<20; i++ {
		full[i] = byte('a' + i%7)
	}
	path := filepath.Join(t.TempDir(), "w")
	if err := os.WriteFile(path, full, 0o600); err != nil {
		t.Fatal(err)
	}
	size, sum, data, err := fileSum(path)
	if err != nil || size != SegmentSize || data != 1<<20 {
		t.Fatal(size, data, err)
	}
	// A segment is stored without its zero tail.
	plain := full[:data]
	zenc, err := newEncoder()
	if err != nil {
		t.Fatal(err)
	}
	for _, enc := range []bool{false, true} {
		e := encoding{compress: true}
		if enc {
			e.key = keys
		}
		name := WALObjectName("1", "000000010000000000000001", t0, enc)
		rec, err := putObject(ctx, tg, name, bytes.NewReader(plain), e, zenc)
		if err != nil {
			t.Fatal(err)
		}
		if rec.Size >= int64(len(plain)) {
			t.Fatalf("not compressed: %d", rec.Size)
		}
		rc, err := openObject(ctx, tg, name, keys)
		if err != nil {
			t.Fatal(err)
		}
		back, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil || !bytes.Equal(back, plain) {
			t.Fatalf("round trip (enc %v): %v", enc, err)
		}
		// No overwrite: a second upload under the name fails, and the
		// existing copy is recognised by its plain checksum.
		if _, err := putObject(ctx, tg, name, bytes.NewReader(plain), e, zenc); err == nil {
			t.Fatal("an object was overwritten")
		}
		got, ok, err := existingCopy(ctx, tg, name, keys, sum)
		if err != nil || !ok || got.Size != rec.Size {
			t.Fatalf("existingCopy = %+v %v %v", got, ok, err)
		}
		if _, ok, _ := existingCopy(ctx, tg, name, keys, strings.Repeat("0", 64)); ok {
			t.Fatal("a copy with another checksum was accepted")
		}
	}
}

func TestReadArchiveAndPlan(t *testing.T) {
	var objs []targets.Object
	add := func(n string) { objs = append(objs, targets.Object{Name: n}) }
	p1 := BaseObjectPrefix("9", t0, SegmentName(1, 2))
	for _, f := range BaseFiles {
		add(BaseObjectName(p1, f, true))
	}
	// An incomplete base backup is ignored.
	add(BaseObjectName(BaseObjectPrefix("9", t0.Add(time.Hour), SegmentName(1, 4)), FileBase, true))
	for n := uint64(2); n <= 6; n++ {
		add(WALObjectName("9", SegmentName(1, n), t0.Add(time.Duration(n)*time.Minute), true))
	}
	add(WALObjectName("9", "00000002.history", t0.Add(time.Hour), true))
	// Another cluster, older.
	add(WALObjectName("8", SegmentName(1, 1), t0.Add(-time.Hour), false))
	add("deskdb-backup-20260301.tar.gz")

	a, err := ReadArchive(objs, "")
	if err != nil {
		t.Fatal(err)
	}
	if a.SysID != "9" || len(a.Clusters) != 2 || len(a.Bases) != 1 || len(a.Ranges) != 1 {
		t.Fatalf("archive %+v", a)
	}
	if !a.Ranges[0].To.Equal(t0.Add(6 * time.Minute)) {
		t.Fatalf("range %+v", a.Ranges[0])
	}
	p, err := a.PlanFor(t0.Add(3 * time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Segments) != 5 || p.Segments[0].WAL.SegNo != 2 || len(p.BaseObjects) != 3 || len(p.History) != 1 {
		t.Fatalf("plan %+v", p)
	}
	_, err = a.PlanFor(t0.Add(time.Hour))
	var re *RangeError
	if !errors.As(err, &re) || !re.Before.Equal(t0.Add(6*time.Minute)) || !strings.Contains(err.Error(), "--list-points") {
		t.Fatalf("out of range: %v", err)
	}
	if _, err := ReadArchive(objs, "7"); err == nil {
		t.Fatal("an unknown cluster was accepted")
	}
	if _, err := ReadArchive([]targets.Object{{Name: "x"}}, ""); err == nil {
		t.Fatal("an empty archive was accepted")
	}
}
