package bigdata

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Delogon/deskdb/internal/api"
)

// HarnessOptions says what the harness measures and how.
type HarnessOptions struct {
	// URL is the address of the running server, Origin the public origin it
	// was configured with (requests that use the session cookie carry it).
	URL    string
	Origin string
	// PID is the process of the server, whose resident memory is sampled
	// during every operation (Linux). Zero: no memory column. PIDFile names a
	// file that holds the pid instead, read again before every operation: a
	// supervisor that restarts a server killed for memory writes the new one.
	PID     int
	PIDFile string
	// Repeats is how often a fast operation runs; the slow ones (more than
	// SlowAfter) run once. Zero means 7.
	Repeats   int
	SlowAfter time.Duration
	// PageSize is the size of the pages listed. Zero means 100.
	PageSize int
	// Timeout bounds one request. Zero means 30 minutes.
	Timeout time.Duration
	// Only runs the operations whose name starts with one of these.
	Only []string
	// Skip skips the operations whose name starts with one of these.
	Skip []string
	// Backup describes how to measure restore (see BackupOptions); nil skips
	// restore, and the backup through the API still runs unless skipped.
	Restore *RestoreOptions
	// Info is free text for the report (machine, profile, versions).
	Info map[string]string
	Log  func(format string, args ...any)
	// M7 is what the operations of M7 (m7_*.go) may use besides the API.
	M7 M7Options
}

// RestoreOptions says how to measure `deskdb restore`: restoring runs in a
// process of its own, into another, empty database (the one the server uses
// stays as it is).
type RestoreOptions struct {
	// Bin is the deskdb binary, Environ the environment of the command
	// (DESKDB_OWNER_DATABASE_URL pointing at the empty database, and what the
	// binary needs), Args extra arguments such as --skip-attachments.
	Bin     string
	Environ []string
	Args    []string
	// Reset is called before each restore and has to leave an empty database.
	Reset func(ctx context.Context) error
}

// Result is the measurement of one operation.
type Result struct {
	Op     string `json:"op"`
	Detail string `json:"detail,omitempty"`
	// Status is ok, failed or skipped.
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
	Runs   int    `json:"runs"`
	// Times are in milliseconds.
	MedianMs float64 `json:"medianMs"`
	P95Ms    float64 `json:"p95Ms"`
	MinMs    float64 `json:"minMs"`
	MaxMs    float64 `json:"maxMs"`
	// PeakRSSMB is the highest resident memory of the server seen during the
	// operation, StartRSSMB what it held before. A restore's memory is that of
	// the restore process (RSSOf says which process).
	PeakRSSMB  float64 `json:"peakRssMb,omitempty"`
	StartRSSMB float64 `json:"startRssMb,omitempty"`
	RSSOf      string  `json:"rssOf,omitempty"`
	// Bytes is the size of the answer, or of the archive for a backup.
	Bytes int64 `json:"bytes,omitempty"`
	// PerSecond is the rate of an operation that moves records (ingest).
	PerSecond float64 `json:"perSecond,omitempty"`
}

// Report is what the harness returns.
type Report struct {
	Started  time.Time         `json:"started"`
	Finished time.Time         `json:"finished"`
	Shape    Shape             `json:"shape"`
	Records  int64             `json:"records"`
	Main     string            `json:"mainTable"`
	Info     map[string]string `json:"info"`
	Machine  Machine           `json:"machine"`
	Results  []Result          `json:"results"`
	// ServerPeakRSSMB is the server's own peak (VmHWM) at the end.
	ServerPeakRSSMB float64 `json:"serverPeakRssMb,omitempty"`
}

// Machine is where the harness ran.
type Machine struct {
	OS, Arch string
	CPUs     int
	MemoryMB int
}

func machine() Machine {
	m := Machine{OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU()}
	if raw, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			if rest, ok := strings.CutPrefix(line, "MemTotal:"); ok {
				kb, _ := strconv.Atoi(strings.Fields(rest)[0])
				m.MemoryMB = kb / 1024
			}
		}
	}
	return m
}

// Harness runs the operations.
type Harness struct {
	opt  HarnessOptions
	m    *Manifest
	main TableInfo
	api  *http.Client
	// session is the client signed in with a password, for the admin
	// operations that a token cannot do.
	session *http.Client

	mu       sync.Mutex
	inserted []string // ids of the records the insert operations made
	// waited is the time spent waiting for the rate limit (429), which does
	// not count as the time of an operation.
	waited atomic.Int64
}

// NewHarness prepares a run against the server described by the manifest.
func NewHarness(m *Manifest, opt HarnessOptions) (*Harness, error) {
	main, ok := m.MainTable()
	if !ok {
		return nil, fmt.Errorf("the manifest has no table %q", m.Main)
	}
	if opt.Repeats <= 0 {
		opt.Repeats = 7
	}
	if opt.SlowAfter <= 0 {
		opt.SlowAfter = 3 * time.Second
	}
	if opt.PageSize <= 0 {
		opt.PageSize = 100
	}
	if opt.Timeout <= 0 {
		opt.Timeout = 30 * time.Minute
	}
	if opt.Origin == "" {
		opt.Origin = opt.URL
	}
	jar, _ := cookiejar.New(nil)
	return &Harness{
		opt: opt, m: m, main: main,
		api:     &http.Client{Timeout: opt.Timeout},
		session: &http.Client{Timeout: opt.Timeout, Jar: jar},
	}, nil
}

// pid is the process of the server now.
func (h *Harness) pid() int {
	if h.opt.PIDFile != "" {
		if raw, err := os.ReadFile(h.opt.PIDFile); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil {
				return n
			}
		}
	}
	return h.opt.PID
}

// waitHealthy waits until the server answers its health check, for after a
// restart.
func (h *Harness) waitHealthy(ctx context.Context) bool {
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		if a, err := h.do(ctx, h.api, http.MethodGet, "/healthz", nil, false); err == nil && a.status == 200 {
			return true
		}
		time.Sleep(time.Second)
	}
	return false
}

func (h *Harness) logf(format string, args ...any) {
	if h.opt.Log != nil {
		h.opt.Log(format, args...)
	}
}

// answer is what a request returned.
type answer struct {
	status     int
	retryAfter int
	body       []byte
	bytes      int64
}

// do sends a request. With discard the body is counted and thrown away (an
// export is as big as the table). The session client is used for admin calls.
func (h *Harness) do(ctx context.Context, client *http.Client, method, path string, body any, discard bool) (answer, error) {
	var in io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return answer{}, err
		}
		in = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, h.opt.URL+path, in)
	if err != nil {
		return answer{}, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if client == h.session {
		req.Header.Set("Origin", h.opt.Origin)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	} else {
		req.Header.Set("Authorization", "Bearer "+h.m.Token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return answer{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	a := answer{status: resp.StatusCode}
	a.retryAfter, _ = strconv.Atoi(resp.Header.Get("Retry-After"))
	if discard && resp.StatusCode < 300 {
		a.bytes, err = io.Copy(io.Discard, resp.Body)
		return a, err
	}
	a.body, err = io.ReadAll(resp.Body)
	a.bytes = int64(len(a.body))
	return a, err
}

// call is do with the token and a check of the status.
func (h *Harness) call(ctx context.Context, method, path string, body any, want ...int) (answer, error) {
	for {
		a, err := h.do(ctx, h.api, method, path, body, false)
		if err != nil {
			return a, err
		}
		if a.status == http.StatusTooManyRequests {
			// The rate limit of the token: wait as long as the server says,
			// and do not count the wait.
			wait := time.Duration(a.retryAfter) * time.Second
			if wait <= 0 || wait > time.Minute {
				wait = 5 * time.Second
			}
			h.waited.Add(int64(wait))
			select {
			case <-ctx.Done():
				return a, ctx.Err()
			case <-time.After(wait):
			}
			continue
		}
		return a, checkStatus(method, path, a, want)
	}
}

func checkStatus(method, path string, a answer, want []int) error {
	if len(want) == 0 {
		want = []int{200, 201, 202}
	}
	for _, w := range want {
		if a.status == w {
			return nil
		}
	}
	text := string(a.body)
	if len(text) > 300 {
		text = text[:300]
	}
	return fmt.Errorf("%s %s: status %d: %s", method, path, a.status, text)
}

// op is one measured operation.
type op struct {
	name   string
	detail string
	// once marks an operation that changes a lot or takes long: it runs one
	// time.
	once bool
	run  func(ctx context.Context) (int64, error)
	// rssOf and sampler replace the server as the process whose memory is
	// measured (a restore).
	rssOf string
	// multi makes its own results (one or several): the heavy jobs next to
	// interactive requests, ingest. Nothing else of the op is used.
	multi func(ctx context.Context) ([]Result, error)
	// locks watches the locks PostgreSQL's sessions hold while it runs.
	locks bool
}

func (h *Harness) wanted(name string) bool {
	for _, s := range h.opt.Skip {
		if strings.HasPrefix(name, s) {
			return false
		}
	}
	if len(h.opt.Only) == 0 {
		return true
	}
	for _, s := range h.opt.Only {
		if strings.HasPrefix(name, s) {
			return true
		}
	}
	return false
}

// Run executes the operations in a fixed order and returns the report.
func (h *Harness) Run(ctx context.Context) (*Report, error) {
	rep := &Report{
		Started: time.Now().UTC(), Shape: h.m.Shape, Records: h.m.Records, Main: h.m.Main,
		Info: h.opt.Info, Machine: machine(),
	}
	h.describeDatabase(ctx, rep)
	defer h.Close()
	for _, o := range h.operations() {
		if !h.wanted(o.name) {
			continue
		}
		h.logf("%-28s %s", o.name, o.detail)
		if o.multi != nil {
			results, err := o.multi(ctx)
			if err != nil {
				results = append(results, Result{Op: o.name, Detail: o.detail, Status: "failed", Error: err.Error()})
			}
			for _, r := range results {
				h.logf("    -> %s %s median %.1f ms %s", r.Op, r.Status, r.MedianMs, r.Error)
			}
			rep.Results = append(rep.Results, results...)
			if ctx.Err() != nil {
				break
			}
			continue
		}
		res := h.measure(ctx, o)
		h.logf("    -> %s median %.1f ms, p95 %.1f ms, peak %.0f MB %s", res.Status, res.MedianMs, res.P95Ms, res.PeakRSSMB, res.Error)
		rep.Results = append(rep.Results, res)
		if ctx.Err() != nil {
			break
		}
	}
	if pid := h.pid(); pid > 0 {
		rep.ServerPeakRSSMB = statusKB(pid, "VmHWM:") / 1024
	}
	rep.Finished = time.Now().UTC()
	return rep, ctx.Err()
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
	runs := h.opt.Repeats
	if o.once {
		runs = 1
	}
	for i := 0; i < runs; i++ {
		t0, w0 := time.Now(), h.waited.Load()
		n, err := o.run(ctx)
		elapsed := time.Since(t0) - time.Duration(h.waited.Load()-w0)
		if err != nil {
			res.Status, res.Error = "failed", err.Error()
			if strings.Contains(err.Error(), "status 503") && strings.Contains(err.Error(), "slow-list") {
				// The list timeout of the large-table mode (D08) did its job: the
				// request is reported, not counted as a failure.
				res.Status, res.Error = "refused", "refused by the list timeout (503 slow-list): this list is too slow on a table of this size"
			}
			if strings.Contains(err.Error(), "/traverse: status 422") && strings.Contains(err.Error(), "was stopped") {
				// The walk's own time limit (D05) did its job: reported as
				// refused, with the reason, not counted as a failure.
				res.Status, res.Error = "refused", "refused by the walk's time limit (422): this walk is too slow on this machine"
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
		restoreRSS.Lock()
		res.PeakRSSMB = restoreRSS.mb
		restoreRSS.Unlock()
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

// ----------------------------------------------------------- the operations

func (h *Harness) tablePath(suffix string) string { return "/api/v1/tables/" + h.main.ID + suffix }

func (h *Harness) query(ctx context.Context, q map[string]any) (answer, error) {
	if _, ok := q["limit"]; !ok {
		q["limit"] = h.opt.PageSize
	}
	return h.call(ctx, http.MethodPost, h.tablePath("/records/query"), q)
}

func (h *Harness) operations() []op {
	var ops []op
	add := func(o op) { ops = append(ops, o) }
	listing := func(name, detail string, q map[string]any) op {
		return op{name: name, detail: detail, run: func(ctx context.Context) (int64, error) {
			a, err := h.query(ctx, cloneMap(q))
			return a.bytes, err
		}}
	}

	// Lists: the first page and a page in the middle, for the default order
	// and for three sorts. The middle page continues after a cursor made from
	// the data (SortPlan.Cursor), the way a client that scrolled halfway has.
	add(listing("list/default/first", "first page, default order", map[string]any{}))
	if mid := h.defaultMiddleCursor(); mid != "" {
		add(listing("list/default/deep", "page at the middle of the table, default order", map[string]any{"cursor": mid}))
	}
	for _, s := range h.m.Plan.Sorts {
		sorts := []map[string]string{{"fieldId": s.FieldID, "direction": s.Direction}}
		add(listing("list/"+s.Name+"/first", "first page sorted by "+s.Name, map[string]any{"sorts": sorts}))
		if s.Cursor != "" {
			add(listing("list/"+s.Name+"/deep", "page at the middle of the table sorted by "+s.Name, map[string]any{"sorts": sorts, "cursor": s.Cursor}))
		}
	}
	for _, f := range h.m.Plan.Filters {
		add(listing("filter/"+f.Name, "first page, filter matching "+f.Selectivity, map[string]any{"filter": f.Filter}))
	}
	add(op{name: "count/all", detail: "total of the table (includeCount)", run: func(ctx context.Context) (int64, error) {
		a, err := h.query(ctx, map[string]any{"limit": 1, "includeCount": true})
		return a.bytes, err
	}})
	for _, f := range h.m.Plan.Filters {
		add(op{name: "count/" + f.Name, detail: "total under a filter matching " + f.Selectivity, run: func(ctx context.Context) (int64, error) {
			a, err := h.query(ctx, map[string]any{"limit": 1, "includeCount": true, "filter": f.Filter})
			return a.bytes, err
		}})
	}
	for _, s := range h.m.Plan.Searches {
		text := s.Text
		add(op{name: "search/table/" + s.Name, detail: "search of the table's grid for " + strconv.Quote(text), run: func(ctx context.Context) (int64, error) {
			a, err := h.query(ctx, map[string]any{"search": text})
			return a.bytes, err
		}})
		add(op{name: "search/base/" + s.Name, detail: "search of the base for " + strconv.Quote(text), run: func(ctx context.Context) (int64, error) {
			a, err := h.call(ctx, http.MethodGet, "/api/v1/bases/"+h.m.BaseID+"/search?limit=20&q="+url.QueryEscape(text), nil)
			return a.bytes, err
		}})
	}
	add(op{name: "aggregate/groups", detail: "records grouped by a select, one field summed", run: func(ctx context.Context) (int64, error) {
		a, err := h.call(ctx, http.MethodPost, h.tablePath("/records/groups"), map[string]any{
			"groupFields": h.m.Plan.GroupFields, "summaryFields": h.m.Plan.SummaryFields,
		})
		return a.bytes, err
	}})
	add(op{name: "aggregate/summary", detail: "column summary of the grid's footer", run: func(ctx context.Context) (int64, error) {
		a, err := h.call(ctx, http.MethodPost, h.tablePath("/records/summaries"), map[string]any{"columns": h.m.Plan.Summary})
		return a.bytes, err
	}})

	// Writes. The harness changes only the records it made itself and removes
	// them again.
	add(op{name: "write/insert", detail: "one record", run: func(ctx context.Context) (int64, error) {
		ids, n, err := h.insert(ctx, 1)
		h.keep(ids)
		return n, err
	}})
	add(op{name: "write/insert batch", detail: "500 records in one request", run: func(ctx context.Context) (int64, error) {
		ids, n, err := h.insert(ctx, 500)
		h.keep(ids)
		return n, err
	}})
	add(op{name: "write/update", detail: "one record", run: func(ctx context.Context) (int64, error) {
		return h.update(ctx, 1)
	}})
	add(op{name: "write/update batch", detail: "100 records in one request", run: func(ctx context.Context) (int64, error) {
		return h.update(ctx, 100)
	}})
	add(op{name: "write/delete", detail: "one record (to the trash)", run: func(ctx context.Context) (int64, error) {
		return h.delete(ctx, 1)
	}})
	add(op{name: "write/delete batch", detail: "all records the harness made", once: true, run: func(ctx context.Context) (int64, error) {
		return h.delete(ctx, -1)
	}})

	if h.m.Plan.ByID != "" {
		add(op{name: "record/by id", detail: "one record, by its id", run: func(ctx context.Context) (int64, error) {
			a, err := h.call(ctx, http.MethodGet, h.tablePath("/records/"+h.m.Plan.ByID), nil)
			return a.bytes, err
		}})
	}

	add(op{name: "export/csv", detail: "the whole table as CSV", once: true, run: func(ctx context.Context) (int64, error) {
		var a answer
		for {
			var err error
			a, err = h.do(ctx, h.api, http.MethodPost, h.tablePath("/export"), map[string]any{"format": "csv"}, true)
			if err != nil {
				return 0, err
			}
			if a.status != http.StatusTooManyRequests {
				break
			}
			// The token's rate limit, spent by the operations before: wait it out.
			wait := time.Duration(a.retryAfter) * time.Second
			if wait <= 0 || wait > time.Minute {
				wait = 5 * time.Second
			}
			h.waited.Add(int64(wait))
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-time.After(wait):
			}
		}
		return a.bytes, checkStatus("POST", "export", a, nil)
	}})
	// The operations of M7 that leave the table as it is.
	for _, o := range h.m7Ops() {
		add(o)
	}
	add(op{name: "snapshot/take", detail: "a snapshot of the base, until it is done", once: true, locks: true, run: h.snapshot})
	add(op{name: "backup/run", detail: "an instance backup through the admin API, until it is done", once: true, locks: true, run: h.backup})
	if h.opt.Restore != nil {
		add(op{name: "restore/run", detail: "deskdb restore of that archive into an empty database", once: true, rssOf: "deskdb restore process", locks: true, run: h.restore})
	}
	if h.opt.M7.Drill != nil {
		add(op{name: "drill/restore", detail: "the restore drill of the backup (deskdb backup verify --restore): a scratch database, row counts, no extra checks", once: true, locks: true, run: h.drill})
	}
	// What changes or removes records runs after the backups, which measure
	// the table whole.
	for _, o := range h.m7Late() {
		add(o)
	}
	if h.opt.PIDFile != "" {
		add(h.multi("memory/idle", "the server is stopped and started again (the supervisor does that); its memory ten seconds after it is healthy, with every table of the run present", h.idleMemory))
	}
	return ops
}

func cloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	return out
}

// defaultMiddleCursor is the cursor of the default order (by id) at the
// middle of the table: no sort key, the id of the record there. The ids of
// the generated records are a function of their index.
func (h *Harness) defaultMiddleCursor() string {
	if h.m.Plan.MidID != "" {
		// A time series is listed newest first, by its id: one sort key, whose
		// value the server does not read.
		raw, _ := json.Marshal(map[string]any{"k": []any{nil}, "id": h.m.Plan.MidID})
		return b64(raw)
	}
	salt, ok := mainSalt(h.m)
	if !ok {
		return ""
	}
	raw, _ := json.Marshal(map[string]any{"k": []string{}, "id": idString(h.m.Seed, salt, h.main.Records/2)})
	return b64(raw)
}

func mainSalt(m *Manifest) (uint64, bool) {
	switch m.Shape {
	case Orders:
		return saltOrders, true
	case Readings:
		return saltReadings, true
	case Organisation:
		return saltNodes, true
	case Articles:
		return saltArticles, true
	case Events:
		return saltEvents, true
	}
	return 0, false
}

func (h *Harness) keep(ids []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.inserted = append(h.inserted, ids...)
}

// take removes up to n of the ids the harness inserted (all for n < 0).
func (h *Harness) take(n int) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if n < 0 || n > len(h.inserted) {
		n = len(h.inserted)
	}
	out := h.inserted[len(h.inserted)-n:]
	h.inserted = h.inserted[:len(h.inserted)-n]
	return out
}

func (h *Harness) peek(n int) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if n > len(h.inserted) {
		n = len(h.inserted)
	}
	return append([]string(nil), h.inserted[len(h.inserted)-n:]...)
}

func (h *Harness) insert(ctx context.Context, n int) ([]string, int64, error) {
	records := make([]map[string]any, n)
	for i := range records {
		records[i] = map[string]any{"values": h.m.Plan.Insert}
	}
	a, err := h.call(ctx, http.MethodPost, h.tablePath("/records"), map[string]any{"records": records}, 201)
	if err != nil {
		return nil, a.bytes, err
	}
	var created []api.Record
	if err := json.Unmarshal(a.body, &created); err != nil {
		return nil, a.bytes, fmt.Errorf("read the created records: %w", err)
	}
	ids := make([]string, len(created))
	for i, r := range created {
		ids[i] = r.ID.String()
	}
	return ids, a.bytes, nil
}

func (h *Harness) update(ctx context.Context, n int) (int64, error) {
	ids := h.peek(n)
	if len(ids) == 0 {
		return 0, errors.New("nothing to update: the inserts did not run")
	}
	records := make([]map[string]any, len(ids))
	for i, id := range ids {
		records[i] = map[string]any{"id": id, "values": h.m.Plan.Update}
	}
	a, err := h.call(ctx, http.MethodPatch, h.tablePath("/records"), map[string]any{"records": records})
	return a.bytes, err
}

func (h *Harness) delete(ctx context.Context, n int) (int64, error) {
	ids := h.take(n)
	if len(ids) == 0 {
		return 0, errors.New("nothing to delete: the inserts did not run")
	}
	var total int64
	for len(ids) > 0 {
		chunk := ids[:min(len(ids), 5000)]
		ids = ids[len(chunk):]
		a, err := h.call(ctx, http.MethodPost, h.tablePath("/records/delete"), map[string]any{"ids": chunk})
		total += a.bytes
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

func (h *Harness) snapshot(ctx context.Context) (int64, error) {
	a, err := h.call(ctx, http.MethodPost, "/api/v1/bases/"+h.m.BaseID+"/snapshots", map[string]any{"name": "scale " + time.Now().Format("150405")}, 202)
	if err != nil {
		return 0, err
	}
	var run snapshotRun
	if err := json.Unmarshal(a.body, &run); err != nil {
		return 0, err
	}
	for {
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
		a, err := h.call(ctx, http.MethodGet, "/api/v1/snapshot-runs/"+run.ID, nil)
		if err != nil {
			return 0, err
		}
		if err := json.Unmarshal(a.body, &run); err != nil {
			return 0, err
		}
		switch run.State {
		case "done":
			// Remove it again: a snapshot of 10 million records is as big as
			// the table.
			if run.SnapshotID != "" {
				_, _ = h.call(ctx, http.MethodDelete, "/api/v1/snapshots/"+run.SnapshotID, nil, 200, 204)
			}
			return 0, nil
		case "failed":
			return 0, fmt.Errorf("the snapshot failed: %s", run.Error)
		}
	}
}

// signIn opens the session the admin operations use.
func (h *Harness) signIn(ctx context.Context) error {
	if h.m.Email == "" {
		return errors.New("the manifest has no account")
	}
	a, err := h.do(ctx, h.session, http.MethodPost, "/api/v1/auth/sign-in", map[string]string{"email": h.m.Email, "password": h.m.Password}, false)
	if err != nil {
		return err
	}
	return checkStatus("POST", "/api/v1/auth/sign-in", a, []int{200})
}

type snapshotRun struct {
	ID         string `json:"id"`
	State      string `json:"state"`
	Error      string `json:"error"`
	SnapshotID string `json:"snapshotId"`
}

type backupRun struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	Error      string `json:"error"`
	Name       string `json:"name"`
	Location   string `json:"location"`
	Size       int64  `json:"sizeBytes"`
	FinishedAt string `json:"finishedAt"`
}

// lastBackupArchive is the archive of the latest backup, for the restore.
var lastBackup struct {
	sync.Mutex
	path string
}

func (h *Harness) backup(ctx context.Context) (int64, error) {
	if err := h.signIn(ctx); err != nil {
		return 0, err
	}
	if err := h.plainBackups(ctx); err != nil {
		return 0, err
	}
	a, err := h.do(ctx, h.session, http.MethodPost, "/api/v1/admin/backups/runs", struct{}{}, false)
	if err != nil {
		return 0, err
	}
	if err := checkStatus("POST", "/api/v1/admin/backups/runs", a, []int{202}); err != nil {
		return 0, err
	}
	var run backupRun
	if err := json.Unmarshal(a.body, &run); err != nil {
		return 0, err
	}
	for {
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
		a, err := h.do(ctx, h.session, http.MethodGet, "/api/v1/admin/backups", nil, false)
		if err != nil {
			return 0, err
		}
		if err := checkStatus("GET", "/api/v1/admin/backups", a, []int{200}); err != nil {
			return 0, err
		}
		var overview struct {
			Runs []backupRun `json:"runs"`
		}
		if err := json.Unmarshal(a.body, &overview); err != nil {
			return 0, err
		}
		for _, r := range overview.Runs {
			if r.ID != run.ID {
				continue
			}
			switch r.Status {
			case "succeeded":
				lastBackup.Lock()
				lastBackup.path = r.Location
				lastBackup.Unlock()
				size := r.Size
				if st, err := os.Stat(r.Location); err == nil {
					size = st.Size()
				}
				return size, nil
			case "failed":
				return 0, fmt.Errorf("the backup failed: %s", r.Error)
			}
		}
	}
}

func (h *Harness) restore(ctx context.Context) (int64, error) {
	lastBackup.Lock()
	path := lastBackup.path
	lastBackup.Unlock()
	if path == "" {
		return 0, errors.New("no backup archive to restore (the backup operation did not run or failed)")
	}
	r := h.opt.Restore
	if r.Reset != nil {
		if err := r.Reset(ctx); err != nil {
			return 0, fmt.Errorf("prepare the empty database: %w", err)
		}
	}
	args := append([]string{"restore", "--yes", "--skip-attachments"}, r.Args...)
	cmd := exec.CommandContext(ctx, r.Bin, append(args, path)...)
	cmd.Env = r.Environ
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	peak, stop := sampleRSS(cmd.Process.Pid)
	err := cmd.Wait()
	stop()
	if err != nil {
		text := out.String()
		if len(text) > 500 {
			text = text[len(text)-500:]
		}
		return 0, fmt.Errorf("deskdb restore: %w: %s", err, text)
	}
	h.setRestoreRSS(cmd, *peak)
	return 0, nil
}

// restoreRSS holds the highest memory of the restore process; measure cannot
// sample it, because the process starts inside the operation.
var restoreRSS struct {
	sync.Mutex
	mb float64
}

func (h *Harness) setRestoreRSS(cmd *exec.Cmd, sampled float64) {
	mb := sampled
	if ru, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage); ok && ru != nil {
		if v := float64(ru.Maxrss) / 1024; v > mb { // kilobytes on Linux
			mb = v
		}
	}
	restoreRSS.Lock()
	restoreRSS.mb = mb
	restoreRSS.Unlock()
}

func b64(raw []byte) string { return base64.RawURLEncoding.EncodeToString(raw) }

// plainBackups saves the backup settings with no schedule and no encryption:
// the restore that follows must be able to read the archive without a recovery
// kit, and a scheduled run must not start in the middle of the measurements.
func (h *Harness) plainBackups(ctx context.Context) error {
	a, err := h.do(ctx, h.session, http.MethodGet, "/api/v1/admin/backups", nil, false)
	if err != nil {
		return err
	}
	if err := checkStatus("GET", "/api/v1/admin/backups", a, []int{200}); err != nil {
		return err
	}
	var overview struct {
		Settings map[string]any `json:"settings"`
	}
	if err := json.Unmarshal(a.body, &overview); err != nil {
		return err
	}
	// The overview says which secrets are set (passphraseSet and the like); the
	// settings do not take those back.
	for k := range overview.Settings {
		if strings.HasSuffix(k, "Set") {
			delete(overview.Settings, k)
		}
	}
	overview.Settings["encryption"] = "none"
	overview.Settings["schedule"] = ""
	a, err = h.do(ctx, h.session, http.MethodPut, "/api/v1/admin/backups/settings", overview.Settings, false)
	if err != nil {
		return err
	}
	return checkStatus("PUT", "/api/v1/admin/backups/settings", a, []int{200})
}
