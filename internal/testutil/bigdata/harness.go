package bigdata

import (
	"context"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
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
	// sessionClient is the client signed in with a password, for the admin
	// operations that a token cannot do.
	sessionClient *http.Client

	mu       sync.Mutex
	inserted []string // ids of the records the insert operations made
	// waited is the time spent waiting for the rate limit (429), which does
	// not count as the time of an operation; throttled counts the waits.
	waited    atomic.Int64
	throttled atomic.Int64

	// What the operations hand to the ones after them, under stateMu.
	stateMu      sync.Mutex
	signedIn     bool
	lastBackup   string // the archive of the latest backup, for the restore and the drill
	summaryTable string // the summary table the first fill made

	// embedder is the fake model of the meaning searches, under embedderMu.
	embedderMu sync.Mutex
	embedder   *FakeEmbedder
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
		api:           &http.Client{Timeout: opt.Timeout},
		sessionClient: &http.Client{Timeout: opt.Timeout, Jar: jar},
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

func (h *Harness) logf(format string, args ...any) {
	if h.opt.Log != nil {
		h.opt.Log(format, args...)
	}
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
