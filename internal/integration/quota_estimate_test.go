package integration

// M7 review C11: the workspace list of the admin area does not count every
// record of a large table: small tables are counted, large ones estimated
// from PostgreSQL's statistics.

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestWorkspaceRecordsEstimateLargeTables(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Projects")
	small := createTable(ada, base.ID, "Tasks")
	addRecords(ada, small, "a", "b", "c")
	ctx := context.Background()
	if n, err := s.app.Quota.Records(ctx, ws.ID); err != nil || n != 3 {
		t.Fatalf("small tables: %d %v, want exactly 3", n, err)
	}

	big := createTable(ada, base.ID, "Readings")
	var schema, physical string
	if err := s.pool.QueryRow(ctx, `
		SELECT b.schema_name, t.physical_name FROM deskdb.tables t JOIN deskdb.bases b ON b.id = t.base_id WHERE t.id = $1`,
		big.ID).Scan(&schema, &physical); err != nil {
		t.Fatal(err)
	}
	qualified := pgx.Identifier{schema, physical}.Sanitize()
	s.exec(fmt.Sprintf(`INSERT INTO %s (id) SELECT gen_random_uuid() FROM generate_series(1, 20000)`, qualified))
	// The inserting session reports its counts late and can double
	// n_live_tup after a plain ANALYZE: wait until the statistics hold the
	// rows the table has.
	s.analyzeWhenReported(big.ID)

	// A session that holds the large table locked makes any count wait; the
	// estimate does not read the table.
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `LOCK TABLE `+qualified+` IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	n, err := s.app.Quota.Records(qctx, ws.ID)
	if err != nil {
		t.Fatalf("records while the large table is locked: %v", err)
	}
	if n < 19_000 || n > 21_003 {
		t.Fatalf("records: %d, want about 20,003", n)
	}
}
