// Package scrub re-reads attachment files and compares them with the checksum
// recorded when they were uploaded (M5-S06). A file that is gone or whose
// bytes changed (a failing disk, a bucket that lost an object, somebody's
// cleanup script) is found long before somebody opens it, while a backup that
// still has the file may exist.
//
// Every night a rolling sample is checked: the next files in storage-key order
// after a cursor kept in deskdb.attachment_scrub_state, within a budget of
// files, bytes and time, so that a large store is read in slices and the
// disks are not kept busy. On the first of the month everything is read. Both
// run as low-priority jobs, one at a time, on local and S3 storage alike (the
// storage is the one attachments use).
//
// A file stored before checksums were recorded has none: it is checked for
// presence and size. A thumbnail is checked for presence.
//
// What is wrong is kept in the state row and raised as the critical alert
// "attachments.scrub_failed" until the files check out again (a sample
// re-checks the known bad files every night; a full pass rebuilds the list),
// and counted in deskdb_attachment_scrub_failures_total.
package scrub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/jobs"
)

// KeyAlert is the alert raised while files are missing or changed.
const KeyAlert = "attachments.scrub_failed"

// Modes of a run.
const (
	ModeSample = "sample"
	ModeFull   = "full"
)

// Problems of a file.
const (
	ProblemMissing    = "missing"
	ProblemChanged    = "changed"
	ProblemUnreadable = "unreadable"
)

const (
	kindScrub = "attachments.scrub"
	lockKey   = int64(0x6465736B73637231)
	// maxFailing bounds the list kept in the state row.
	maxFailing = 500
	batchSize  = 200
	// maxConsecutiveUnreadable ends a run: the storage is down, not the files.
	maxConsecutiveUnreadable = 10
)

// Files reads stored attachment files. attachments.Service implements it.
// A missing object must return an error that satisfies errors.Is(err, os.ErrNotExist).
type Files interface {
	OpenBlob(ctx context.Context, key string) (io.ReadCloser, error)
}

// Recorder counts failures; internal/metrics implements it.
type Recorder interface {
	RecordScrubFailures(n int)
}

// Options are what New needs.
type Options struct {
	Pool    *pgxpool.Pool
	Queue   *jobs.Queue
	Files   Files
	Alerts  alerts.Raiser
	Metrics Recorder
	Log     *slog.Logger
	Now     func() time.Time
	// SampleFiles, SampleBytes and SampleTime bound a nightly sample; zero
	// selects 5000 files, 4 GiB and 90 minutes.
	SampleFiles int
	SampleBytes int64
	SampleTime  time.Duration
}

// Scrubber checks attachment files.
type Scrubber struct {
	o   Options
	job jobs.Kind[runArgs]
	log *slog.Logger
}

type runArgs struct {
	Mode string `json:"mode"`
}

// New registers the scrub job and its schedules (nightly sample at 02:20 UTC,
// full pass on the first of each month at 03:40 UTC). Call it before the
// queue starts.
func New(o Options) (*Scrubber, error) {
	if o.Pool == nil || o.Files == nil {
		return nil, errors.New("scrub: a pool and the attachment storage are required")
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.SampleFiles <= 0 {
		o.SampleFiles = 5000
	}
	if o.SampleBytes <= 0 {
		o.SampleBytes = 4 << 30
	}
	if o.SampleTime <= 0 {
		o.SampleTime = 90 * time.Minute
	}
	s := &Scrubber{o: o, log: o.Log}
	if s.log == nil {
		s.log = slog.Default()
	}
	if o.Queue != nil {
		s.job = jobs.Register(o.Queue, kindScrub, jobs.KindOptions{
			MaxAttempts: 1, Timeout: 12 * time.Hour, Priority: -10, MaxConcurrent: 1,
		}, func(ctx context.Context, j jobs.Job[runArgs]) error {
			_, err := s.Run(ctx, j.Args.Mode)
			return err
		})
		if err := s.job.Every("attachments-scrub-nightly", "20 2 * * *", runArgs{Mode: ModeSample}); err != nil {
			return nil, err
		}
		if err := s.job.Every("attachments-scrub-monthly", "40 3 1 * *", runArgs{Mode: ModeFull}); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Failure is a file that is missing or changed.
type Failure struct {
	// Key is the storage key, "<workspace id>/<file id>", with ".png" for a thumbnail.
	Key     string    `json:"key"`
	Problem string    `json:"problem"`
	Detail  string    `json:"detail,omitempty"`
	Since   time.Time `json:"since"`
}

// Result is what a run did.
type Result struct {
	Mode    string
	Checked int
	Bytes   int64
	// Unchecksummed counts files that have no recorded checksum (stored
	// before M5), which were checked for presence and size only.
	Unchecksummed int
	// Failing is every file known to be bad after the run.
	Failing []Failure
	// New counts the failures that were not known before this run.
	New int
	// Wrapped is true when a sample reached the last key and the cursor went
	// back to the start.
	Wrapped bool
}

// State is the scrub's state row.
type State struct {
	Cursor      string
	LastRunAt   *time.Time
	LastRunMode string
	LastChecked int
	LastFailed  int
	LastFullAt  *time.Time
	Failing     []Failure
}

// ReadState reads the state row; a fresh install has the zero State.
func (s *Scrubber) ReadState(ctx context.Context) (State, error) {
	return readState(ctx, s.o.Pool)
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func readState(ctx context.Context, q querier) (State, error) {
	var st State
	var failing []byte
	err := q.QueryRow(ctx, `
		SELECT cursor, last_run_at, last_run_mode, last_run_checked, last_run_failed, last_full_at, failing
		FROM deskdb.attachment_scrub_state`).Scan(&st.Cursor, &st.LastRunAt, &st.LastRunMode, &st.LastChecked, &st.LastFailed, &st.LastFullAt, &failing)
	if errors.Is(err, pgx.ErrNoRows) {
		return State{}, nil
	}
	if err != nil {
		return State{}, fmt.Errorf("scrub: read state: %w", err)
	}
	if err := json.Unmarshal(failing, &st.Failing); err != nil {
		return State{}, fmt.Errorf("scrub: read the failing files: %w", err)
	}
	return st, nil
}

func (s *Scrubber) saveState(ctx context.Context, st State, full bool) error {
	failing, _ := json.Marshal(st.Failing)
	if st.Failing == nil {
		failing = []byte("[]")
	}
	fullAt := st.LastFullAt
	if !full {
		fullAt = nil // keep the stored one
	}
	_, err := s.o.Pool.Exec(ctx, `
		INSERT INTO deskdb.attachment_scrub_state (singleton, cursor, last_run_at, last_run_mode, last_run_checked, last_run_failed, last_full_at, failing, updated_at)
		VALUES (true, $1, $2, $3, $4, $5, $6, $7, now())
		ON CONFLICT (singleton) DO UPDATE SET cursor = $1, last_run_at = $2, last_run_mode = $3, last_run_checked = $4,
			last_run_failed = $5, last_full_at = COALESCE($6, deskdb.attachment_scrub_state.last_full_at), failing = $7, updated_at = now()`,
		st.Cursor, st.LastRunAt, st.LastRunMode, st.LastChecked, st.LastFailed, fullAt, failing)
	return err
}

// Run makes one pass: a rolling sample (ModeSample) or everything (ModeFull).
// Runs exclude each other across processes.
func (s *Scrubber) Run(ctx context.Context, mode string) (Result, error) {
	if mode != ModeSample && mode != ModeFull {
		return Result{}, fmt.Errorf("scrub: unknown mode %q", mode)
	}
	conn, err := s.o.Pool.Acquire(ctx)
	if err != nil {
		return Result{}, err
	}
	defer conn.Release()
	var got bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, lockKey).Scan(&got); err != nil {
		return Result{}, err
	}
	if !got {
		return Result{}, jobs.Skip("another scrub is running")
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, lockKey)
	}()
	return s.run(ctx, mode)
}

type ref struct {
	key   string
	thumb bool
	size  int64
	sha   string
}

func (s *Scrubber) run(ctx context.Context, mode string) (Result, error) {
	st, err := readState(ctx, s.o.Pool)
	if err != nil {
		return Result{}, err
	}
	start := s.o.Now()
	res := Result{Mode: mode}
	known := map[string]Failure{}
	for _, f := range st.Failing {
		known[f.Key] = f
	}
	found := map[string]Failure{}  // problems seen in this run
	rechecked := map[string]bool{} // known failures that were looked at again and are fine now, or still bad
	note := func(key, problem, detail string) {
		f, was := known[key]
		if !was {
			f = Failure{Key: key, Since: s.o.Now()}
			res.New++
		}
		f.Problem, f.Detail = problem, detail
		found[key] = f
	}

	query, err := refsQuery(ctx, s.o.Pool)
	if err != nil {
		return res, err
	}
	unreadable := 0
	check := func(r ref) error {
		problem, detail, n, err := s.checkFile(ctx, r)
		if err != nil {
			return err
		}
		res.Checked++
		res.Bytes += n
		if r.sha == "" && problem == "" {
			res.Unchecksummed++
		}
		switch problem {
		case "":
			unreadable = 0
		case ProblemUnreadable:
			unreadable++
			if unreadable >= maxConsecutiveUnreadable {
				return fmt.Errorf("scrub: the storage could not be read %d times in a row (last: %s); it looks unavailable, so no file is reported", unreadable, detail)
			}
			note(r.key, problem, detail)
		default:
			unreadable = 0
			note(r.key, problem, detail)
		}
		return nil
	}

	cursor := ""
	if mode == ModeSample {
		cursor = st.Cursor
		// The files already known to be bad are looked at again first.
		for _, f := range st.Failing {
			rechecked[f.Key] = true
			key, thumb := strings.CutSuffix(f.Key, ".png")
			r, ok, err := s.lookup(ctx, query, key)
			if err != nil {
				return res, err
			}
			if !ok {
				found[f.Key] = f // no longer referenced: a full pass settles it
				continue
			}
			if thumb {
				if p, d, _, err := s.checkThumb(ctx, r.key); err != nil {
					return res, err
				} else if p != "" {
					note(f.Key, p, d)
				}
				continue
			}
			r.thumb = false
			if err := check(r); err != nil {
				return res, err
			}
		}
	}

	budgetFiles, budgetBytes := 0, int64(0)
	deadline := start.Add(s.o.SampleTime)
	var runErr error
loop:
	for {
		if err := ctx.Err(); err != nil {
			runErr = err
			break
		}
		if mode == ModeSample && (budgetFiles >= s.o.SampleFiles || budgetBytes >= s.o.SampleBytes || s.o.Now().After(deadline)) {
			break
		}
		batch, err := s.batch(ctx, query, cursor, batchSize)
		if err != nil {
			return res, err
		}
		for _, r := range batch {
			if mode == ModeSample && (budgetFiles >= s.o.SampleFiles || budgetBytes >= s.o.SampleBytes || s.o.Now().After(deadline)) {
				break loop
			}
			before := res.Bytes
			if err := check(r); err != nil {
				if ctx.Err() != nil {
					runErr = ctx.Err()
					break loop
				}
				runErr = err
				break loop
			}
			if r.thumb {
				if p, d, _, err := s.checkThumb(ctx, r.key); err != nil {
					runErr = err
					break loop
				} else if p != "" {
					note(r.key+".png", p, d)
				}
			}
			budgetFiles++
			budgetBytes += res.Bytes - before
			cursor = r.key
		}
		if len(batch) < batchSize {
			// The last key: a sample starts at the beginning next time.
			cursor, res.Wrapped = "", true
			break
		}
	}

	// What is known bad now: a full pass that ran to the end starts the list
	// afresh; an unfinished one proves nothing about the files it did not
	// reach, and a sample leaves the files it did not look at as they were.
	if runErr != nil || mode == ModeSample {
		for _, f := range st.Failing {
			if _, ok := found[f.Key]; !ok && (mode == ModeFull || !rechecked[f.Key]) {
				found[f.Key] = f
			}
		}
	}
	var failing []Failure
	for _, f := range found {
		failing = append(failing, f)
	}
	sortFailures(failing)
	if len(failing) > maxFailing {
		failing = failing[:maxFailing]
	}
	res.Failing = failing

	end := s.o.Now()
	next := State{
		Cursor: cursor, LastRunAt: &end, LastRunMode: mode, LastChecked: res.Checked, LastFailed: len(failing), Failing: failing,
	}
	fullDone := runErr == nil && (mode == ModeFull)
	if fullDone {
		next.Cursor = st.Cursor
		next.LastFullAt = &end
	}
	if err := s.saveState(context.WithoutCancel(ctx), next, fullDone); err != nil {
		return res, fmt.Errorf("scrub: save state: %w", err)
	}
	s.settle(context.WithoutCancel(ctx), failing)
	if res.New > 0 && s.o.Metrics != nil {
		s.o.Metrics.RecordScrubFailures(res.New)
	}
	s.log.Info("attachment scrub", "mode", mode, "checked", res.Checked, "bytes", res.Bytes, "failing", len(failing), "new", res.New, "unchecksummed", res.Unchecksummed)
	return res, runErr
}

func sortFailures(f []Failure) {
	for i := 1; i < len(f); i++ {
		for j := i; j > 0 && f[j].Key < f[j-1].Key; j-- {
			f[j], f[j-1] = f[j-1], f[j]
		}
	}
}

// settle raises or clears the alert.
func (s *Scrubber) settle(ctx context.Context, failing []Failure) {
	if s.o.Alerts == nil {
		return
	}
	if len(failing) == 0 {
		if err := s.o.Alerts.Clear(ctx, KeyAlert); err != nil {
			s.log.Error("could not clear the attachment scrub alert", "err", err)
		}
		return
	}
	var lines []string
	for _, f := range failing[:min(len(failing), 5)] {
		lines = append(lines, f.Key+": "+f.Problem)
	}
	if len(failing) > 5 {
		lines = append(lines, fmt.Sprintf("and %d more", len(failing)-5))
	}
	if err := s.o.Alerts.Raise(ctx, KeyAlert, alerts.SeverityCritical, map[string]any{
		"count": len(failing), "files": strings.Join(lines, "\n"),
	}); err != nil {
		s.log.Error("could not alert admins about damaged attachment files", "err", err)
	}
}

// checkFile reads one attachment file (and checks that its thumbnail exists
// when it has one is the caller's business, see checkThumb).
// err is returned only when ctx ended or the problem is not about the file.
func (s *Scrubber) checkFile(ctx context.Context, r ref) (problem, detail string, n int64, err error) {
	rc, oerr := s.o.Files.OpenBlob(ctx, r.key)
	if errors.Is(oerr, os.ErrNotExist) {
		return ProblemMissing, "the file is not in storage", 0, nil
	}
	if oerr != nil {
		if ctx.Err() != nil {
			return "", "", 0, ctx.Err()
		}
		return ProblemUnreadable, oerr.Error(), 0, nil
	}
	defer func() { _ = rc.Close() }()
	h := sha256.New()
	n, cerr := io.Copy(h, rc)
	if cerr != nil {
		if ctx.Err() != nil {
			return "", "", n, ctx.Err()
		}
		return ProblemUnreadable, cerr.Error(), n, nil
	}
	if r.size > 0 && n != r.size {
		return ProblemChanged, fmt.Sprintf("the file has %d bytes, it had %d when it was stored", n, r.size), n, nil
	}
	if r.sha != "" {
		if got := hex.EncodeToString(h.Sum(nil)); got != r.sha {
			return ProblemChanged, "the file's checksum is " + got + ", it was " + r.sha + " when it was stored", n, nil
		}
	}
	return "", "", n, nil
}

// checkThumb checks that a thumbnail is in storage.
func (s *Scrubber) checkThumb(ctx context.Context, key string) (problem, detail string, n int64, err error) {
	rc, oerr := s.o.Files.OpenBlob(ctx, key+".png")
	if errors.Is(oerr, os.ErrNotExist) {
		return ProblemMissing, "the thumbnail is not in storage", 0, nil
	}
	if oerr != nil {
		if ctx.Err() != nil {
			return "", "", 0, ctx.Err()
		}
		return ProblemUnreadable, oerr.Error(), 0, nil
	}
	_ = rc.Close()
	return "", "", 0, nil
}

func init() {
	alerts.Define(alerts.Def{
		Key: KeyAlert, Path: "/admin/storage",
		EN: alerts.Text{
			Title: "Attachment files are missing or damaged: {count}",
			Body:  "The nightly check of the stored attachment files found {count} file(s) that are gone or whose content changed:\n{files}\nRestore them from a backup before the backups that hold them are pruned.",
		},
		DE: alerts.Text{
			Title: "Anhangsdateien fehlen oder sind beschädigt: {count}",
			Body:  "Die nächtliche Prüfung der gespeicherten Anhangsdateien hat {count} Datei(en) gefunden, die fehlen oder deren Inhalt sich geändert hat:\n{files}\nStellen Sie sie aus einem Backup wieder her, bevor die Backups, die sie enthalten, gelöscht werden.",
		},
	})
}
