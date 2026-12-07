package jobs_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/testutil"
)

type args struct {
	N int `json:"n"`
}

func setup(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	return pool
}

func fastOptions(t *testing.T) jobs.Options {
	return jobs.Options{Workers: 4, PollInterval: 20 * time.Millisecond, Lease: 600 * time.Millisecond, Log: testutil.Logger(t)}
}

func start(t *testing.T, q *jobs.Queue) {
	t.Helper()
	if err := q.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		q.Stop(ctx)
	})
}

type row struct {
	State     string
	Attempts  int
	LastError *string
}

func jobRow(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) row {
	t.Helper()
	var r row
	if err := pool.QueryRow(context.Background(),
		`SELECT state, attempts, last_error FROM deskdb.jobs WHERE id = $1`, id).
		Scan(&r.State, &r.Attempts, &r.LastError); err != nil {
		t.Fatalf("job %s: %v", id, err)
	}
	return r
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitState(t *testing.T, pool *pgxpool.Pool, id uuid.UUID, state string) row {
	t.Helper()
	var r row
	waitFor(t, "job "+id.String()+" to be "+state, func() bool {
		r = jobRow(t, pool, id)
		return r.State == state
	})
	return r
}

func TestEnqueueFollowsTheCallersTransaction(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	q := jobs.New(pool, fastOptions(t))
	var ran atomic.Int64
	kind := jobs.Register(q, "test.count", jobs.KindOptions{}, func(_ context.Context, j jobs.Job[args]) error {
		ran.Add(int64(j.Args.N))
		return nil
	})

	// A rolled-back change leaves no job behind.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := kind.Enqueue(ctx, tx, args{N: 100}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}

	var id uuid.UUID
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		id, err = kind.Enqueue(ctx, tx, args{N: 1})
		return err
	}); err != nil {
		t.Fatal(err)
	}

	start(t, q)
	r := waitState(t, pool, id, jobs.StateDone)
	if r.Attempts != 1 || ran.Load() != 1 {
		t.Fatalf("attempts %d, ran %d: want 1 and 1", r.Attempts, ran.Load())
	}
	var total int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.jobs`).Scan(&total); err != nil || total != 1 {
		t.Fatalf("jobs in table: %d (%v), want 1", total, err)
	}
}

func TestEnqueueManyAddsOneJobEach(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	q := jobs.New(pool, fastOptions(t))
	var ran atomic.Int64
	kind := jobs.Register(q, "test.many", jobs.KindOptions{}, func(_ context.Context, j jobs.Job[args]) error {
		ran.Add(int64(j.Args.N))
		return nil
	})
	var ids []uuid.UUID
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var err error
		ids, err = kind.EnqueueMany(ctx, tx, []args{{N: 1}, {N: 10}, {N: 100}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(ids) != 3 {
		t.Fatalf("got %d ids, want 3", len(ids))
	}
	start(t, q)
	for _, id := range ids {
		waitState(t, pool, id, jobs.StateDone)
	}
	if ran.Load() != 111 {
		t.Fatalf("ran %d, want 111", ran.Load())
	}
}

func TestConcurrentWorkersRunEachJobOnce(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	const n = 200

	var mu sync.Mutex
	runs := map[uuid.UUID]int{}
	var running, peak atomic.Int64
	handler := func(_ context.Context, j jobs.Job[args]) error {
		cur := running.Add(1)
		for {
			p := peak.Load()
			if cur <= p || peak.CompareAndSwap(p, cur) {
				break
			}
		}
		time.Sleep(2 * time.Millisecond)
		running.Add(-1)
		mu.Lock()
		runs[j.ID]++
		mu.Unlock()
		return nil
	}

	// Two queues stand for two processes sharing the database.
	var kind jobs.Kind[args]
	for range 2 {
		q := jobs.New(pool, fastOptions(t))
		kind = jobs.Register(q, "test.once", jobs.KindOptions{}, handler)
		start(t, q)
	}
	for i := range n {
		if _, err := kind.Enqueue(ctx, pool, args{N: i}); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "every job to run", func() bool {
		var done int
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.jobs WHERE state = 'done'`).Scan(&done)
		return done == n
	})
	mu.Lock()
	defer mu.Unlock()
	if len(runs) != n {
		t.Fatalf("%d distinct jobs ran, want %d", len(runs), n)
	}
	for id, c := range runs {
		if c != 1 {
			t.Fatalf("job %s ran %d times", id, c)
		}
	}
	if p := peak.Load(); p > 8 {
		t.Fatalf("%d jobs ran at once with 2×4 workers", p)
	}
}

func TestFailedJobsAreRetriedThenDead(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	q := jobs.New(pool, fastOptions(t))
	var attempts atomic.Int64
	opts := jobs.KindOptions{MaxAttempts: 3, Backoff: 10 * time.Millisecond}
	flaky := jobs.Register(q, "test.flaky", opts, func(_ context.Context, j jobs.Job[args]) error {
		attempts.Add(1)
		if j.Attempt < 2 {
			return errors.New("not yet")
		}
		return nil
	})
	broken := jobs.Register(q, "test.broken", opts, func(context.Context, jobs.Job[args]) error {
		return errors.New("always broken")
	})
	permanent := jobs.Register(q, "test.permanent", opts, func(context.Context, jobs.Job[args]) error {
		return jobs.Permanent(errors.New("bad input"))
	})
	panics := jobs.Register(q, "test.panics", jobs.KindOptions{MaxAttempts: 1}, func(context.Context, jobs.Job[args]) error {
		panic("boom")
	})
	skipped := jobs.Register(q, "test.skipped", opts, func(context.Context, jobs.Job[args]) error {
		return jobs.Skip("nothing to do")
	})

	ids := map[string]uuid.UUID{}
	for name, k := range map[string]jobs.Kind[args]{
		"flaky": flaky, "broken": broken, "permanent": permanent, "panics": panics, "skipped": skipped,
	} {
		id, err := k.Enqueue(ctx, pool, args{})
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = id
	}
	start(t, q)

	if r := waitState(t, pool, ids["flaky"], jobs.StateDone); r.Attempts != 2 {
		t.Errorf("flaky: %d attempts, want 2", r.Attempts)
	}
	if r := waitState(t, pool, ids["broken"], jobs.StateDead); r.Attempts != 3 || r.LastError == nil || *r.LastError != "always broken" {
		t.Errorf("broken: %+v, want 3 attempts and the error kept", r)
	}
	if r := waitState(t, pool, ids["permanent"], jobs.StateDead); r.Attempts != 1 {
		t.Errorf("permanent: %d attempts, want 1", r.Attempts)
	}
	if r := waitState(t, pool, ids["panics"], jobs.StateDead); r.LastError == nil || *r.LastError != "panic: boom" {
		t.Errorf("panics: %+v", r)
	}
	if r := waitState(t, pool, ids["skipped"], jobs.StateSkipped); r.LastError == nil || *r.LastError != "nothing to do" {
		t.Errorf("skipped: %+v", r)
	}

	counts, err := jobs.Counts(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if counts[jobs.StateDead] != 3 || counts[jobs.StateQueued] != 0 {
		t.Errorf("counts %v: want 3 dead and none queued", counts)
	}
}

func TestBackoffDelaysTheNextAttempt(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	q := jobs.New(pool, fastOptions(t))
	k := jobs.Register(q, "test.slowretry", jobs.KindOptions{Backoff: time.Hour}, func(context.Context, jobs.Job[args]) error {
		return errors.New("try later")
	})
	id, err := k.Enqueue(ctx, pool, args{})
	if err != nil {
		t.Fatal(err)
	}
	start(t, q)
	waitState(t, pool, id, jobs.StateFailed)
	var wait time.Duration
	if err := pool.QueryRow(ctx, `SELECT run_at - now() FROM deskdb.jobs WHERE id = $1`, id).Scan(&wait); err != nil {
		t.Fatal(err)
	}
	if wait < 50*time.Minute || wait > 70*time.Minute {
		t.Fatalf("next attempt in %s, want about an hour", wait)
	}
	time.Sleep(100 * time.Millisecond)
	if r := jobRow(t, pool, id); r.Attempts != 1 {
		t.Fatalf("%d attempts during the backoff, want 1", r.Attempts)
	}
}

func TestRunAtDelaysAJob(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	q := jobs.New(pool, fastOptions(t))
	k := jobs.Register(q, "test.later", jobs.KindOptions{}, func(context.Context, jobs.Job[args]) error { return nil })
	later, err := k.Enqueue(ctx, pool, args{}, jobs.RunAt(time.Now().Add(time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	soon, err := k.Enqueue(ctx, pool, args{})
	if err != nil {
		t.Fatal(err)
	}
	start(t, q)
	waitState(t, pool, soon, jobs.StateDone)
	if r := jobRow(t, pool, later); r.State != jobs.StateQueued {
		t.Fatalf("a job due in an hour is %s", r.State)
	}
}

func TestCrashedWorkersJobIsReclaimed(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()

	// A job claimed by a worker that died: running, with a lease that ran out.
	id := uuid.New()
	if _, err := pool.Exec(ctx, `
		INSERT INTO deskdb.jobs (id, kind, payload, state, attempts, max_attempts, claim_token, lease_until)
		VALUES ($1, 'test.reclaim', '{"n": 7}', 'running', 1, 5, gen_random_uuid(), now() - interval '1 second')`, id); err != nil {
		t.Fatal(err)
	}
	// And one whose last attempt crashed too: it has no attempts left.
	last := uuid.New()
	if _, err := pool.Exec(ctx, `
		INSERT INTO deskdb.jobs (id, kind, payload, state, attempts, max_attempts, claim_token, lease_until)
		VALUES ($1, 'test.reclaim', '{}', 'running', 3, 3, gen_random_uuid(), now() - interval '1 second')`, last); err != nil {
		t.Fatal(err)
	}

	q := jobs.New(pool, fastOptions(t))
	var got atomic.Int64
	jobs.Register(q, "test.reclaim", jobs.KindOptions{}, func(_ context.Context, j jobs.Job[args]) error {
		got.Store(int64(j.Args.N*10 + j.Attempt))
		return nil
	})
	start(t, q)
	waitState(t, pool, id, jobs.StateDone)
	if got.Load() != 72 {
		t.Fatalf("handler saw %d, want args 7 on attempt 2", got.Load())
	}
	if r := waitState(t, pool, last, jobs.StateDead); r.LastError == nil {
		t.Fatal("the dead job does not say why")
	}
}

func TestLongJobKeepsItsLease(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	opts := fastOptions(t)
	opts.Lease = 300 * time.Millisecond
	var runs atomic.Int64
	var kind jobs.Kind[args]
	for range 2 {
		q := jobs.New(pool, opts)
		kind = jobs.Register(q, "test.long", jobs.KindOptions{}, func(ctx context.Context, _ jobs.Job[args]) error {
			runs.Add(1)
			select {
			case <-time.After(time.Second):
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		start(t, q)
	}
	id, err := kind.Enqueue(ctx, pool, args{})
	if err != nil {
		t.Fatal(err)
	}
	r := waitState(t, pool, id, jobs.StateDone)
	if runs.Load() != 1 || r.Attempts != 1 {
		t.Fatalf("ran %d times in %d attempts while renewing its lease, want once", runs.Load(), r.Attempts)
	}
}

func TestShutdownLetsRunningJobsFinish(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	q := jobs.New(pool, fastOptions(t))
	started := make(chan struct{})
	k := jobs.Register(q, "test.finish", jobs.KindOptions{}, func(context.Context, jobs.Job[args]) error {
		close(started)
		time.Sleep(200 * time.Millisecond)
		return nil
	})
	id, err := k.Enqueue(ctx, pool, args{})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Start(ctx); err != nil {
		t.Fatal(err)
	}
	<-started
	stopCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	q.Stop(stopCtx)
	if r := jobRow(t, pool, id); r.State != jobs.StateDone {
		t.Fatalf("after a graceful stop the job is %s, want done", r.State)
	}
}

func TestShutdownReleasesJobsThatDoNotFinishInTime(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	q := jobs.New(pool, fastOptions(t))
	started := make(chan struct{})
	var once sync.Once
	k := jobs.Register(q, "test.release", jobs.KindOptions{}, func(ctx context.Context, _ jobs.Job[args]) error {
		once.Do(func() { close(started) })
		<-ctx.Done()
		return ctx.Err()
	})
	id, err := k.Enqueue(ctx, pool, args{})
	if err != nil {
		t.Fatal(err)
	}
	// The server's own context ends first, as on SIGTERM; the job keeps
	// running until Stop's deadline.
	serverCtx, serverCancel := context.WithCancel(ctx)
	if err := q.Start(serverCtx); err != nil {
		t.Fatal(err)
	}
	<-started
	serverCancel()
	stopCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	q.Stop(stopCtx)

	r := jobRow(t, pool, id)
	if r.State != jobs.StateQueued || r.Attempts != 0 {
		t.Fatalf("released job is %s after %d attempts, want queued with none counted", r.State, r.Attempts)
	}

	// The next start picks it up.
	q2 := jobs.New(pool, fastOptions(t))
	jobs.Register(q2, "test.release", jobs.KindOptions{}, func(context.Context, jobs.Job[args]) error { return nil })
	start(t, q2)
	waitState(t, pool, id, jobs.StateDone)
}

func TestRecurringScheduleSurvivesRestartWithoutDoubleRuns(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	var runs atomic.Int64

	newQueue := func() *jobs.Queue {
		q := jobs.New(pool, fastOptions(t))
		k := jobs.Register(q, "test.recurring", jobs.KindOptions{}, func(_ context.Context, j jobs.Job[args]) error {
			if j.Args.N != 42 {
				return jobs.Permanent(errors.New("wrong arguments"))
			}
			runs.Add(1)
			return nil
		})
		if err := k.Every("test-hourly", "@hourly", args{N: 42}); err != nil {
			t.Fatal(err)
		}
		return q
	}
	nextRun := func() time.Time {
		var at time.Time
		if err := pool.QueryRow(ctx, `SELECT next_run_at FROM deskdb.job_schedules WHERE name = 'test-hourly'`).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}

	// Two processes start with the same schedule; neither runs it yet.
	q1, q2 := newQueue(), newQueue()
	start(t, q1)
	start(t, q2)
	first := nextRun()
	if first.Before(time.Now()) || first.Minute() != 0 {
		t.Fatalf("next run %s is not the next full hour", first)
	}

	// Make the schedule due, as if the hour had passed, perhaps while the
	// server was down for several hours.
	if _, err := pool.Exec(ctx, `UPDATE deskdb.job_schedules SET next_run_at = now() - interval '5 hours'`); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the scheduled run", func() bool { return runs.Load() == 1 })
	// Both processes tick several more times; the run is not repeated.
	time.Sleep(200 * time.Millisecond)
	if n := runs.Load(); n != 1 {
		t.Fatalf("schedule ran %d times for one due time", n)
	}
	if next := nextRun(); !next.After(time.Now()) {
		t.Fatalf("next run %s was not moved forward", next)
	}

	// A restart keeps the next run where it is.
	before := nextRun()
	stopCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	q1.Stop(stopCtx)
	q2.Stop(stopCtx)
	q3 := newQueue()
	start(t, q3)
	if after := nextRun(); !after.Equal(before) {
		t.Fatalf("restart moved the next run from %s to %s", before, after)
	}
	time.Sleep(100 * time.Millisecond)
	if n := runs.Load(); n != 1 {
		t.Fatalf("restart ran the schedule again (%d runs)", n)
	}
	var scheduled int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.jobs WHERE schedule = 'test-hourly'`).Scan(&scheduled); err != nil || scheduled != 1 {
		t.Fatalf("%d scheduled jobs (%v), want 1", scheduled, err)
	}
}

func TestScheduleWaitsForItsPreviousRun(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	q := jobs.New(pool, fastOptions(t))
	release := make(chan struct{})
	var runs atomic.Int64
	k := jobs.Register(q, "test.slow", jobs.KindOptions{}, func(context.Context, jobs.Job[args]) error {
		runs.Add(1)
		<-release
		return nil
	})
	if err := k.Every("test-every-second", "@every 1s", args{}); err != nil {
		t.Fatal(err)
	}
	start(t, q)
	waitFor(t, "the first run", func() bool { return runs.Load() == 1 })
	time.Sleep(2500 * time.Millisecond)
	if n := runs.Load(); n != 1 {
		t.Fatalf("%d runs started while the first was unfinished", n)
	}
	var waiting int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.jobs WHERE state <> 'running'`).Scan(&waiting); err != nil || waiting != 0 {
		t.Fatalf("%d runs piled up (%v)", waiting, err)
	}
	close(release)
}

func TestChangedSpecMovesTheNextRunAndOldSchedulesGo(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `
		INSERT INTO deskdb.job_schedules (name, kind, spec, next_run_at) VALUES
			('test-moved', 'test.noop', '@daily', now() + interval '20 hours'),
			('test-gone', 'test.noop', '@daily', now() + interval '20 hours')`); err != nil {
		t.Fatal(err)
	}
	q := jobs.New(pool, fastOptions(t))
	k := jobs.Register(q, "test.noop", jobs.KindOptions{}, func(context.Context, jobs.Job[args]) error { return nil })
	if err := k.Every("test-moved", "@hourly", args{}); err != nil {
		t.Fatal(err)
	}
	start(t, q)
	var next time.Time
	if err := pool.QueryRow(ctx, `SELECT next_run_at FROM deskdb.job_schedules WHERE name = 'test-moved'`).Scan(&next); err != nil {
		t.Fatal(err)
	}
	if time.Until(next) > time.Hour {
		t.Fatalf("changed spec kept the old next run %s", next)
	}
	var gone int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.job_schedules WHERE name = 'test-gone'`).Scan(&gone); err != nil || gone != 0 {
		t.Fatalf("schedule removed from the code is still there (%v)", err)
	}
}

func TestOldFinishedJobsArePruned(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `
		INSERT INTO deskdb.jobs (kind, state, max_attempts, finished_at) VALUES
			('test.x', 'done', 1, now() - interval '8 days'),
			('test.x', 'done', 1, now() - interval '1 day'),
			('test.x', 'dead', 1, now() - interval '8 days'),
			('test.x', 'dead', 1, now() - interval '31 days')`); err != nil {
		t.Fatal(err)
	}
	q := jobs.New(pool, fastOptions(t))
	if err := q.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.jobs`).Scan(&left); err != nil || left != 2 {
		t.Fatalf("%d jobs left (%v), want the recent done one and the 8-day-old dead one", left, err)
	}
}

func TestObserverSeesOutcomes(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	opts := fastOptions(t)
	var mu sync.Mutex
	seen := map[string]int{}
	opts.Observer = func(kind, outcome string, _ time.Duration) {
		mu.Lock()
		seen[kind+"/"+outcome]++
		mu.Unlock()
	}
	q := jobs.New(pool, opts)
	k := jobs.Register(q, "test.observed", jobs.KindOptions{MaxAttempts: 2, Backoff: time.Millisecond}, func(_ context.Context, j jobs.Job[args]) error {
		if j.Args.N == 1 {
			return errors.New("no")
		}
		return nil
	})
	for _, n := range []int{0, 1} {
		if _, err := k.Enqueue(ctx, pool, args{N: n}); err != nil {
			t.Fatal(err)
		}
	}
	start(t, q)
	waitFor(t, "outcomes", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return seen["test.observed/done"] == 1 && seen["test.observed/failed"] == 1 && seen["test.observed/dead"] == 1
	})
}

func TestRegisterAfterStartPanics(t *testing.T) {
	pool := setup(t)
	q := jobs.New(pool, fastOptions(t))
	start(t, q)
	defer func() {
		if recover() == nil {
			t.Fatal("Register after Start did not panic")
		}
	}()
	jobs.Register(q, "test.late", jobs.KindOptions{}, func(context.Context, jobs.Job[args]) error { return nil })
}

func TestHigherPriorityKindsGoFirst(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	opts := fastOptions(t)
	opts.Workers = 1
	q := jobs.New(pool, opts)
	var mu sync.Mutex
	var order []string
	note := func(name string) func(context.Context, jobs.Job[args]) error {
		return func(context.Context, jobs.Job[args]) error {
			mu.Lock()
			order = append(order, name)
			mu.Unlock()
			return nil
		}
	}
	bulk := jobs.Register(q, "test.bulk", jobs.KindOptions{}, note("bulk"))
	mail := jobs.Register(q, "test.mail", jobs.KindOptions{Priority: 10}, note("mail"))
	if _, err := bulk.EnqueueMany(ctx, pool, []args{{1}, {2}, {3}}); err != nil {
		t.Fatal(err)
	}
	if _, err := mail.Enqueue(ctx, pool, args{}); err != nil {
		t.Fatal(err)
	}
	start(t, q)
	waitFor(t, "four jobs", func() bool { mu.Lock(); defer mu.Unlock(); return len(order) == 4 })
	if order[0] != "mail" {
		t.Fatalf("order %v: the mail job waited behind bulk jobs", order)
	}
}

func TestMaxConcurrentLeavesWorkersFree(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	q := jobs.New(pool, fastOptions(t)) // four workers
	var active, peak atomic.Int64
	release := make(chan struct{})
	bulk := jobs.Register(q, "test.bulk", jobs.KindOptions{MaxConcurrent: jobs.AllButOne},
		func(ctx context.Context, _ jobs.Job[args]) error {
			n := active.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			defer active.Add(-1)
			select {
			case <-release:
			case <-ctx.Done():
			}
			return nil
		})
	var quick atomic.Int64
	fast := jobs.Register(q, "test.fast", jobs.KindOptions{}, func(context.Context, jobs.Job[args]) error {
		quick.Add(1)
		return nil
	})
	ids, err := bulk.EnqueueMany(ctx, pool, []args{{1}, {2}, {3}, {4}, {5}, {6}})
	if err != nil {
		t.Fatal(err)
	}
	_ = ids
	start(t, q)
	waitFor(t, "three bulk jobs running", func() bool { return active.Load() == 3 })
	// A fourth worker is free for other kinds while bulk jobs hold three.
	if _, err := fast.Enqueue(ctx, pool, args{}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the fast job", func() bool { return quick.Load() == 1 })
	time.Sleep(150 * time.Millisecond)
	if peak.Load() != 3 {
		t.Fatalf("%d bulk jobs ran at once, want at most 3", peak.Load())
	}
	close(release)
}

func TestLostLeaseCancelsTheAttemptAndRecordsNothing(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	q := jobs.New(pool, fastOptions(t))
	started := make(chan struct{})
	cancelled := make(chan struct{})
	kind := jobs.Register(q, "test.lost", jobs.KindOptions{}, func(ctx context.Context, _ jobs.Job[args]) error {
		close(started)
		<-ctx.Done()
		close(cancelled)
		return ctx.Err()
	})
	id, err := kind.Enqueue(ctx, pool, args{})
	if err != nil {
		t.Fatal(err)
	}
	start(t, q)
	<-started
	// Another worker takes the job over: the claim token changes.
	if _, err := pool.Exec(ctx, `UPDATE deskdb.jobs SET claim_token = gen_random_uuid() WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("the handler was not cancelled after the lease was lost")
	}
	time.Sleep(100 * time.Millisecond)
	if r := jobRow(t, pool, id); r.State != "running" {
		t.Fatalf("the outcome of a lost attempt was recorded: %+v", r)
	}
}

func TestPausedKindsWaitAndOthersRun(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	q := jobs.New(pool, fastOptions(t))
	var held, free atomic.Int64
	heldKind := jobs.Register(q, "test.held", jobs.KindOptions{}, func(context.Context, jobs.Job[args]) error {
		held.Add(1)
		return nil
	})
	freeKind := jobs.Register(q, "test.free", jobs.KindOptions{}, func(context.Context, jobs.Job[args]) error {
		free.Add(1)
		return nil
	})
	var paused atomic.Bool
	paused.Store(true)
	q.SetPause(func(kind string) bool { return paused.Load() && kind == "test.held" })
	start(t, q)

	heldID, err := heldKind.Enqueue(ctx, pool, args{})
	if err != nil {
		t.Fatal(err)
	}
	freeID, err := freeKind.Enqueue(ctx, pool, args{})
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, pool, freeID, "done")
	time.Sleep(200 * time.Millisecond) // several polls
	if r := jobRow(t, pool, heldID); r.State != "queued" || held.Load() != 0 {
		t.Fatalf("the paused kind ran: %+v, %d runs", r, held.Load())
	}
	paused.Store(false)
	waitState(t, pool, heldID, "done")
	if held.Load() != 1 || free.Load() != 1 {
		t.Fatalf("runs: held %d, free %d", held.Load(), free.Load())
	}
}

func TestKindPolicyIsDeclaredAtRegister(t *testing.T) {
	q := jobs.New(setup(t), fastOptions(t))
	noop := func(context.Context, jobs.Job[args]) error { return nil }
	jobs.Register(q, "test.plain", jobs.KindOptions{}, noop)
	jobs.Register(q, "test.keep", jobs.KindOptions{ReadOnly: jobs.ReadOnlyKeep}, noop)
	jobs.Register(q, "test.backup", jobs.KindOptions{ReadOnly: jobs.ReadOnlyBackup, PausesHeavy: true}, noop)
	for _, c := range []struct {
		kind    string
		blocked bool
		want    bool
	}{
		{"test.plain", false, true}, {"test.keep", true, false},
		{"test.backup", false, false}, {"test.backup", true, true}, {"unknown.kind", false, true},
	} {
		if got := q.PausesReadOnly(c.kind, c.blocked); got != c.want {
			t.Errorf("PausesReadOnly(%s, %v) = %v", c.kind, c.blocked, got)
		}
	}
	if got := q.HeavyPausingKinds(); len(got) != 1 || got[0] != "test.backup" {
		t.Errorf("heavy pausing kinds %v", got)
	}
	if got := q.ReadOnlyKept(); len(got) != 1 || got[0] != "test.keep" {
		t.Errorf("kept kinds %v", got)
	}
}

// M5 review S1: two processes share the table. Each claims only its own kinds,
// a job of the other's kind waits for it, and both keep every schedule.
func TestTwoProcessesSplitTheKinds(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	var servedBy, maintainedBy atomic.Value
	build := func(name string) (*jobs.Queue, jobs.Kind[args], jobs.Kind[args]) {
		q := jobs.New(pool, fastOptions(t))
		app := jobs.Register(q, "test.app", jobs.KindOptions{}, func(context.Context, jobs.Job[args]) error {
			servedBy.Store(name)
			return nil
		})
		owner := jobs.Register(q, "test.owner", jobs.KindOptions{}, func(context.Context, jobs.Job[args]) error {
			maintainedBy.Store(name)
			return nil
		})
		if err := owner.Every("test-owner-schedule", "@every 1h", args{}); err != nil {
			t.Fatal(err)
		}
		return q, app, owner
	}
	serveQ, appKind, ownerKind := build("serve")
	serveQ.SetClaimable(func(kind string) bool { return kind != "test.owner" })
	start(t, serveQ)

	appID, err := appKind.Enqueue(ctx, pool, args{})
	if err != nil {
		t.Fatal(err)
	}
	ownerID, err := ownerKind.Enqueue(ctx, pool, args{})
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, pool, appID, "done")
	time.Sleep(200 * time.Millisecond) // several polls
	if r := jobRow(t, pool, ownerID); r.State != "queued" {
		t.Fatalf("serve ran a kind it leaves to the other process: %+v", r)
	}
	schedules := func() int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.job_schedules WHERE name = 'test-owner-schedule'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := schedules(); n != 0 {
		t.Fatalf("serve wrote the schedule of a kind it does not claim: %d", n)
	}

	maintainQ, _, _ := build("maintain")
	maintainQ.SetClaimable(func(kind string) bool { return kind == "test.owner" })
	start(t, maintainQ)
	waitState(t, pool, ownerID, "done")
	if got := maintainedBy.Load(); got != "maintain" {
		t.Fatalf("the owner kind ran in %v", got)
	}
	if got := servedBy.Load(); got != "serve" {
		t.Fatalf("the app kind ran in %v", got)
	}
	if n := schedules(); n != 1 {
		t.Fatalf("maintain did not write its schedule: %d", n)
	}
	// A restart of serve, which knows nothing of the owner kind's schedule
	// any more, leaves it alone.
	again := jobs.New(pool, fastOptions(t))
	jobs.Register(again, "test.app", jobs.KindOptions{}, func(context.Context, jobs.Job[args]) error { return nil })
	again.SetClaimable(func(kind string) bool { return kind != "test.owner" })
	start(t, again)
	if n := schedules(); n != 1 {
		t.Fatalf("serve removed the other process's schedule: %d", n)
	}
}
