package integration

import (
	"context"
	"testing"
	"testing/fstest"

	"github.com/Delogon/deskdb/internal/db"
)

// Milestones reserve ranges of migration numbers and their waves merge in any
// order, so a database can already have 0081 when 0062 arrives. The runner
// must apply the lower one after the higher one instead of skipping it.
func TestMigrationNumberedBelowAnAppliedOneIsApplied(t *testing.T) {
	pool := restoreTarget(t, "migorder")
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `DROP SCHEMA IF EXISTS deskdb CASCADE`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DROP SCHEMA IF EXISTS deskdb CASCADE`) })

	first := fstest.MapFS{
		"0001_base.sql":  {Data: []byte(`CREATE TABLE deskdb.order_a (id int)`)},
		"0081_later.sql": {Data: []byte(`CREATE TABLE deskdb.order_c (id int)`)},
	}
	m, err := db.LoadMigrationsFrom(first)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}

	second := fstest.MapFS{
		"0001_base.sql":   first["0001_base.sql"],
		"0062_middle.sql": {Data: []byte(`CREATE TABLE deskdb.order_b (id int)`)},
		"0081_later.sql":  first["0081_later.sql"],
	}
	m, err = db.LoadMigrationsFrom(second)
	if err != nil {
		t.Fatal(err)
	}
	applied, err := m.Apply(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied) != 1 || applied[0] != 62 {
		t.Fatalf("applied %v, want [62]", applied)
	}
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('deskdb.order_b') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if !exists {
		t.Fatal("the lower migration did not run")
	}
}
