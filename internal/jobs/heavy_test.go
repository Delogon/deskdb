package jobs_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/testutil"
)

func heavyRunner(t *testing.T, o jobs.RunnerOptions) *jobs.Runner {
	t.Helper()
	pool := setup(t)
	if o.Poll == 0 {
		o.Poll = 20 * time.Millisecond
	}
	o.Log = testutil.Logger(t)
	return jobs.NewRunner(pool, o)
}

func TestHeavyRunsOneAtATime(t *testing.T) {
	r := heavyRunner(t, jobs.RunnerOptions{})
	ctx := context.Background()
	var running, most atomic.Int32
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := r.Heavy(ctx, jobs.HeavyJob{Kind: jobs.HeavyIndexBuild, Run: func(ctx context.Context, p jobs.Progress) error {
				n := running.Add(1)
				defer running.Add(-1)
				for {
					m := most.Load()
					if n <= m || most.CompareAndSwap(m, n) {
						break
					}
				}
				p.Set(1, 2, "building")
				time.Sleep(50 * time.Millisecond)
				return p.Checkpoint(ctx)
			}})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if most.Load() != 1 {
		t.Fatalf("at most %d heavy jobs ran at once, want 1", most.Load())
	}
	open, err := r.Open(ctx, nil)
	if err != nil || len(open) != 0 {
		t.Fatalf("open after the end: %v %v", open, err)
	}
}

func TestHeavyCancel(t *testing.T) {
	r := heavyRunner(t, jobs.RunnerOptions{})
	ctx := context.Background()
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- r.Heavy(ctx, jobs.HeavyJob{Kind: jobs.HeavyIndexBuild, Run: func(ctx context.Context, p jobs.Progress) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		}})
	}()
	<-started
	open, err := r.Open(ctx, nil)
	if err != nil || len(open) != 1 || open[0].State != jobs.HeavyRunning {
		t.Fatalf("open: %+v %v", open, err)
	}
	if ok, err := r.Cancel(ctx, open[0].ID); err != nil || !ok {
		t.Fatalf("cancel: %v %v", ok, err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, jobs.ErrCancelled) {
			t.Fatalf("err = %v, want ErrCancelled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the job did not stop")
	}
	st, err := r.Get(ctx, open[0].ID)
	if err != nil || st.State != jobs.HeavyCancelled {
		t.Fatalf("state: %+v %v", st, err)
	}
}

func TestHeavyDiskAndProgress(t *testing.T) {
	var full atomic.Bool
	r := heavyRunner(t, jobs.RunnerOptions{Disk: func(_ context.Context, need int64) error {
		if need > 100 || full.Load() {
			return jobs.ErrDiskGuard
		}
		return nil
	}})
	ctx := context.Background()
	ran := false
	err := r.Heavy(ctx, jobs.HeavyJob{Kind: jobs.HeavyIndexBuild, Need: 1000, Run: func(context.Context, jobs.Progress) error {
		ran = true
		return nil
	}})
	if !errors.Is(err, jobs.ErrDiskGuard) || ran {
		t.Fatalf("too little disk: err %v, ran %v", err, ran)
	}
	err = r.Heavy(ctx, jobs.HeavyJob{Kind: jobs.HeavyIndexBuild, Need: 10, Run: func(ctx context.Context, p jobs.Progress) error {
		p.Set(5, 10, "half")
		full.Store(true)
		<-ctx.Done()
		return ctx.Err()
	}})
	if !errors.Is(err, jobs.ErrDiskGuard) {
		t.Fatalf("guard trip while running: err %v", err)
	}
}

func TestHeavyWaitsWhileBusy(t *testing.T) {
	var busy atomic.Bool
	busy.Store(true)
	r := heavyRunner(t, jobs.RunnerOptions{Busy: func(context.Context) (bool, error) { return busy.Load(), nil }})
	var ran atomic.Bool
	done := make(chan error, 1)
	go func() {
		done <- r.Heavy(context.Background(), jobs.HeavyJob{Kind: jobs.HeavyIndexBuild, Run: func(context.Context, jobs.Progress) error {
			ran.Store(true)
			return nil
		}})
	}()
	time.Sleep(200 * time.Millisecond)
	if ran.Load() {
		t.Fatal("the job ran while a backup was running")
	}
	busy.Store(false)
	if err := <-done; err != nil || !ran.Load() {
		t.Fatalf("after the backup: err %v, ran %v", err, ran.Load())
	}
}

func TestHeavyCancelWhileQueued(t *testing.T) {
	r := heavyRunner(t, jobs.RunnerOptions{})
	ctx := context.Background()
	release := make(chan struct{})
	started := make(chan struct{})
	first := make(chan error, 1)
	go func() {
		first <- r.Heavy(ctx, jobs.HeavyJob{Kind: jobs.HeavyIndexBuild, Run: func(context.Context, jobs.Progress) error {
			close(started)
			<-release
			return nil
		}})
	}()
	<-started
	second := make(chan error, 1)
	go func() {
		second <- r.Heavy(ctx, jobs.HeavyJob{Kind: jobs.HeavyIndexBuild, Run: func(context.Context, jobs.Progress) error {
			t.Error("a cancelled job ran")
			return nil
		}})
	}()
	var queued jobs.HeavyStatus
	for range 200 {
		open, err := r.Open(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(open) == 2 {
			queued = open[1]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if queued.State != jobs.HeavyQueued {
		t.Fatalf("second job: %+v", queued)
	}
	if ok, err := r.Cancel(ctx, queued.ID); err != nil || !ok {
		t.Fatalf("cancel: %v %v", ok, err)
	}
	select {
	case err := <-second:
		if !errors.Is(err, jobs.ErrCancelled) {
			t.Fatalf("err = %v, want ErrCancelled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the queued job did not stop while the lane was busy")
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
}

func TestHeavyPanicEndsTheRow(t *testing.T) {
	r := heavyRunner(t, jobs.RunnerOptions{})
	ctx := context.Background()
	func() {
		defer func() { _ = recover() }()
		_ = r.Heavy(ctx, jobs.HeavyJob{Kind: jobs.HeavyIndexBuild, Run: func(context.Context, jobs.Progress) error {
			panic("boom")
		}})
	}()
	open, err := r.Open(ctx, nil)
	if err != nil || len(open) != 0 {
		t.Fatalf("open after a panic: %+v %v", open, err)
	}
	// The lane is free again.
	if err := r.Heavy(ctx, jobs.HeavyJob{Kind: jobs.HeavyIndexBuild, Run: func(context.Context, jobs.Progress) error { return nil }}); err != nil {
		t.Fatal(err)
	}
}

// M7 review C2: a heavy job neither holds a queue worker nor, while it waits
// for the lane, a connection. With a single worker, other jobs run while a
// heavy job waits and works.
func TestHeavyLeavesTheWorkerFree(t *testing.T) {
	pool := setup(t)
	r := jobs.NewRunner(pool, jobs.RunnerOptions{Poll: 20 * time.Millisecond, Log: testutil.Logger(t)})
	o := fastOptions(t)
	o.Workers = 1
	q := jobs.New(pool, o)
	release := make(chan struct{})
	var started atomic.Int32
	heavy := jobs.Register(q, "test.heavy", jobs.KindOptions{MaxAttempts: 1}, func(ctx context.Context, _ jobs.Job[args]) error {
		return r.Heavy(ctx, jobs.HeavyJob{Kind: jobs.HeavyIndexBuild, Run: func(context.Context, jobs.Progress) error {
			started.Add(1)
			<-release
			return nil
		}})
	})
	light := jobs.Register(q, "test.light", jobs.KindOptions{MaxAttempts: 1}, func(context.Context, jobs.Job[args]) error { return nil })
	start(t, q)
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free) // before the queue stops, also when the test fails
	ctx := context.Background()
	first, err := heavy.Enqueue(ctx, pool, args{N: 1})
	if err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, 10*time.Second, "the heavy job to start", func() bool { return started.Load() == 1 })
	// A second job of the heavy kind is not claimed while one runs.
	second, err := heavy.Enqueue(ctx, pool, args{N: 2})
	if err != nil {
		t.Fatal(err)
	}
	id, err := light.Enqueue(ctx, pool, args{})
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, pool, id, jobs.StateDone)
	if st := jobRow(t, pool, second).State; st != jobs.StateQueued {
		t.Fatalf("second heavy job: %s, want queued while the first runs", st)
	}
	free()
	waitState(t, pool, first, jobs.StateDone)
	waitState(t, pool, second, jobs.StateDone)
}

func TestHeavyWaitsWithoutAConnection(t *testing.T) {
	base := setup(t)
	ctx := context.Background()
	cfg := base.Config()
	cfg.MaxConns = 2
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	r := jobs.NewRunner(pool, jobs.RunnerOptions{Poll: 20 * time.Millisecond, Log: testutil.Logger(t)})
	release := make(chan struct{})
	started := make(chan struct{})
	first := make(chan error, 1)
	go func() {
		first <- r.Heavy(ctx, jobs.HeavyJob{Kind: jobs.HeavyIndexBuild, Run: func(context.Context, jobs.Progress) error {
			close(started)
			<-release
			return nil
		}})
	}()
	<-started
	second := make(chan error, 1)
	go func() {
		second <- r.Heavy(ctx, jobs.HeavyJob{Kind: jobs.HeavyIndexBuild, Run: func(context.Context, jobs.Progress) error { return nil }})
	}()
	testutil.Eventually(t, 10*time.Second, "the second job to queue", func() bool {
		open, err := r.Open(ctx, nil)
		return err == nil && len(open) == 2
	})
	// The running job holds one of the two connections; the waiting one
	// holds none, so the other is free.
	actx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if conn, err := pool.Acquire(actx); err != nil {
		t.Errorf("no connection left while a heavy job waits: %v", err)
	} else {
		conn.Release()
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
}

// A queued job whose waiter stopped touching its row (its process ended) is
// marked failed, so that it does not hold up the jobs behind it.
func TestHeavyRecoverStaleQueued(t *testing.T) {
	pool := setup(t)
	r := jobs.NewRunner(pool, jobs.RunnerOptions{Poll: 20 * time.Millisecond, Log: testutil.Logger(t)})
	ctx := context.Background()
	var fresh, stale uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO deskdb.heavy_jobs (kind) VALUES ('index.build') RETURNING id`).Scan(&fresh); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO deskdb.heavy_jobs (kind, updated_at) VALUES ('index.build', now() - interval '1 hour') RETURNING id`).Scan(&stale); err != nil {
		t.Fatal(err)
	}
	if err := r.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[uuid.UUID]string{fresh: jobs.HeavyQueued, stale: jobs.HeavyFailed} {
		st, err := r.Get(ctx, id)
		if err != nil || st.State != want {
			t.Fatalf("job %s: %+v %v, want %s", id, st, err, want)
		}
	}
}
