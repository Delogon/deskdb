package admin

import (
	"context"
	"log/slog"
	"testing"

	"github.com/Delogon/deskdb/internal/testutil"
)

// ReindexStale rebuilds the indexes whose recorded collation version differs,
// and records the new versions only after the rebuild.
func TestReindexStale(t *testing.T) {
	pool := testutil.DB(t)
	ctx := context.Background()
	var super bool
	if err := pool.QueryRow(ctx, `SELECT rolsuper FROM pg_roles WHERE rolname = current_user`).Scan(&super); err != nil || !super {
		t.Skip("forging a stale version in pg_depend needs a superuser")
	}
	var icu bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_collation WHERE collname = 'und-x-icu' AND collversion IS NOT NULL)`).Scan(&icu); err != nil || !icu {
		t.Skip("the server has no versioned ICU collation")
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	c := conn.Conn()
	if _, err := c.Exec(ctx, `
		DROP SCHEMA IF EXISTS reindex_scratch CASCADE;
		CREATE SCHEMA reindex_scratch;
		CREATE TABLE reindex_scratch.t (v text COLLATE "und-x-icu");
		CREATE INDEX t_v ON reindex_scratch.t (v);`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DROP SCHEMA IF EXISTS reindex_scratch CASCADE`) })

	stale := func() int {
		var n int
		if err := c.QueryRow(ctx, `
			SELECT count(*) FROM pg_collation
			WHERE collname = 'und-x-icu' AND collversion IS DISTINCT FROM pg_collation_actual_version(oid)`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if stale() != 0 {
		t.Fatal("the collation is stale before the test forged anything")
	}
	// Pretend the library changed its rules since the collation was recorded.
	if _, err := c.Exec(ctx, `UPDATE pg_collation SET collversion = 'forged' WHERE collname = 'und-x-icu'`); err != nil {
		t.Fatal(err)
	}
	if stale() != 1 {
		t.Fatalf("the forged version is not seen: %d", stale())
	}
	// The scorecard check sees it too.
	if res, err := checkDBCollation(ctx, &CheckEnv{Pool: pool}); err != nil || res.Status != StatusWarning {
		t.Errorf("check before: %+v, %v", res, err)
	}
	var before uint32
	filenode := `SELECT relfilenode::int8 FROM pg_class WHERE oid = 'reindex_scratch.t_v'::regclass`
	var fn int64
	if err := c.QueryRow(ctx, filenode).Scan(&fn); err != nil {
		t.Fatal(err)
	}
	before = uint32(fn)
	n, err := ReindexStale(ctx, c, slog.Default())
	if err != nil {
		t.Fatalf("ReindexStale: %v", err)
	}
	if n < 1 {
		t.Errorf("rebuilt %d indexes, want at least 1", n)
	}
	if got := stale(); got != 0 {
		t.Errorf("the version is still stale after the rebuild")
	}
	if res, err := checkDBCollation(ctx, &CheckEnv{Pool: pool}); err != nil || res.Status != StatusPass {
		t.Errorf("check after: %+v, %v", res, err)
	}
	if err := c.QueryRow(ctx, filenode).Scan(&fn); err != nil || uint32(fn) == before {
		t.Errorf("the index was not rebuilt (filenode %d, was %d): %v", fn, before, err)
	}
	// With nothing stale a second run is a no-op.
	if n, err := ReindexStale(ctx, c, slog.Default()); err != nil || n != 0 {
		t.Errorf("second run: %d, %v", n, err)
	}
}
