package pitr

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Metrics are the Prometheus instruments of point-in-time recovery
// (docs/OPERATIONS.md). A nil *Metrics records nothing.
type Metrics struct {
	lag            prometheus.Gauge
	spoolBytes     prometheus.Gauge
	lastShipped    prometheus.Gauge
	lastBase       prometheus.Gauge
	recoverable    prometheus.Gauge
	dropped        prometheus.Counter
	shipFailures   prometheus.Counter
	baseFailures   prometheus.Counter
	shippedObjects prometheus.Counter
}

// NewMetrics registers the instruments on reg.
func NewMetrics(reg prometheus.Registerer) *Metrics {
	g := func(name, help string) prometheus.Gauge {
		return prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "deskdb", Subsystem: "pitr", Name: name, Help: help})
	}
	c := func(name, help string) prometheus.Counter {
		return prometheus.NewCounter(prometheus.CounterOpts{Namespace: "deskdb", Subsystem: "pitr", Name: name, Help: help})
	}
	m := &Metrics{
		lag:            g("archive_lag_seconds", "Age of the oldest WAL file still in the spool (0 when it is empty): what a disk loss now would cost."),
		spoolBytes:     g("spool_bytes", "Bytes in the WAL spool."),
		lastShipped:    g("last_shipped_timestamp_seconds", "Archive time of the newest WAL file with a verified copy on every target."),
		lastBase:       g("last_base_backup_timestamp_seconds", "End of the newest verified base backup."),
		recoverable:    g("recoverable_since_timestamp_seconds", "The earliest moment a point-in-time restore reaches."),
		dropped:        c("segments_dropped_total", "WAL segments the archive command dropped (backpressure or a full spool)."),
		shipFailures:   c("ship_failures_total", "Failed attempts to ship a WAL file."),
		baseFailures:   c("base_backup_failures_total", "Base backups that failed or did not verify."),
		shippedObjects: c("objects_shipped_total", "WAL files and base backup files stored on a target and verified."),
	}
	if reg != nil {
		reg.MustRegister(m.lag, m.spoolBytes, m.lastShipped, m.lastBase, m.recoverable, m.dropped, m.shipFailures, m.baseFailures, m.shippedObjects)
	}
	return m
}

func unix(t time.Time) float64 {
	if t.IsZero() {
		return 0
	}
	return float64(t.Unix())
}

func (m *Metrics) setSpool(lag time.Duration, bytes int64) {
	if m == nil {
		return
	}
	m.lag.Set(lag.Seconds())
	m.spoolBytes.Set(float64(bytes))
}

func (m *Metrics) setLastShipped(t time.Time) {
	if m != nil && !t.IsZero() {
		m.lastShipped.Set(unix(t))
	}
}

func (m *Metrics) setWindow(lastBase, since time.Time) {
	if m == nil {
		return
	}
	m.lastBase.Set(unix(lastBase))
	m.recoverable.Set(unix(since))
}

func (m *Metrics) addDropped(n int) {
	if m != nil {
		m.dropped.Add(float64(n))
	}
}

func (m *Metrics) shipFailed() {
	if m != nil {
		m.shipFailures.Inc()
	}
}

func (m *Metrics) baseFailed() {
	if m != nil {
		m.baseFailures.Inc()
	}
}

func (m *Metrics) shipped() {
	if m != nil {
		m.shippedObjects.Inc()
	}
}
