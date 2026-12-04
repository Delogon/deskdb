package app

// Operations (#86): what /readyz checks and how the server stops.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/httpx"
)

// minHeartbeatAge is the shortest time the job queue may go without its
// maintenance loop running before /readyz calls it stuck. The loop runs every
// poll interval, normally a second.
const minHeartbeatAge = 30 * time.Second

// readiness registers the checks behind /readyz: the database, no pending
// migrations, the job queue's heartbeat and attachment storage. It does
// nothing when the app was built without a database.
func (a *App) readiness(s *httpx.Server) {
	if a.pool == nil {
		return
	}
	s.AddReadiness("database", func(ctx context.Context) error {
		return a.pool.Ping(ctx)
	})
	s.AddReadiness("migrations", func(ctx context.Context) error {
		migrations, err := db.LoadMigrations()
		if err != nil {
			return err
		}
		pending, err := migrations.Status(ctx, a.pool)
		if err != nil {
			return err
		}
		if len(pending) > 0 {
			return fmt.Errorf("%d migration(s) are not applied", len(pending))
		}
		return nil
	})
	s.AddReadiness("jobs", func(context.Context) error {
		beat := a.Jobs.Heartbeat()
		if beat.IsZero() {
			return errors.New("the job queue has not started")
		}
		limit := max(minHeartbeatAge, 10*a.Jobs.PollInterval())
		if age := time.Since(beat); age > limit {
			return fmt.Errorf("the job queue has not run for %s", age.Round(time.Second))
		}
		return nil
	})
	s.AddReadiness("storage", a.Attachments.Ping)
}

// Shutdown stops the server in order, all within timeout (docs/OPERATIONS.md):
//
//  1. /readyz starts failing. For ShutdownDelay (part of timeout) the
//     listeners stay open, so that a load balancer sees the 503.
//  2. The listeners stop accepting; running requests may finish, and are cut
//     off when the time for them is used up.
//  3. Realtime connections are closed with the "going away" code, so clients
//     reconnect (to another instance, or to this one after it starts again).
//  4. Running jobs get the rest of the timeout to finish, less a short
//     reserve for cancelling them; those that do not finish are handed back
//     to the queue.
//
// The caller closes the database pool afterwards. Shutdown returns the errors
// that came up, joined.
func (a *App) Shutdown(timeout time.Duration, drain func(), servers ...*http.Server) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if drain != nil {
		drain()
	}
	// The delay never takes more than half of the budget.
	if delay := min(a.cfg.ShutdownDelay, timeout/2); delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
		}
	}

	var (
		mu   sync.Mutex
		errs []error
		wg   sync.WaitGroup
	)
	for _, srv := range servers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Shutdown closes the listener at once and waits for the
			// requests that are running.
			err := srv.Shutdown(ctx)
			if err != nil {
				_ = srv.Close() // too slow: cut the rest off
			}
			if err != nil && !errors.Is(err, context.DeadlineExceeded) {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
			if errors.Is(err, context.DeadlineExceeded) {
				a.log.Warn("some requests did not finish in time and were cut off", "timeout", timeout)
			}
		}()
	}
	// Realtime connections are hijacked, so Shutdown does not wait for them;
	// closing them now tells clients to reconnect elsewhere while the last
	// requests finish.
	if a.Realtime != nil {
		a.Realtime.Close()
	}
	wg.Wait()

	// Jobs get what is left, less the time to cancel the stragglers and to
	// close the relay and the outbound client, so the total stays in budget.
	reserve := min(shutdownReserve, timeout/4)
	if a.Jobs != nil {
		a.Jobs.SetCancelWait(reserve)
	}
	a.closeBackground(max(time.Until(deadline(ctx))-reserve, 0))
	return errors.Join(errs...)
}

// shutdownReserve is the most of the shutdown budget kept back for jobs that
// have to be cancelled.
const shutdownReserve = 5 * time.Second

func deadline(ctx context.Context) time.Time {
	d, ok := ctx.Deadline()
	if !ok {
		return time.Now()
	}
	return d
}
