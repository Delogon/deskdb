package pitr

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/targets"
)

// The files of a staged restore (deploy/postgres-scripts/restore-apply.sh
// reads them).
const (
	// readyFile marks a complete stage. The apply step removes it.
	readyFile = "READY"
	// envFile holds the recovery target, as shell assignments.
	envFile = "restore.env"
)

// Archive is what one target holds, read from its listing.
type Archive struct {
	SysID string
	Bases []Base
	// baseObjs are the objects of each base backup by prefix and file.
	baseObjs map[string]map[string]Object
	// segs are the WAL segments by timeline and number.
	segs     map[uint32]map[uint64]Object
	history  []Object
	Segments []Segment
	Chains   []Chain
	Ranges   []Range
	// Clusters lists every system identifier found, newest first, when the
	// target holds more than one.
	Clusters []string
}

// ReadArchive builds the chains of one cluster from a target's listing.
// sysid picks the cluster; empty takes the one with the newest object.
func ReadArchive(objs []targets.Object, sysid string) (*Archive, error) {
	newest := map[string]time.Time{}
	var parsed []Object
	for _, o := range objs {
		p, ok := ParseObjectName(o.Name)
		if !ok {
			continue
		}
		parsed = append(parsed, p)
		at := p.ArchivedAt
		if p.WAL == nil {
			at = p.BaseEnd
		}
		if at.After(newest[p.SysID]) {
			newest[p.SysID] = at
		}
	}
	if len(parsed) == 0 {
		return nil, errors.New("the target holds no point-in-time recovery objects (deskdb-wal-*, deskdb-base-*)")
	}
	a := &Archive{baseObjs: map[string]map[string]Object{}, segs: map[uint32]map[uint64]Object{}}
	for id := range newest {
		a.Clusters = append(a.Clusters, id)
	}
	slices.SortFunc(a.Clusters, func(x, y string) int { return newest[y].Compare(newest[x]) })
	a.SysID = sysid
	if a.SysID == "" {
		a.SysID = a.Clusters[0]
	} else if _, ok := newest[sysid]; !ok {
		return nil, fmt.Errorf("the target holds nothing of cluster %s (it has %s)", sysid, strings.Join(a.Clusters, ", "))
	}
	for _, p := range parsed {
		if p.SysID != a.SysID {
			continue
		}
		switch {
		case p.WAL != nil && p.WAL.Kind == KindHistory:
			a.history = append(a.history, p)
		case p.WAL != nil && p.WAL.Kind == KindSegment:
			m := a.segs[p.WAL.Timeline]
			if m == nil {
				m = map[uint64]Object{}
				a.segs[p.WAL.Timeline] = m
			}
			if old, ok := m[p.WAL.SegNo]; !ok || p.ArchivedAt.Before(old.ArchivedAt) {
				m[p.WAL.SegNo] = p
			}
		case p.WAL == nil:
			files := a.baseObjs[p.BasePrefix]
			if files == nil {
				files = map[string]Object{}
				a.baseObjs[p.BasePrefix] = files
			}
			files[p.BaseFile] = p
		}
	}
	for tl, m := range a.segs {
		for n, o := range m {
			a.Segments = append(a.Segments, Segment{Timeline: tl, SegNo: n, ArchivedAt: o.ArchivedAt})
		}
	}
	for prefix, files := range a.baseObjs {
		if len(files) != len(BaseFiles) {
			continue // incomplete: an upload that did not finish
		}
		o := files[FileBase]
		a.Bases = append(a.Bases, Base{Prefix: prefix, SysID: a.SysID, Timeline: o.StartSegment.Timeline, StartSeg: o.StartSegment.SegNo, End: o.BaseEnd})
	}
	a.Chains = BuildChains(a.Bases, a.Segments)
	a.Ranges = Ranges(a.Chains)
	return a, nil
}

// Plan is what a restore to a moment fetches.
type Plan struct {
	Target time.Time
	Chain  Chain
	// BaseObjects are the base backup's files by file name.
	BaseObjects map[string]Object
	// Segments run from the base's start to the end of the chain.
	Segments []Object
	History  []Object
}

// RangeError says that no chain reaches the moment, and names the nearest
// ones that are.
type RangeError struct {
	Target        time.Time
	Before, After time.Time
	Ranges        []Range
}

func (e *RangeError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s cannot be restored to: it is outside every reachable range", e.Target.UTC().Format(time.RFC3339))
	if !e.Before.IsZero() {
		fmt.Fprintf(&b, "; the nearest moment before it is %s", e.Before.UTC().Format(time.RFC3339))
	}
	if !e.After.IsZero() {
		fmt.Fprintf(&b, "; the nearest after it is %s", e.After.UTC().Format(time.RFC3339))
	}
	b.WriteString(" (deskdb restore --list-points shows every range)")
	return b.String()
}

// PlanFor picks the chain for t.
func (a *Archive) PlanFor(t time.Time) (Plan, error) {
	c, ok := ChainFor(a.Chains, t)
	if !ok {
		before, after := Nearest(a.Ranges, t)
		return Plan{}, &RangeError{Target: t, Before: before, After: after, Ranges: a.Ranges}
	}
	p := Plan{Target: t, Chain: c, BaseObjects: a.baseObjs[c.Base.Prefix], History: a.history}
	m := a.segs[c.Base.Timeline]
	for n := c.Base.StartSeg; n <= c.LastSeg && c.Segments > 0; n++ {
		p.Segments = append(p.Segments, m[n])
	}
	return p, nil
}

// StageOptions say where and how to stage.
type StageOptions struct {
	Source targets.Target
	Keys   backup.KeySource
	// Dir is the staging directory; it must not hold a stage already.
	Dir string
	// VerifyBackup runs pg_verifybackup on the staged base backup; nil
	// skips it (the restore then says so).
	VerifyBackup func(ctx context.Context, dir string) error
	// WALDump is the path of pg_waldump, to find whether a change was
	// committed after the target in the staged WAL. Empty: assume one was.
	WALDump  string
	Progress io.Writer
}

// StageResult says what the stage holds.
type StageResult struct {
	Dir      string
	Segments int
	// StagedBytes is the size of the stage.
	StagedBytes int64
	// TargetTime is the recovery target; empty when no change was
	// committed after the moment in the WAL there is, so that replaying
	// all of it reaches exactly that state.
	TargetTime string
	Timeline   uint32
	Verified   bool
}

// Stage fetches, decrypts and checks a plan into opts.Dir:
//
//	base/        base.tar.gz, pg_wal.tar.gz, backup_manifest (as pg_basebackup wrote them)
//	wal/         the WAL files; segments without their zero tail (restore-wal.sh pads them)
//	restore.env  TARGET_TIME, TARGET_TIMELINE
//	READY        written last
//
// Files are world-readable inside the stage, so that PostgreSQL's own user
// reads them in compose; the stage lives in the spool, which only the two
// containers' users can enter.
func Stage(ctx context.Context, p Plan, o StageOptions) (StageResult, error) {
	res := StageResult{Dir: o.Dir, Timeline: p.Chain.Base.Timeline}
	if _, err := os.Stat(filepath.Join(o.Dir, readyFile)); err == nil {
		return res, fmt.Errorf("%s holds a restore that was staged but not applied; apply it or remove the directory", o.Dir)
	}
	if err := os.RemoveAll(o.Dir); err != nil {
		return res, err
	}
	baseDir, walDir := filepath.Join(o.Dir, "base"), filepath.Join(o.Dir, "wal")
	for _, d := range []string{o.Dir, baseDir, walDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return res, err
		}
		if err := os.Chmod(d, 0o755); err != nil {
			return res, err
		}
	}
	say := func(format string, args ...any) {
		if o.Progress != nil {
			_, _ = fmt.Fprintf(o.Progress, format+"\n", args...)
		}
	}
	for _, file := range BaseFiles {
		obj, ok := p.BaseObjects[file]
		if !ok {
			return res, fmt.Errorf("the base backup has no %s", file)
		}
		n, err := fetch(ctx, o, obj.Name, filepath.Join(baseDir, file), false)
		if err != nil {
			return res, fmt.Errorf("fetch %s: %w", obj.Name, err)
		}
		res.StagedBytes += n
	}
	say("Base backup fetched and decrypted (%s).", humanBytes(res.StagedBytes))
	if o.VerifyBackup != nil {
		if err := o.VerifyBackup(ctx, baseDir); err != nil {
			return res, fmt.Errorf("the base backup did not verify: %w", err)
		}
		res.Verified = true
		say("Base backup verified with pg_verifybackup.")
	}
	for _, h := range p.History {
		n, err := fetch(ctx, o, h.Name, filepath.Join(walDir, h.WAL.Name), false)
		if err != nil {
			return res, fmt.Errorf("fetch %s: %w", h.Name, err)
		}
		res.StagedBytes += n
	}
	for i, s := range p.Segments {
		n, err := fetch(ctx, o, s.Name, filepath.Join(walDir, s.WAL.Name), true)
		if err != nil {
			return res, fmt.Errorf("fetch %s: %w", s.Name, err)
		}
		res.StagedBytes += n
		res.Segments++
		if (i+1)%500 == 0 {
			say("%d of %d WAL files fetched.", i+1, len(p.Segments))
		}
	}
	say("%d WAL files fetched and checked (%s staged).", res.Segments, humanBytes(res.StagedBytes))

	res.TargetTime = p.Target.UTC().Format("2006-01-02 15:04:05.000000+00")
	if o.WALDump != "" {
		found, err := commitAfter(ctx, o.WALDump, walDir, p)
		if err != nil {
			say("Could not look for changes after the moment (%v); the restore stops at the moment.", err)
		} else if !found {
			res.TargetTime = ""
			say("No change was committed after the moment in the archived WAL: the restore replays all of it, which is the state at that moment.")
		}
	}
	env := fmt.Sprintf("TARGET_TIME='%s'\nTARGET_TIMELINE='%d'\nSTAGED_AT='%s'\n", res.TargetTime, res.Timeline, time.Now().UTC().Format(time.RFC3339))
	if err := os.WriteFile(filepath.Join(o.Dir, envFile), []byte(env), 0o644); err != nil {
		return res, err
	}
	if err := os.WriteFile(filepath.Join(o.Dir, readyFile), []byte("staged\n"), 0o644); err != nil {
		return res, err
	}
	return res, nil
}

// fetch reads one object, decrypted and decompressed, into path. A WAL
// segment is written without its trailing zero bytes: a segment that
// archive_timeout closed is mostly zeros, and a week of them would not fit.
func fetch(ctx context.Context, o StageOptions, name, path string, trim bool) (int64, error) {
	rc, err := openObject(ctx, o.Source, name, o.Keys)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rc.Close() }()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	var n int64
	if trim {
		n, err = copyTrimmed(f, rc)
	} else {
		n, err = io.Copy(f, rc)
	}
	if err != nil {
		return n, err
	}
	if trim && n > SegmentSize {
		return n, fmt.Errorf("%s is larger than a WAL segment", name)
	}
	return n, f.Close()
}

// copyTrimmed copies src to dst but leaves out trailing zero bytes. It
// returns the number of bytes written; the original size is SegmentSize.
func copyTrimmed(dst io.Writer, src io.Reader) (int64, error) {
	br := bufio.NewReaderSize(src, 64<<10)
	buf := make([]byte, 64<<10)
	var zeros, written, total int64
	for {
		k, err := br.Read(buf)
		chunk := buf[:k]
		total += int64(k)
		if total > SegmentSize {
			return written, errors.New("the WAL file is larger than a segment")
		}
		if k > 0 {
			end := len(bytes.TrimRight(chunk, "\x00"))
			if end > 0 {
				if zeros > 0 {
					if _, werr := dst.Write(make([]byte, zeros)); werr != nil {
						return written, werr
					}
					written += zeros
					zeros = 0
				}
				if _, werr := dst.Write(chunk[:end]); werr != nil {
					return written, werr
				}
				written += int64(end)
			}
			zeros += int64(k - end)
		}
		if err == io.EOF {
			if total != SegmentSize {
				return written, fmt.Errorf("the WAL file is %d bytes, not %d", total, SegmentSize)
			}
			return written, nil
		}
		if err != nil {
			return written, err
		}
	}
}

var commitRe = regexp.MustCompile(`desc: (?:COMMIT|ABORT) (\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}(?:\.\d+)?) UTC`)

// commitAfter reports whether a transaction ended after the plan's target in
// the staged WAL. Recovery stops at the first such commit; without one,
// PostgreSQL refuses a target time ("recovery ended before configured
// recovery target was reached"), and replaying everything gives exactly the
// state at the target. The segments archived after the target are padded
// back to full size one at a time and read with pg_waldump.
func commitAfter(ctx context.Context, waldump, walDir string, p Plan) (bool, error) {
	scan, err := os.MkdirTemp(walDir, ".scan-")
	if err != nil {
		return false, err
	}
	defer func() { _ = os.RemoveAll(scan) }()
	checked := 0
	for i, s := range p.Segments {
		if s.ArchivedAt.Before(p.Target) && i < len(p.Segments)-1 {
			continue
		}
		if checked >= 50 {
			return true, nil // assume so; PostgreSQL says otherwise loudly
		}
		checked++
		full := filepath.Join(scan, s.WAL.Name)
		if err := padSegment(filepath.Join(walDir, s.WAL.Name), full); err != nil {
			return false, err
		}
		cmd := exec.CommandContext(ctx, waldump, "--path="+scan, "--rmgr=Transaction", s.WAL.Name)
		cmd.Env = append(os.Environ(), "TZ=UTC", "PGTZ=UTC")
		out, _ := cmd.Output() // the end of the segment is reported as an error
		_ = os.Remove(full)
		for _, m := range commitRe.FindAllStringSubmatch(string(out), -1) {
			at, err := time.Parse("2006-01-02 15:04:05.999999", m[1])
			if err == nil && at.After(p.Target.UTC()) {
				return true, nil
			}
		}
	}
	return false, nil
}

// padSegment writes a staged segment back at full size.
func padSegment(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, in)
	if err == nil {
		err = out.Truncate(SegmentSize)
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > SegmentSize {
		err = errors.New("staged segment too large")
	}
	return err
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return strconv.FormatFloat(float64(n)/(1<<30), 'f', 1, 64) + " GiB"
	case n >= 1<<20:
		return strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64) + " MiB"
	case n >= 1<<10:
		return strconv.FormatFloat(float64(n)/(1<<10), 'f', 1, 64) + " KiB"
	}
	return strconv.FormatInt(n, 10) + " B"
}
