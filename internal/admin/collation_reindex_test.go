package admin

import (
	"context"
	"log/slog"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/testutil"
)

// ReindexStale rebuilds the indexes whose recorded collation version differs,
// and records the new versions only after the rebuild.
func TestReindexStale(t *testing.T) {
	pool := testutil.DB(t)
	ctx := context.Background()
	// Forging a stale version in pg_depend needs a superuser.
	c, err := pgx.Connect(ctx, testutil.AdminURL(t, pool))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	var super bool
	if err := c.QueryRow(ctx, `SELECT rolsuper FROM pg_roles WHERE rolname = current_user`).Scan(&super); err != nil || !super {
		t.Skip("forging a stale version in pg_depend needs a superuser")
	}
	var icu bool
	if err := c.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_collation WHERE collname = 'und-x-icu' AND collversion IS NOT NULL)`).Scan(&icu); err != nil || !icu {
		t.Skip("the server has no versioned ICU collation")
	}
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
	// M5 review D6: a statement timeout of the session must not cut the
	// rebuild short, and an index a cancelled rebuild left behind goes.
	if _, err := c.Exec(ctx, `
		CREATE INDEX t_v_ccnew ON reindex_scratch.t (v);
		UPDATE pg_index SET indisvalid = false WHERE indexrelid = 'reindex_scratch.t_v_ccnew'::regclass`); err != nil {
		t.Fatal(err)
	}
	// Pretend the library changed its rules since the collation was recorded.
	if _, err := c.Exec(ctx, `UPDATE pg_collation SET collversion = 'forged' WHERE collname = 'und-x-icu'`); err != nil {
		t.Fatal(err)
	}
	if stale() != 1 {
		t.Fatalf("the forged version is not seen: %d", stale())
	}
	// The scorecard check sees it too.
	if res, err := checkDBCollation(ctx, &scorecard.CheckEnv{Pool: pool}); err != nil || res.Status != scorecard.StatusWarning {
		t.Errorf("check before: %+v, %v", res, err)
	}
	var before uint32
	filenode := `SELECT relfilenode::int8 FROM pg_class WHERE oid = 'reindex_scratch.t_v'::regclass`
	var fn int64
	if err := c.QueryRow(ctx, filenode).Scan(&fn); err != nil {
		t.Fatal(err)
	}
	before = uint32(fn)
	// A session timeout far too short for a reindex, which ReindexStale must
	// lift for its own statements. Set only now: the checks above would trip it.
	if _, err := c.Exec(ctx, `SET statement_timeout = '1ms'`); err != nil {
		t.Fatal(err)
	}
	n, err := ReindexStale(ctx, c, slog.Default())
	if err != nil {
		t.Fatalf("ReindexStale: %v", err)
	}
	if n < 1 {
		t.Errorf("rebuilt %d indexes, want at least 1", n)
	}
	var leftover int
	if err := c.QueryRow(ctx, `SELECT count(*) FROM pg_class WHERE relname = 't_v_ccnew'`).Scan(&leftover); err != nil || leftover != 0 {
		t.Errorf("the invalid index of a cancelled rebuild is still there (%d, %v)", leftover, err)
	}
	var timeout string
	if err := c.QueryRow(ctx, `SELECT current_setting('statement_timeout')`).Scan(&timeout); err != nil || timeout == "1ms" || timeout == "0" {
		t.Errorf("the session timeout after the rebuild is %q (%v), want the database default", timeout, err)
	}
	if got := stale(); got != 0 {
		t.Errorf("the version is still stale after the rebuild")
	}
	if res, err := checkDBCollation(ctx, &scorecard.CheckEnv{Pool: pool}); err != nil || res.Status != scorecard.StatusPass {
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
