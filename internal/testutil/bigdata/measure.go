package bigdata

import (
	"context"
	"errors"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/records"
)

// op is one measured operation.
type op struct {
	name   string
	detail string
	// once marks an operation that changes a lot or takes long: it runs one
	// time.
	once bool
	run  func(ctx context.Context) (int64, error)
	// rssOf says that the operation measures the memory of a process of its
	// own (a restore) instead of the server's: it reports the peak through
	// runRSS, which replaces run.
	rssOf  string
	runRSS func(ctx context.Context) (bytes int64, peakMB float64, err error)
	// multi makes its own results (one or several): the heavy jobs next to
	// interactive requests, ingest. Nothing else of the op is used.
	multi func(ctx context.Context) ([]Result, error)
	// locks watches the locks PostgreSQL's sessions hold while it runs.
	locks bool
}

// execute runs the operation once; the second result is the peak memory of
// the process it measured itself, if it does.
func (o op) execute(ctx context.Context) (int64, float64, error) {
	if o.runRSS != nil {
		return o.runRSS(ctx)
	}
	n, err := o.run(ctx)
	return n, 0, err
}

// refusal says why the server turned a request down on purpose, or is empty
// for any other failure: the server did its job (the list timeout of the
// large-table mode, the time limit of a walk), so the request is reported as
// refused and not counted as a failure.
func refusal(err error) string {
	var se *statusError
	if !errors.As(err, &se) {
		return ""
	}
	switch {
	case se.Status == 503 && se.ProblemType == records.ProblemTypeSlowList:
		return "refused by the list timeout (503 slow-list): this list is too slow on a table of this size"
	case se.Status == 422 && strings.HasSuffix(se.Path, "/traverse") && strings.Contains(se.Detail, "was stopped"):
		return "refused by the walk's time limit (422): this walk is too slow on this machine"
	}
	return ""
}

// measure runs an operation and sees to the timing and the memory.
func (h *Harness) measure(ctx context.Context, o op) Result {
	res := Result{Op: o.name, Detail: o.detail, Status: "ok", RSSOf: o.rssOf}
	pid := h.pid()
	startPID := pid
	if o.rssOf != "" {
		pid = 0 // sampled by the operation itself
	}
	var peak *float64
	var start float64
	var stopSampler func()
	if pid > 0 {
		start = statusKB(pid, "VmRSS:") / 1024
		res.StartRSSMB = start
		peak, stopSampler = sampleRSS(pid)
	}
	var stopLocks func() string
	if o.locks {
		stopLocks = h.watchLocks(ctx)
	}
	var times []float64
	var peakRSS float64
	runs := h.opt.Repeats
	if o.once {
		runs = 1
	}
	for i := 0; i < runs; i++ {
		t0, w0 := time.Now(), h.waited.Load()
		n, rss, err := o.execute(ctx)
		peakRSS = max(peakRSS, rss)
		elapsed := time.Since(t0) - time.Duration(h.waited.Load()-w0)
		if err != nil {
			res.Status, res.Error = "failed", err.Error()
			if why := refusal(err); why != "" {
				res.Status, res.Error = "refused", why
			}
			break
		}
		if now := h.pid(); startPID > 0 && now != startPID && o.rssOf == "" {
			res.Status, res.Error = "failed", "the server process was replaced while the operation ran: it was killed (out of memory?) and restarted"
			break
		}
		if n > res.Bytes {
			res.Bytes = n
		}
		times = append(times, float64(elapsed.Microseconds())/1000)
		if elapsed > h.opt.SlowAfter && i == 0 {
			break // a slow operation is measured once
		}
	}
	if stopSampler != nil {
		stopSampler()
		res.PeakRSSMB = *peak
	}
	if res.Status == "failed" && o.rssOf == "" && startPID > 0 && ctx.Err() == nil {
		// A server that was killed is started again by its supervisor; the next
		// operation needs it.
		if h.pid() != startPID {
			res.Error = "the server process was killed during the operation (out of memory?) and restarted; " + res.Error
		}
		if !h.waitHealthy(ctx) {
			res.Error += "; the server did not come back"
		}
	}
	if o.rssOf != "" {
		res.PeakRSSMB = peakRSS
	}
	if stopLocks != nil {
		if text := stopLocks(); text != "" {
			res.Detail = strings.TrimSpace(res.Detail + "; " + text)
		}
	}
	res.Runs = len(times)
	if len(times) > 0 {
		sort.Float64s(times)
		res.MinMs, res.MaxMs = times[0], times[len(times)-1]
		res.MedianMs = percentile(times, 0.5)
		res.P95Ms = percentile(times, 0.95)
	}
	return res
}

// percentile of sorted values, by nearest rank.
func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(p*float64(len(sorted))+0.9999999) - 1
	return sorted[min(max(rank, 0), len(sorted)-1)]
}

// statusKB reads a line of /proc/<pid>/status in kilobytes (0 elsewhere).
func statusKB(pid int, key string) float64 {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if rest, ok := strings.CutPrefix(line, key); ok {
			f := strings.Fields(rest)
			if len(f) > 0 {
				kb, _ := strconv.ParseFloat(f[0], 64)
				return kb
			}
		}
	}
	return 0
}

// sampleRSS watches the resident memory of a process every 20 ms until stop
// is called; the returned pointer holds the highest value in megabytes.
func sampleRSS(pid int) (*float64, func()) {
	peak := new(float64)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			if v := statusKB(pid, "VmRSS:") / 1024; v > *peak {
				*peak = v
			}
			select {
			case <-stop:
				return
			case <-tick.C:
			}
		}
	}()
	return peak, func() { close(stop); <-done }
}
