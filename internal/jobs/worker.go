package jobs

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"runtime/debug"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Start registers the schedules and starts the workers. Background work stops
// when ctx is cancelled or Stop is called; running jobs are not cancelled by
// ctx, only by Stop's deadline.
func (q *Queue) Start(ctx context.Context) error {
	q.mu.Lock()
	if q.started {
		q.mu.Unlock()
		return errors.New("jobs: Start called twice")
	}
	q.started = true
	q.mu.Unlock()
	q.heartbeat.Store(time.Now().UnixNano())

	if err := q.syncSchedules(ctx); err != nil {
		return err
	}

	loopCtx, stopLoops := context.WithCancel(ctx)
	runCtx, cancelRuns := context.WithCancel(context.WithoutCancel(ctx))
	q.stopLoops, q.cancelRuns = stopLoops, cancelRuns
	q.slots = make(chan struct{}, q.opts.Workers)

	q.loops.Add(2)
	go func() {
		defer q.loops.Done()
		q.dispatch(loopCtx, runCtx)
	}()
	go func() {
		defer q.loops.Done()
		q.maintain(loopCtx)
	}()
	return nil
}

// defaultCancelWait is how long Stop waits for cancelled handlers.
const defaultCancelWait = 5 * time.Second

// SetCancelWait sets how long Stop waits, after cancelling the running jobs,
// for their handlers to return. The app sets it so that the whole shutdown
// stays within DESKDB_SHUTDOWN_TIMEOUT.
func (q *Queue) SetCancelWait(d time.Duration) { q.cancelNanos.Store(int64(d)) }

func (q *Queue) cancelWait() time.Duration {
	if d := time.Duration(q.cancelNanos.Load()); d > 0 {
		return d
	}
	return defaultCancelWait
}

// Stop stops claiming new jobs and waits for running ones to finish. When ctx
// ends first, running jobs are cancelled and handed back to the queue without
// counting the attempt, so they run again on the next start.
func (q *Queue) Stop(ctx context.Context) {
	if q.stopLoops == nil {
		return
	}
	q.stopLoops()
	q.loops.Wait()

	done := make(chan struct{})
	go func() {
		q.runs.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		q.forced.Store(true)
		q.cancelRuns()
		// A handler that ignores its context cannot be waited for forever;
		// its lease runs out and another start claims the job again.
		select {
		case <-done:
		case <-time.After(q.cancelWait()):
			q.log.Warn("jobs: a job did not stop when cancelled; its lease will expire")
		}
	}
	q.cancelRuns()
}

// owns reports whether this process claims, and so schedules, a kind.
func (q *Queue) owns(kind string) bool { return q.claimable == nil || q.claimable(kind) }

// dispatch claims due jobs whenever a worker slot is free.
func (q *Queue) dispatch(loopCtx, runCtx context.Context) {
	idle := time.NewTimer(0)
	defer idle.Stop()
	for {
		// Wait for at least one free slot.
		select {
		case <-loopCtx.Done():
			return
		case q.slots <- struct{}{}:
		}
		free := 1 + q.opts.Workers - len(q.slots)
		// Take the remaining free slots too, so one query fills them all.
		for i := 1; i < free; i++ {
			q.slots <- struct{}{}
		}
		claimed, err := q.claim(loopCtx, free)
		if err != nil && loopCtx.Err() == nil {
			q.log.Warn("jobs: could not claim work", "err", err)
		}
		for range free - len(claimed) {
			<-q.slots
		}
		for _, c := range claimed {
			q.runs.Add(1)
			slot := &runSlot{q: q, kind: c.kind}
			go func() {
				defer func() {
					q.mu.Lock()
					q.running[c.kind]--
					q.mu.Unlock()
					slot.free()
					q.runs.Done()
				}()
				q.run(context.WithValue(runCtx, slotKey{}, slot), c)
			}()
		}
		if len(claimed) < free {
			// Nothing more is due: wait a poll interval.
			idle.Reset(q.opts.PollInterval)
			select {
			case <-loopCtx.Done():
				return
			case <-idle.C:
			}
		}
	}
}

type claimed struct {
	id          uuid.UUID
	kind        string
	payload     []byte
	attempt     int
	maxAttempts int
	token       uuid.UUID
}

// claim takes up to limit due jobs. Due jobs go by priority, then by due
// time. A kind with a cap on concurrency is offered only the room it has left
// in this process, so a burst of it cannot take every worker.
func (q *Queue) claim(ctx context.Context, limit int) ([]claimed, error) {
	token := uuid.New()
	kinds := make([]string, 0, len(q.kinds))
	rooms := make([]int32, 0, len(q.kinds))
	q.mu.Lock()
	for name, entry := range q.kinds {
		if q.isPaused(name) {
			continue
		}
		room := limit
		if c := q.capOf(entry); c > 0 {
			room = min(room, c-q.running[name])
		}
		if q.heavyKinds[name] {
			// The heavy lane runs one job at a time anyway: more claimed
			// jobs of the kind would only wait in it.
			room = min(room, 1-q.running[name])
		}
		if room > 0 {
			kinds = append(kinds, name)
			rooms = append(rooms, int32(room))
		}
	}
	q.mu.Unlock()
	if len(kinds) == 0 {
		return nil, nil
	}
	// Each kind is read through its own index range, at most its room, then
	// the best of them are taken. A kind with a long queue costs no more than
	// one with a short queue.
	rows, err := q.pool.Query(ctx, `
		UPDATE deskdb.jobs j SET
			state = 'running', attempts = j.attempts + 1, claim_token = $3,
			lease_until = now() + $4 * interval '1 millisecond'
		WHERE j.id IN (
			SELECT id FROM (
				SELECT d.id, d.priority, d.run_at
				FROM unnest($1::text[], $5::int[]) AS k(kind, room),
				LATERAL (
					SELECT id, priority, run_at FROM deskdb.jobs
					WHERE kind = k.kind AND state IN ('queued', 'failed') AND run_at <= now()
					ORDER BY priority DESC, run_at, id
					LIMIT k.room
					FOR UPDATE SKIP LOCKED) d
				ORDER BY d.priority DESC, d.run_at, d.id
				LIMIT $2) best)
		RETURNING j.id, j.kind, j.payload, j.attempts, j.max_attempts`,
		kinds, limit, token, q.opts.Lease.Milliseconds(), rooms)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (claimed, error) {
		var c claimed
		err := row.Scan(&c.id, &c.kind, &c.payload, &c.attempt, &c.maxAttempts)
		c.token = token
		return c, err
	})
	if err != nil {
		return nil, err
	}
	q.mu.Lock()
	for _, c := range out {
		q.running[c.kind]++
	}
	q.mu.Unlock()
	return out, nil
}

// run executes one claimed attempt and records its outcome.
func (q *Queue) run(runCtx context.Context, c claimed) {
	entry := q.kinds[c.kind]
	ctx, cancel := context.WithTimeout(runCtx, entry.opts.Timeout)
	defer cancel()

	// Renew the lease while the handler runs. Losing it means another worker
	// may already have the job, so this attempt is cancelled.
	lost := make(chan struct{})
	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		t := time.NewTicker(q.opts.Lease / 3)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				tag, err := q.pool.Exec(ctx, `
					UPDATE deskdb.jobs SET lease_until = now() + $3 * interval '1 millisecond'
					WHERE id = $1 AND claim_token = $2 AND state = 'running'`,
					c.id, c.token, q.opts.Lease.Milliseconds())
				if err == nil && tag.RowsAffected() == 0 {
					close(lost)
					cancel()
					return
				}
			}
		}
	}()

	started := time.Now()
	err := q.call(ctx, entry, c)
	took := time.Since(started)
	cancel()
	<-heartbeatDone

	select {
	case <-lost:
		q.log.Warn("jobs: lease lost while running; the job was handed to another worker", "job", c.id, "kind", c.kind)
		return
	default:
	}

	// Recording the outcome must not be cut short by the shutdown that may
	// have cancelled the handler.
	dbCtx, dbCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer dbCancel()

	var outcome string
	var recErr error
	var skip skipError
	var perm permanentError
	switch {
	case q.forced.Load() && err != nil:
		outcome = OutcomeReleased
		recErr = q.finish(dbCtx, c, `
			state = CASE WHEN attempts > 1 THEN 'failed' ELSE 'queued' END,
			attempts = attempts - 1, run_at = now()`)
	case err == nil:
		outcome = OutcomeDone
		recErr = q.finish(dbCtx, c, `state = 'done', finished_at = now(), last_error = NULL`)
		q.scrub(dbCtx, c, entry.opts)
	case errors.As(err, &skip):
		outcome = OutcomeSkipped
		recErr = q.finish(dbCtx, c, `state = 'skipped', finished_at = now(), last_error = $3`, skip.reason)
		q.scrub(dbCtx, c, entry.opts)
	case errors.As(err, &perm) || c.attempt >= c.maxAttempts:
		outcome = OutcomeDead
		recErr = q.finish(dbCtx, c, `state = 'dead', finished_at = now(), last_error = $3`, err.Error())
		q.scrub(dbCtx, c, entry.opts)
		q.log.Error("jobs: job is dead", "job", c.id, "kind", c.kind, "attempt", c.attempt, "err", err)
	default:
		outcome = OutcomeFailed
		wait := backoff(entry.opts, c.attempt)
		recErr = q.finish(dbCtx, c, `
			state = 'failed', last_error = $3,
			run_at = now() + $4 * interval '1 millisecond'`, err.Error(), wait.Milliseconds())
		q.log.Warn("jobs: attempt failed; retrying", "job", c.id, "kind", c.kind,
			"attempt", c.attempt, "in", wait, "err", err)
	}
	if recErr != nil {
		// The lease expires and the job is retried; a handler must tolerate
		// running twice anyway.
		q.log.Error("jobs: could not record the outcome", "job", c.id, "kind", c.kind, "err", recErr)
		return
	}
	if q.opts.Observer != nil {
		q.opts.Observer(c.kind, outcome, took)
	}
}

// call runs the handler and turns a panic into a failed attempt.
func (q *Queue) call(ctx context.Context, entry *kindEntry, c claimed) (err error) {
	defer func() {
		if r := recover(); r != nil {
			q.log.Error("jobs: handler panicked", "job", c.id, "kind", c.kind, "panic", r, "stack", string(debug.Stack()))
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return entry.run(ctx, c.id, c.attempt, c.maxAttempts, c.payload)
}

// scrub removes the payload keys a kind wants gone when a job ends. A failure
// is not fatal: the maintenance round removes what is left (scrubEnded).
func (q *Queue) scrub(ctx context.Context, c claimed, opts KindOptions) {
	if len(opts.ScrubOnEnd) == 0 {
		return
	}
	if _, err := q.pool.Exec(ctx, `
		UPDATE deskdb.jobs SET payload = payload - $2::text[]
		WHERE id = $1 AND state IN ('done', 'skipped', 'dead')`, c.id, opts.ScrubOnEnd); err != nil {
		q.log.Warn("jobs: could not scrub a finished job", "job", c.id, "kind", c.kind, "err", err)
	}
}

// scrubEnded removes the scrubbed payload keys from every ended job that still
// finish ends the claim with the given assignments. $1 and $2 are the job id
// and claim token; extra arguments start at $3.
func (q *Queue) finish(ctx context.Context, c claimed, set string, args ...any) error {
	_, err := q.pool.Exec(ctx, `
		UPDATE deskdb.jobs SET `+set+`, claim_token = NULL, lease_until = NULL
		WHERE id = $1 AND claim_token = $2 AND state = 'running'`,
		append([]any{c.id, c.token}, args...)...)
	return err
}

// backoff is the wait after a failed attempt: Backoff doubled per further
// attempt, capped at MaxBackoff, and spread by up to a fifth either way so
// that jobs that failed together do not retry together.
func backoff(o KindOptions, attempt int) time.Duration {
	d := o.Backoff
	for i := 1; i < attempt && d < o.MaxBackoff; i++ {
		d *= 2
	}
	d = min(d, o.MaxBackoff)
	// #nosec G404 -- jitter needs no cryptographic randomness
	jitter := time.Duration(rand.Int64N(int64(d)/5+1)) - d/10
	return max(d+jitter, 0)
}

// maintain reclaims expired leases, enqueues due schedules and removes old
