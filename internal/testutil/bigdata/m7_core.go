package bigdata

// The M7 operations of the harness (M7-D20): what a time series, a graph, a
// full-text index and search by meaning add to the list of D04, and the heavy
// jobs that run next to people. The files m7_*.go hold them; this one holds
// what they share.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// M7Options says what the M7 operations may use besides the HTTP API.
type M7Options struct {
	// DB is a pool of the application's role. The harness reads job states
	// from it, queues the jobs that DeskDB itself queues on a schedule (the
	// retention run, the full-text index of a large table), and watches the
	// locks of PostgreSQL. Nil: those operations are skipped.
	DB *pgxpool.Pool
	// Profile is standard or pi; it sets the pace of the requests that run
	// next to a heavy job (the token's rate limit is 600 a minute on
	// standard and 120 on pi).
	Profile string
	// IngestRecords is how many readings the ingest operation sends (default
	// 200,000, at most the records of the main table).
	IngestRecords int64
	// EmbedDims is the length of the vectors of the fake embedding model.
	EmbedDims int
	// MeaningMaxRecords: search by meaning is measured only for tables up to
	// this many records (default 1,000,000): the vectors of every record are
	// made and stored.
	MeaningMaxRecords int64
	// Meaning switches the operations of search by meaning on: the database
	// has pgvector.
	Meaning bool
	// Drill is the command line of the restore drill (deskdb backup verify
	// --restore), with its environment; nil skips it.
	Drill *DrillOptions
	// HeavyTimeout bounds the wait for one heavy job (default 3 hours).
	HeavyTimeout time.Duration
}

// DrillOptions says how to run the restore drill on an archive.
type DrillOptions struct {
	Bin     string
	Environ []string
}

func (h *Harness) heavyTimeout() time.Duration {
	if h.opt.M7.HeavyTimeout > 0 {
		return h.opt.M7.HeavyTimeout
	}
	return 3 * time.Hour
}

// pace is the time between two requests of the probes that run next to a job:
// a fifth of the token's rate limit.
func (h *Harness) pace() time.Duration {
	if h.opt.M7.Profile == "pi" {
		return 1500 * time.Millisecond
	}
	return 300 * time.Millisecond
}

// getJSON is a GET with the token that decodes the answer.
func (h *Harness) getJSON(ctx context.Context, path string, out any, want ...int) error {
	return h.sendJSON(ctx, http.MethodGet, path, nil, out, want...)
}

// sendJSON sends a request with the token and decodes the JSON answer (when
// out is not nil).
func (h *Harness) sendJSON(ctx context.Context, method, path string, body, out any, want ...int) error {
	a, err := h.call(ctx, method, path, body, want...)
	if err != nil {
		return err
	}
	if out != nil && len(a.body) > 0 {
		if err := json.Unmarshal(a.body, out); err != nil {
			return fmt.Errorf("%s %s: read the answer: %w", method, path, err)
		}
	}
	return nil
}

// adminJSON is sendJSON with the session of the admin.
func (h *Harness) adminJSON(ctx context.Context, method, path string, body, out any, want ...int) error {
	if err := h.ensureSession(ctx); err != nil {
		return err
	}
	a, err := h.do(ctx, h.session, method, path, body, false)
	if err != nil {
		return err
	}
	if err := checkStatus(method, path, a, want); err != nil {
		return err
	}
	if out != nil && len(a.body) > 0 {
		if err := json.Unmarshal(a.body, out); err != nil {
			return fmt.Errorf("%s %s: read the answer: %w", method, path, err)
		}
	}
	return nil
}

var sessionOnce struct {
	sync.Mutex
	ok bool
}

// ensureSession signs the admin in once.
func (h *Harness) ensureSession(ctx context.Context) error {
	sessionOnce.Lock()
	defer sessionOnce.Unlock()
	if sessionOnce.ok {
		return nil
	}
	if err := h.signIn(ctx); err != nil {
		return err
	}
	sessionOnce.ok = true
	return nil
}

// poll calls f every interval until it says it is done or the time is up.
func poll(ctx context.Context, every, limit time.Duration, f func() (bool, error)) error {
	deadline := time.Now().Add(limit)
	for {
		done, err := f()
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("not done after %s", limit)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(every):
		}
	}
}

// queueJob adds a job row, as DeskDB's own scheduler does for the kinds that
// run on a timer.
func (h *Harness) queueJob(ctx context.Context, kind string) error {
	if h.opt.M7.DB == nil {
		return errors.New("this operation needs the database (the harness has no pool)")
	}
	_, err := h.opt.M7.DB.Exec(ctx, `
		INSERT INTO deskdb.jobs (id, kind, payload, max_attempts, run_at, priority)
		VALUES (uuidv7(), $1, '{}'::jsonb, 1, now(), 0)`, kind)
	return err
}

// rssWatch samples the server's memory until stop is called, which returns
// the level before and the highest level.
func (h *Harness) rssWatch() (stop func() (start, peak float64)) {
	pid := h.pid()
	if pid <= 0 {
		return func() (float64, float64) { return 0, 0 }
	}
	start := statusKB(pid, "VmRSS:") / 1024
	peak, stopSampler := sampleRSS(pid)
	return func() (float64, float64) {
		stopSampler()
		return start, *peak
	}
}

// timed runs f and returns how long it took in milliseconds, not counting the
// time spent waiting for the rate limit.
func (h *Harness) timed(f func() error) (float64, error) {
	t0, w0 := time.Now(), h.waited.Load()
	err := f()
	return float64((time.Since(t0) - time.Duration(h.waited.Load()-w0)).Microseconds()) / 1000, err
}

// ------------------------------------------------------------------ probes

// probe is an interactive request that runs next to a heavy job.
type probe struct {
	name string
	run  func(ctx context.Context) error
}

// probes are the interactive operations of the bounds: the first page, a
// record by id, the count, and on a time series a range of time.
func (h *Harness) probes(byID bool) []probe {
	ps := []probe{{"first page", func(ctx context.Context) error {
		_, err := h.query(ctx, map[string]any{})
		return err
	}}}
	if byID && h.m.Plan.ByID != "" {
		ps = append(ps, probe{"record by id", func(ctx context.Context) error {
			_, err := h.call(ctx, http.MethodGet, h.tablePath("/records/"+h.m.Plan.ByID), nil)
			return err
		}})
	}
	ps = append(ps, probe{"count", func(ctx context.Context) error {
		_, err := h.query(ctx, map[string]any{"limit": 1, "includeCount": true})
		return err
	}})
	if ts := h.m.Plan.TimeSeries; ts != nil {
		ps = append(ps, probe{"time range", func(ctx context.Context) error {
			_, err := h.query(ctx, map[string]any{"filter": h.dayFilter(ts.Day, time.Hour)})
			return err
		}})
	}
	return ps
}

// idleMedians measures each probe a few times before a job starts.
func (h *Harness) idleMedians(ctx context.Context, ps []probe) map[string]float64 {
	out := map[string]float64{}
	for _, p := range ps {
		var times []float64
		for range 5 {
			if ms, err := h.timed(func() error { return p.run(ctx) }); err == nil {
				times = append(times, ms)
			}
		}
		sort.Float64s(times)
		out[p.name] = percentile(times, 0.5)
	}
	return out
}

// nextToJob runs a heavy job and, while it runs, the probes in turn, one
// request at a time at the pace of the profile. start begins the job and
// returns what waits for its end. The answer holds one result for the job
// (its duration, the server's memory) and one for each probe: the median of
// its requests during the job, with the median before it in the note.
func (h *Harness) nextToJob(ctx context.Context, job, detail string, ps []probe, start func(ctx context.Context) (wait func(ctx context.Context) error, err error)) ([]Result, error) {
	idle := h.idleMedians(ctx, ps)
	stop := h.rssWatch()
	t0 := time.Now()
	wait, err := start(ctx)
	if err != nil {
		stop()
		return []Result{{Op: "heavy/" + job, Detail: detail, Status: "failed", Error: err.Error()}}, nil
	}
	done := make(chan error, 1)
	go func() { done <- wait(ctx) }()
	during := map[string][]float64{}
	failed := map[string]string{}
	var jobErr error
	pace := h.pace()
loop:
	for {
		for _, p := range ps {
			select {
			case jobErr = <-done:
				break loop
			case <-ctx.Done():
				jobErr = ctx.Err()
				break loop
			default:
			}
			ms, err := h.timed(func() error { return p.run(ctx) })
			if err != nil {
				failed[p.name] = err.Error()
			} else {
				during[p.name] = append(during[p.name], ms)
			}
			select {
			case jobErr = <-done:
				break loop
			case <-ctx.Done():
				jobErr = ctx.Err()
				break loop
			case <-time.After(pace):
			}
		}
	}
	took := time.Since(t0)
	rssStart, rssPeak := stop()
	res := Result{Op: "heavy/" + job, Detail: detail, Status: "ok", Runs: 1, MedianMs: float64(took.Milliseconds()), P95Ms: float64(took.Milliseconds()),
		MinMs: float64(took.Milliseconds()), MaxMs: float64(took.Milliseconds()), StartRSSMB: rssStart, PeakRSSMB: rssPeak}
	if jobErr != nil {
		res.Status, res.Error = "failed", jobErr.Error()
	}
	out := []Result{res}
	for _, p := range ps {
		r := Result{Op: "heavy/" + job + "/" + p.name, Status: "ok"}
		times := during[p.name]
		switch {
		case len(times) == 0 && failed[p.name] != "":
			r.Status, r.Error = "failed", failed[p.name]
		case len(times) == 0:
			r.Status, r.Error = "skipped", "the job ended before the request ran"
		default:
			sort.Float64s(times)
			r.Runs, r.MinMs, r.MaxMs = len(times), times[0], times[len(times)-1]
			r.MedianMs, r.P95Ms = percentile(times, 0.5), percentile(times, 0.95)
			r.Detail = fmt.Sprintf("%.0f ms before the job, while it ran %s (%d requests)", idle[p.name], took.Round(time.Second), len(times))
			if failed[p.name] != "" {
				r.Detail += "; some failed: " + oneLine(failed[p.name])
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// heavyDone waits until no heavy job of the kinds is queued or running for a
// table, and fails when one that started after since failed.
func (h *Harness) heavyDone(ctx context.Context, tableID string, since time.Time, kinds ...string) error {
	if h.opt.M7.DB == nil {
		return errors.New("needs the database")
	}
	time.Sleep(2 * time.Second) // the job row is written a moment after the request
	return poll(ctx, 2*time.Second, h.heavyTimeout(), func() (bool, error) {
		var busy int
		var failure *string
		err := h.opt.M7.DB.QueryRow(ctx, `
			SELECT count(*) FILTER (WHERE state IN ('queued', 'running')),
			       max(error) FILTER (WHERE state IN ('failed', 'cancelled'))
			FROM deskdb.heavy_jobs WHERE table_id = $1::uuid AND kind = ANY($2) AND created_at >= $3`, tableID, kinds, since).Scan(&busy, &failure)
		if err != nil {
			return false, err
		}
		if failure != nil {
			return false, fmt.Errorf("a heavy job failed: %s", *failure)
		}
		return busy == 0, nil
	})
}

// multi is an operation that makes its own results.
func (h *Harness) multi(name, detail string, run func(ctx context.Context) ([]Result, error)) op {
	return op{name: name, detail: detail, once: true, multi: run}
}

func clean(s string) string { return strings.Join(strings.Fields(s), " ") }

// SetInstanceSetting changes an instance setting through the admin API.
func (h *Harness) SetInstanceSetting(ctx context.Context, key string, value any) error {
	return h.adminJSON(ctx, http.MethodPatch, "/api/v1/admin/settings", map[string]any{"values": map[string]any{key: value}}, nil, 200)
}
