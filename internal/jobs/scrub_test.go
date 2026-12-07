package jobs_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/testutil"
)

type secretArgs struct {
	N    int    `json:"n"`
	Body string `json:"body,omitempty"`
}

// A kind can have payload keys removed when its jobs end, whatever the
// outcome, and keeps them while a job is retried.
func TestScrubbedKeysAreRemovedWhenAJobEnds(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	q := jobs.New(pool, fastOptions(t))
	opts := jobs.KindOptions{MaxAttempts: 2, Backoff: time.Hour, ScrubOnEnd: []string{"body"}}
	done := jobs.Register(q, "test.scrub.done", opts, func(context.Context, jobs.Job[secretArgs]) error { return nil })
	skipped := jobs.Register(q, "test.scrub.skipped", opts, func(context.Context, jobs.Job[secretArgs]) error { return jobs.Skip("no") })
	dead := jobs.Register(q, "test.scrub.dead", opts, func(context.Context, jobs.Job[secretArgs]) error {
		return jobs.Permanent(errors.New("bad"))
	})
	retry := jobs.Register(q, "test.scrub.retry", opts, func(context.Context, jobs.Job[secretArgs]) error { return errors.New("later") })

	ids := map[string]uuid.UUID{}
	for name, k := range map[string]jobs.Kind[secretArgs]{"done": done, "skipped": skipped, "dead": dead, "retry": retry} {
		id, err := k.Enqueue(ctx, pool, secretArgs{N: 1, Body: "secret-link"})
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = id
	}
	start(t, q)
	waitState(t, pool, ids["done"], "done")
	waitState(t, pool, ids["skipped"], "skipped")
	waitState(t, pool, ids["dead"], "dead")
	waitState(t, pool, ids["retry"], "failed")
	has := func(id uuid.UUID) bool {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.jobs WHERE id = $1 AND payload ? 'body'`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	for _, name := range []string{"done", "skipped", "dead"} {
		testutil.Eventually(t, 10*time.Second, name+" to lose its body", func() bool { return !has(ids[name]) })
	}
	if !has(ids["retry"]) {
		t.Error("a job that waits to be retried lost its body")
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.jobs WHERE id = $1 AND payload ->> 'n' = '1'`, ids["done"]).Scan(&n); err != nil || n != 1 {
		t.Errorf("the job lost more than its body: %d, %v", n, err)
	}
}
