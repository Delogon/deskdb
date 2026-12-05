// Package metrics collects Prometheus metrics for the server, database pool,
// realtime hub, transactional outbox and background jobs.
package metrics

import (
	"context"
	"crypto/subtle"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// RealtimeStats is a point-in-time snapshot of the realtime WebSocket hub.
type RealtimeStats struct {
	ActiveConnections       int
	PendingConnections      int
	SubscriptionsByResource map[string]int
}

// Metrics owns an isolated Prometheus registry and the server's instruments.
type Metrics struct {
	reg *prometheus.Registry

	httpRequestsTotal   *prometheus.CounterVec
	httpRequestDuration *prometheus.HistogramVec
	httpInFlight        prometheus.Gauge

	outboxEventsDelivered *prometheus.CounterVec
	outboxDeliveryLag     prometheus.Histogram
	outboxLastLag         prometheus.Gauge

	jobsFinished *prometheus.CounterVec
	jobsDuration *prometheus.HistogramVec

	mailSent   prometheus.Counter
	mailFailed prometheus.Counter

	backupLastSuccess prometheus.Gauge
	backupLastBytes   prometheus.Gauge
	backupFailures    prometheus.Counter

	// M5-S06
	backupLastVerified prometheus.Gauge
	scrubFailures      prometheus.Counter
}

// New creates a Metrics instance with Go runtime, process, HTTP, and outbox
// metrics registered on a dedicated registry.
func New() *Metrics {
	reg := prometheus.NewRegistry()
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)

	m := &Metrics{
		reg: reg,
		httpRequestsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "deskdb",
			Subsystem: "http",
			Name:      "requests_total",
			Help:      "Total number of HTTP requests handled.",
		}, []string{"method", "route", "status_class"}),
		httpRequestDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "deskdb",
			Subsystem: "http",
			Name:      "request_duration_seconds",
			Help:      "HTTP request latency in seconds.",
			Buckets:   []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
		}, []string{"method", "route", "status_class"}),
		httpInFlight: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: "deskdb",
			Subsystem: "http",
			Name:      "requests_in_flight",
			Help:      "Number of HTTP requests currently being handled.",
		}),
		outboxEventsDelivered: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "deskdb",
			Subsystem: "outbox",
			Name:      "events_delivered_total",
			Help:      "Total number of outbox events delivered by the relay.",
		}, []string{"topic"}),
		outboxDeliveryLag: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: "deskdb",
			Subsystem: "outbox",
			Name:      "delivery_lag_seconds",
			Help:      "Time elapsed between outbox row creation and relay delivery.",
			Buckets:   []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30},
		}),
		outboxLastLag: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: "deskdb",
			Subsystem: "outbox",
			Name:      "last_delivery_lag_seconds",
			Help:      "Maximum delivery lag observed in the most recent outbox batch.",
		}),
		mailSent: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: "deskdb", Subsystem: "mail", Name: "sent_total",
			Help: "E-mails handed to the SMTP server.",
		}),
		mailFailed: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: "deskdb", Subsystem: "mail", Name: "failed_total",
			Help: "E-mail send attempts that failed, including those that are retried.",
		}),
		backupLastSuccess: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: "deskdb", Subsystem: "backup", Name: "last_success_timestamp_seconds",
			Help: "Unix time of the last successful backup; 0 before the first.",
		}),
		backupLastBytes: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: "deskdb", Subsystem: "backup", Name: "last_size_bytes",
			Help: "Size in bytes of the last successful backup; 0 before the first.",
		}),
		backupFailures: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: "deskdb", Subsystem: "backup", Name: "failures_total",
			Help: "Backups that failed.",
		}),
		backupLastVerified: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: "deskdb", Subsystem: "backup", Name: "last_verified_timestamp_seconds",
			Help: "Unix time of the last restore drill that restored the newest archive and found it sound; 0 before the first.",
		}),
		scrubFailures: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: "deskdb", Subsystem: "attachment", Name: "scrub_failures_total",
			Help: "Attachment files the scrub found missing or changed (counted once each time one starts to fail).",
		}),
	}

	reg.MustRegister(
		m.httpRequestsTotal,
		m.httpRequestDuration,
		m.httpInFlight,
		m.outboxEventsDelivered,
		m.outboxDeliveryLag,
		m.outboxLastLag,
		m.mailSent,
		m.mailFailed,
		m.backupLastSuccess,
		m.backupLastBytes,
		m.backupFailures,
		m.backupLastVerified,
		m.scrubFailures,
	)
	return m
}

// ObserveMail records one attempt to send an e-mail.
func (m *Metrics) ObserveMail(sent bool) {
	if sent {
		m.mailSent.Inc()
		return
	}
	m.mailFailed.Inc()
}

// RecordBackupSuccess is the hook the backup engine calls when a backup
// finished: when, and how many bytes it holds.
func (m *Metrics) RecordBackupSuccess(at time.Time, sizeBytes int64) {
	m.backupLastSuccess.Set(float64(at.Unix()))
	m.backupLastBytes.Set(float64(sizeBytes))
}

// RecordBackupFailure is the hook the backup engine calls when a backup failed.
func (m *Metrics) RecordBackupFailure() { m.backupFailures.Inc() }

// RecordVerifiedRestore is the hook the restore drill calls (M5-S06) when it
// restored the newest archive and found it sound, and at start with the time
// of the last such drill.
func (m *Metrics) RecordVerifiedRestore(at time.Time) { m.backupLastVerified.Set(float64(at.Unix())) }

// RecordScrubFailures counts attachment files the scrub found missing or
// changed (M5-S06).
func (m *Metrics) RecordScrubFailures(n int) { m.scrubFailures.Add(float64(n)) }

// Registry returns the underlying Prometheus registry for inspection in tests.
func (m *Metrics) Registry() *prometheus.Registry { return m.reg }

// IncInFlight increments the in-flight HTTP request gauge.
func (m *Metrics) IncInFlight() { m.httpInFlight.Inc() }

// DecInFlight decrements the in-flight HTTP request gauge.
func (m *Metrics) DecInFlight() { m.httpInFlight.Dec() }

// ObserveHTTP records one completed HTTP request with a low-cardinality route
// label and the class of its status (2xx, 3xx, 4xx, 5xx).
func (m *Metrics) ObserveHTTP(method, route string, status int, duration time.Duration) {
	class := strconv.Itoa(status/100) + "xx"
	m.httpRequestsTotal.WithLabelValues(method, route, class).Inc()
	m.httpRequestDuration.WithLabelValues(method, route, class).Observe(duration.Seconds())
}

// ObserveOutboxDelivery records delivered outbox events and their delivery lag.
func (m *Metrics) ObserveOutboxDelivery(topic string, lag time.Duration) {
	if lag < 0 {
		lag = 0
	}
	m.outboxEventsDelivered.WithLabelValues(topic).Inc()
	m.outboxDeliveryLag.Observe(lag.Seconds())
}

// SetOutboxLastLag records the maximum delivery lag observed in the latest batch.
func (m *Metrics) SetOutboxLastLag(lag time.Duration) {
	if lag < 0 {
		lag = 0
	}
	m.outboxLastLag.Set(lag.Seconds())
}

// RegisterDBPool registers collectors for pgxpool connection stats and pending outbox lag.
func (m *Metrics) RegisterDBPool(pool *pgxpool.Pool) {
	if pool == nil {
		return
	}
	m.reg.MustRegister(newPoolCollector(pool))
	m.reg.MustRegister(newOutboxPendingCollector(pool))
}

// RegisterRealtime registers a collector for active WebSocket connections and subscriptions.
func (m *Metrics) RegisterRealtime(statsFn func() RealtimeStats) {
	if statsFn == nil {
		return
	}
	m.reg.MustRegister(newRealtimeCollector(statsFn))
}

// Handler returns an http.Handler serving Prometheus exposition format.
// When token is non-empty, callers must present "Authorization: Bearer <token>".
func (m *Metrics) Handler(token string) http.Handler {
	promHandler := promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		if token != "" && !validBearerToken(r.Header.Get("Authorization"), token) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		promHandler.ServeHTTP(w, r)
	})
}

func validBearerToken(header, want string) bool {
	scheme, got, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	got = strings.TrimSpace(got)
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// ------------------------------------------------------------------ pgxpool

type poolCollector struct {
	pool               *pgxpool.Pool
	acquired           *prometheus.Desc
	idle               *prometheus.Desc
	total              *prometheus.Desc
	max                *prometheus.Desc
	constructing       *prometheus.Desc
	acquireCount       *prometheus.Desc
	acquireDurationSec *prometheus.Desc
	emptyAcquireCount  *prometheus.Desc
	canceledAcquire    *prometheus.Desc
}

func newPoolCollector(pool *pgxpool.Pool) *poolCollector {
	return &poolCollector{
		pool:               pool,
		acquired:           prometheus.NewDesc("deskdb_db_pool_acquired_conns", "Number of currently acquired connections in the pool.", nil, nil),
		idle:               prometheus.NewDesc("deskdb_db_pool_idle_conns", "Number of currently idle connections in the pool.", nil, nil),
		total:              prometheus.NewDesc("deskdb_db_pool_total_conns", "Total number of connections currently in the pool.", nil, nil),
		max:                prometheus.NewDesc("deskdb_db_pool_max_conns", "Maximum size of the database connection pool.", nil, nil),
		constructing:       prometheus.NewDesc("deskdb_db_pool_constructing_conns", "Number of connections currently being constructed.", nil, nil),
		acquireCount:       prometheus.NewDesc("deskdb_db_pool_acquire_count_total", "Cumulative count of successful acquires from the pool.", nil, nil),
		acquireDurationSec: prometheus.NewDesc("deskdb_db_pool_acquire_duration_seconds_total", "Total duration of all successful acquires from the pool in seconds.", nil, nil),
		emptyAcquireCount:  prometheus.NewDesc("deskdb_db_pool_empty_acquire_count_total", "Cumulative count of acquires that waited for a connection.", nil, nil),
		canceledAcquire:    prometheus.NewDesc("deskdb_db_pool_canceled_acquire_count_total", "Cumulative count of acquires canceled by context.", nil, nil),
	}
}

func (c *poolCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.acquired
	ch <- c.idle
	ch <- c.total
	ch <- c.max
	ch <- c.constructing
	ch <- c.acquireCount
	ch <- c.acquireDurationSec
	ch <- c.emptyAcquireCount
	ch <- c.canceledAcquire
}

func (c *poolCollector) Collect(ch chan<- prometheus.Metric) {
	st := c.pool.Stat()
	ch <- prometheus.MustNewConstMetric(c.acquired, prometheus.GaugeValue, float64(st.AcquiredConns()))
	ch <- prometheus.MustNewConstMetric(c.idle, prometheus.GaugeValue, float64(st.IdleConns()))
	ch <- prometheus.MustNewConstMetric(c.total, prometheus.GaugeValue, float64(st.TotalConns()))
	ch <- prometheus.MustNewConstMetric(c.max, prometheus.GaugeValue, float64(st.MaxConns()))
	ch <- prometheus.MustNewConstMetric(c.constructing, prometheus.GaugeValue, float64(st.ConstructingConns()))
	ch <- prometheus.MustNewConstMetric(c.acquireCount, prometheus.CounterValue, float64(st.AcquireCount()))
	ch <- prometheus.MustNewConstMetric(c.acquireDurationSec, prometheus.CounterValue, st.AcquireDuration().Seconds())
	ch <- prometheus.MustNewConstMetric(c.emptyAcquireCount, prometheus.CounterValue, float64(st.EmptyAcquireCount()))
	ch <- prometheus.MustNewConstMetric(c.canceledAcquire, prometheus.CounterValue, float64(st.CanceledAcquireCount()))
}

// ------------------------------------------------------------ outbox backlog

type outboxPendingCollector struct {
	pool             *pgxpool.Pool
	pendingEvents    *prometheus.Desc
	oldestPendingAge *prometheus.Desc
}

func newOutboxPendingCollector(pool *pgxpool.Pool) *outboxPendingCollector {
	return &outboxPendingCollector{
		pool:             pool,
		pendingEvents:    prometheus.NewDesc("deskdb_outbox_pending_events", "Number of undelivered events currently waiting in the outbox.", nil, nil),
		oldestPendingAge: prometheus.NewDesc("deskdb_outbox_oldest_pending_age_seconds", "Age in seconds of the oldest undelivered event in the outbox.", nil, nil),
	}
}

func (c *outboxPendingCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.pendingEvents
	ch <- c.oldestPendingAge
}

func (c *outboxPendingCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	var pending int64
	var oldestSec float64
	err := c.pool.QueryRow(ctx, `
		SELECT COUNT(*), COALESCE(EXTRACT(EPOCH FROM now() - MIN(created_at)), 0)
		FROM deskdb.outbox`).Scan(&pending, &oldestSec)
	if err != nil {
		return
	}
	if oldestSec < 0 {
		oldestSec = 0
	}
	ch <- prometheus.MustNewConstMetric(c.pendingEvents, prometheus.GaugeValue, float64(pending))
	ch <- prometheus.MustNewConstMetric(c.oldestPendingAge, prometheus.GaugeValue, oldestSec)
}

// ------------------------------------------------------------------ realtime

var knownResources = []string{"table", "base", "workspace"}

type realtimeCollector struct {
	statsFn     func() RealtimeStats
	connections *prometheus.Desc
	pending     *prometheus.Desc
	subs        *prometheus.Desc
}

func newRealtimeCollector(statsFn func() RealtimeStats) *realtimeCollector {
	return &realtimeCollector{
		statsFn:     statsFn,
		connections: prometheus.NewDesc("deskdb_realtime_connections", "Number of active authenticated realtime WebSocket connections.", nil, nil),
		pending:     prometheus.NewDesc("deskdb_realtime_pending_connections", "Number of open realtime WebSocket connections awaiting authentication.", nil, nil),
		subs:        prometheus.NewDesc("deskdb_realtime_subscriptions", "Number of active realtime subscriptions by resource kind.", []string{"resource"}, nil),
	}
}

func (c *realtimeCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.connections
	ch <- c.pending
	ch <- c.subs
}

func (c *realtimeCollector) Collect(ch chan<- prometheus.Metric) {
	st := c.statsFn()
	ch <- prometheus.MustNewConstMetric(c.connections, prometheus.GaugeValue, float64(st.ActiveConnections))
	ch <- prometheus.MustNewConstMetric(c.pending, prometheus.GaugeValue, float64(st.PendingConnections))
	for _, res := range knownResources {
		ch <- prometheus.MustNewConstMetric(c.subs, prometheus.GaugeValue, float64(st.SubscriptionsByResource[res]), res)
	}
}

// -------------------------------------------------------------------- jobs

// JobCount is how many jobs of one kind are in one state.
type JobCount struct {
	Kind  string
	State string
	N     int64
}

// jobStates are the states reported by the jobs gauge. Finished jobs that
// succeeded or were skipped are counted by deskdb_jobs_finished_total instead.
var jobStates = []string{"queued", "running", "failed", "dead"}

type jobsCollector struct {
	countFn func(context.Context) ([]JobCount, error)
	kinds   []string
	jobs    *prometheus.Desc
}

func (c *jobsCollector) Describe(ch chan<- *prometheus.Desc) { ch <- c.jobs }

func (c *jobsCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	counts, err := c.countFn(ctx)
	if err != nil {
		return
	}
	// Every registered kind reports every state, so a gauge that falls to
	// zero shows as 0 and not as a series that vanished.
	seen := map[[2]string]int64{}
	kinds := map[string]bool{}
	for _, k := range c.kinds {
		kinds[k] = true
	}
	for _, jc := range counts {
		seen[[2]string{jc.Kind, jc.State}] += jc.N
		kinds[jc.Kind] = true
	}
	for _, kind := range slices.Sorted(maps.Keys(kinds)) {
		for _, state := range jobStates {
			ch <- prometheus.MustNewConstMetric(c.jobs, prometheus.GaugeValue, float64(seen[[2]string{kind, state}]), kind, state)
		}
	}
}

// RegisterJobs registers the background job gauges and counters. countFn
// returns the number of jobs per kind and state; it is called on every
// scrape. kinds are the registered job kinds, which report zeros.
func (m *Metrics) RegisterJobs(kinds []string, countFn func(context.Context) ([]JobCount, error)) {
	if countFn == nil {
		return
	}
	m.jobsFinished = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "deskdb",
		Subsystem: "jobs",
		Name:      "finished_total",
		Help:      "Job attempts that ended, by kind and outcome (done, failed, skipped, dead, released).",
	}, []string{"kind", "outcome"})
	m.jobsDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: "deskdb",
		Subsystem: "jobs",
		Name:      "duration_seconds",
		Help:      "How long job attempts ran, by kind.",
		Buckets:   []float64{0.01, 0.05, 0.1, 0.5, 1, 5, 10, 30, 60, 300},
	}, []string{"kind"})
	m.reg.MustRegister(m.jobsFinished, m.jobsDuration, &jobsCollector{
		countFn: countFn,
		kinds:   kinds,
		jobs:    prometheus.NewDesc("deskdb_jobs", "Background jobs by kind and state: queued, running, failed (waiting to retry) and dead.", []string{"kind", "state"}, nil),
	})
}

// ObserveJob records one finished job attempt. It does nothing before
// RegisterJobs.
func (m *Metrics) ObserveJob(kind, outcome string, took time.Duration) {
	if m.jobsFinished == nil {
		return
	}
	m.jobsFinished.WithLabelValues(kind, outcome).Inc()
	m.jobsDuration.WithLabelValues(kind).Observe(took.Seconds())
}
