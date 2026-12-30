package pages

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// DataMetrics are the instruments of the page data endpoint.
type DataMetrics struct {
	seconds prometheus.Histogram
	blocks  *prometheus.CounterVec
}

// NewDataMetrics registers the instruments on reg.
func NewDataMetrics(reg prometheus.Registerer) *DataMetrics {
	m := &DataMetrics{
		seconds: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: "deskdb", Subsystem: "page", Name: "data_seconds",
			Help:    "How long requests for the data of a page took.",
			Buckets: []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
		}),
		blocks: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "deskdb", Subsystem: "page", Name: "data_blocks_total",
			Help: "Page blocks answered, by kind of block and outcome.",
		}, []string{"block", "outcome"}),
	}
	reg.MustRegister(m.seconds, m.blocks)
	return m
}

func (m *DataMetrics) request(took time.Duration) { m.seconds.Observe(took.Seconds()) }

func (m *DataMetrics) block(kind, outcome string) { m.blocks.WithLabelValues(kind, outcome).Inc() }
