package advisor

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/testutil"
)

// A partitioned parent has no row estimate of its own: the advisor sums its
// partitions, so a time series gets an index size estimate and a size class.
func TestEstimatesSumThePartitionsOfATimeSeries(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, testutil.DatabaseURL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	const schema = "advisor_estimate_test"
	for _, q := range []string{
		`DROP SCHEMA IF EXISTS ` + schema + ` CASCADE`,
		`CREATE SCHEMA ` + schema,
		`CREATE TABLE ` + schema + `.series (at timestamptz NOT NULL, v text) PARTITION BY RANGE (at)`,
		`CREATE TABLE ` + schema + `.series_p1 PARTITION OF ` + schema + `.series FOR VALUES FROM ('2024-01-01') TO ('2024-02-01')`,
		`INSERT INTO ` + schema + `.series SELECT '2024-01-15'::timestamptz + i * interval '1 second', 'x' FROM generate_series(1, 500) i`,
		`ANALYZE ` + schema + `.series_p1`,
		`ANALYZE ` + schema + `.series`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	defer func() { _, _ = pool.Exec(ctx, `DROP SCHEMA `+schema+` CASCADE`) }()

	s := &Service{pool: pool}
	tbl := tables.Table{SchemaName: schema, PhysicalName: "series"}
	snap, err := s.CatalogueSnapshot(ctx, tbl)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Rows != 500 || snap.Class != tablehealth.Small {
		t.Errorf("snapshot rows %d class %v", snap.Rows, snap.Class)
	}
	if got := s.estimateBytes(ctx, tbl, []string{"v"}, false); got <= 0 {
		t.Errorf("index size estimate %d for a time series", got)
	}
}
