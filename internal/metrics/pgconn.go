package metrics

// PC07: the outside connections and the app databases.

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
)

type pgConnCollector struct {
	pool        *pgxpool.Pool
	open, bytes *prometheus.Desc
}

// RegisterPgConnections registers the gauges of the database logins: their
// open sessions, counted at each scrape, and the sizes of the app databases,
// as `deskdb maintain` last measured them.
func (m *Metrics) RegisterPgConnections(pool *pgxpool.Pool) {
	if pool == nil {
		return
	}
	m.reg.MustRegister(&pgConnCollector{
		pool: pool,
		open: prometheus.NewDesc("deskdb_pg_connections_open", "Open PostgreSQL sessions of database logins, by kind (read, app).", []string{"kind"}, nil),
		// An admin chooses the names, and pgconn.appdb_max caps their number.
		bytes: prometheus.NewDesc("deskdb_app_database_bytes", "Size of each app database when it was last measured.", []string{"slug"}, nil),
	})
}

func (c *pgConnCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.open
	ch <- c.bytes
}

func (c *pgConnCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	// Through pg_logins: another instance on the same server has its own.
	var read, app int64
	err := c.pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE l.kind = 'read'), count(*) FILTER (WHERE l.kind = 'app')
		FROM deskdb.pg_logins l JOIN pg_stat_activity a ON a.usename = l.role_name`).Scan(&read, &app)
	if err != nil {
		return
	}
	ch <- prometheus.MustNewConstMetric(c.open, prometheus.GaugeValue, float64(read), "read")
	ch <- prometheus.MustNewConstMetric(c.open, prometheus.GaugeValue, float64(app), "app")

	rows, err := c.pool.Query(ctx, `SELECT slug, size_bytes FROM deskdb.app_databases WHERE state <> 'dropping' AND size_bytes IS NOT NULL`)
	if err != nil {
		return
	}
	var slug string
	var size int64
	_, _ = pgx.ForEachRow(rows, []any{&slug, &size}, func() error {
		ch <- prometheus.MustNewConstMetric(c.bytes, prometheus.GaugeValue, float64(size), slug)
		return nil
	})
}
