package jobs_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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
