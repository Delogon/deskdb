package db_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/testutil"
)

func setting(t *testing.T, tx pgx.Tx, name string) string {
	t.Helper()
	var v string
	if err := tx.QueryRow(context.Background(), `SELECT current_setting($1)`, name).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestWithinTimeout(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, testutil.DatabaseURL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	before := setting(t, tx, "statement_timeout")

	// A statement that runs out of time: reported, transaction usable, settings back.
	timedOut, err := db.WithinTimeout(ctx, tx, 50*time.Millisecond, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `SELECT pg_sleep(5)`)
		return err
	}, "enable_seqscan = off")
	if err != nil || !timedOut {
		t.Fatalf("timedOut %v err %v", timedOut, err)
	}
	if got := setting(t, tx, "statement_timeout"); got != before {
		t.Errorf("timeout after a timed out run: %s, was %s", got, before)
	}
	if got := setting(t, tx, "enable_seqscan"); got != "on" {
		t.Errorf("enable_seqscan after a timed out run: %s", got)
	}

	// A run that succeeds: the settings apply inside and are back afterwards.
	var inside, seq string
	timedOut, err = db.WithinTimeout(ctx, tx, 5*time.Second, func(tx pgx.Tx) error {
		inside, seq = setting(t, tx, "statement_timeout"), setting(t, tx, "enable_seqscan")
		return nil
	}, "enable_seqscan = off")
	if err != nil || timedOut {
		t.Fatalf("timedOut %v err %v", timedOut, err)
	}
	if inside != "5s" || seq != "off" {
		t.Errorf("inside: timeout %s, seqscan %s", inside, seq)
	}
	if got := setting(t, tx, "statement_timeout"); got != before {
		t.Errorf("timeout after a run: %s, was %s", got, before)
	}
	if got := setting(t, tx, "enable_seqscan"); got != "on" {
		t.Errorf("enable_seqscan after a run: %s", got)
	}

	// Another error is returned, not reported as a timeout.
	timedOut, err = db.WithinTimeout(ctx, tx, time.Second, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `SELECT 1/0`)
		return err
	})
	if err == nil || timedOut {
		t.Fatalf("timedOut %v err %v", timedOut, err)
	}

	// A tighter limit of the caller stays, and its timeout is the caller's.
	if _, err := tx.Exec(ctx, `SET LOCAL statement_timeout = '40ms'`); err != nil {
		t.Fatal(err)
	}
	var kept string
	timedOut, err = db.WithinTimeout(ctx, tx, time.Minute, func(tx pgx.Tx) error {
		kept = setting(t, tx, "statement_timeout")
		_, err := tx.Exec(ctx, `SELECT pg_sleep(5)`)
		return err
	})
	if timedOut || !db.IsStatementTimeout(err) || kept != "40ms" {
		t.Fatalf("tighter outer limit: timedOut %v err %v kept %s", timedOut, err, kept)
	}
	if _, err := tx.Exec(ctx, `SELECT 1`); err != nil {
		t.Fatalf("transaction unusable: %v", err)
	}
}

func TestLocalTimeoutsSQL(t *testing.T) {
	for _, c := range []struct {
		stmt, lock time.Duration
		want       string
	}{
		{0, db.KeepTimeout, "SET LOCAL statement_timeout = 0"},
		{0, 30 * time.Second, "SET LOCAL statement_timeout = 0; SET LOCAL lock_timeout = 30000"},
		{db.KeepTimeout, 1500 * time.Microsecond, "SET LOCAL lock_timeout = 2"},
		{db.KeepTimeout, db.KeepTimeout, ""},
	} {
		if got := db.LocalTimeoutsSQL(c.stmt, c.lock); got != c.want {
			t.Errorf("LocalTimeoutsSQL(%v, %v) = %q, want %q", c.stmt, c.lock, got, c.want)
		}
	}
}
