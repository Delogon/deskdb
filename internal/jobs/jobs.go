// Package jobs runs background work from a PostgreSQL table.
//
// A job is a row in deskdb.jobs. Callers enqueue it inside their own
// transaction, so a job exists exactly when the change that asked for it
// commits. Workers claim due rows with FOR UPDATE SKIP LOCKED and hold them
// under a lease that they renew while the handler runs. A failed attempt is
// retried with exponential backoff until the kind's attempt limit, after which
// the job is dead and stays in the table for inspection. A worker that
// disappears loses its lease, and the job is claimed again.
//
// Recurring jobs are rows in deskdb.job_schedules. A run is enqueued in the
// same transaction that moves the schedule to its next time, so a restart
// neither repeats nor loses a run.
//
// docs/JOBS.md describes the states and the guarantees.
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math/rand/v2"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// States of a job, as stored.
const (
	StateQueued  = "queued"
	StateRunning = "running"
	// StateFailed: the last attempt failed and the job runs again at run_at.
	StateFailed = "failed"
	StateDone   = "done"
	// StateSkipped: the handler decided there was nothing to do, for example
	// mail while no SMTP server is configured. The reason is in last_error.
	StateSkipped = "skipped"
	// StateDead: the job failed permanently or ran out of attempts.
	StateDead = "dead"
)

// Outcomes reported to the Observer. Released means a shutdown handed the job
// back before it finished; it does not count as an attempt.
const (
	OutcomeDone     = "done"
	OutcomeFailed   = "failed"
	OutcomeSkipped  = "skipped"
	OutcomeDead     = "dead"
	OutcomeReleased = "released"
)

// DB is what Enqueue writes with: a transaction, or the pool when the job does
// not belong to a larger change.
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Options configures a Queue. Zero values select the defaults.
type Options struct {
	// Workers is how many jobs run at once in this process. Default 4.
	Workers int
	// PollInterval is how often an idle queue looks for due work and due
	// schedules. Default 1s.
	PollInterval time.Duration
	// Lease is how long a claim lasts without renewal. A running job renews
	// it every third of the lease; a job whose worker died is claimed again
	// once it runs out. Default 1m.
	Lease time.Duration
	// KeepFinished is how long done and skipped jobs stay in the table.
	// Default 7 days.
	KeepFinished time.Duration
	// KeepDead is how long dead jobs stay. Default 30 days.
	KeepDead time.Duration
	Log      *slog.Logger
	// Observer, if set, is told about every finished attempt.
	Observer func(kind, outcome string, took time.Duration)
}

// KindOptions configures one kind of job. Zero values select the defaults.
type KindOptions struct {
	// MaxAttempts is how often a job runs before it is dead. Default 10.
	MaxAttempts int
	// Timeout bounds one attempt. Default 5m.
	Timeout time.Duration
	// Backoff is the wait after the first failed attempt; it doubles with
	// each further one, up to MaxBackoff. Defaults 10s and 1h.
	Backoff    time.Duration
	MaxBackoff time.Duration
	// Priority orders due jobs of different kinds: higher goes first. Jobs
	// that people wait for (mail, webhook fanout, schedule ticks) rank above
	// bulk work, so a burst of bulk jobs cannot hold them up. Default 0.
	Priority int
	// MaxConcurrent caps how many jobs of this kind run at once in this
	// process, so bulk work leaves workers free for the rest. Zero means no
	// cap; AllButOne leaves one worker free.
	MaxConcurrent int
	// ScrubOnEnd names payload keys that are removed from the job when it
	// ends (done, skipped or dead), for arguments that must not outlive the
	// work, such as a link that grants access. A job that is retried or
	// waits keeps them.
	ScrubOnEnd []string
}

// AllButOne is a MaxConcurrent that leaves one of the queue's workers free:
// Workers-1, but at least 1.
const AllButOne = -1

func (o KindOptions) withDefaults() KindOptions {
	if o.MaxAttempts < 1 {
		o.MaxAttempts = 10
	}
	if o.Timeout <= 0 {
		o.Timeout = 5 * time.Minute
	}
	if o.Backoff <= 0 {
		o.Backoff = 10 * time.Second
	}
	if o.MaxBackoff <= 0 {
		o.MaxBackoff = time.Hour
	}
	if o.MaxBackoff < o.Backoff {
		o.MaxBackoff = o.Backoff
	}
	return o
}

// Job is one attempt at a job, as its handler sees it.
type Job[T any] struct {
	ID uuid.UUID
	// Attempt counts from 1.
	Attempt     int
	MaxAttempts int
	Args        T
}

// Kind is a registered kind of job whose arguments are a T. T is stored as
// JSON, so it should be a struct of plain fields.
type Kind[T any] struct {
	q    *Queue
	name string
	opts KindOptions
}

// Name returns the kind's name as stored in the table.
func (k Kind[T]) Name() string { return k.name }

type kindEntry struct {
	opts KindOptions
	run  func(ctx context.Context, id uuid.UUID, attempt, maxAttempts int, payload []byte) error
}

type scheduleEntry struct {
	name     string
	kind     string
	spec     string
	schedule Schedule
	payload  []byte
}

// Queue owns the workers of this process.
type Queue struct {
	pool *pgxpool.Pool
	opts Options
	log  *slog.Logger

	mu        sync.Mutex
	started   bool
	kinds     map[string]*kindEntry
	schedules map[string]*scheduleEntry

	stopLoops   context.CancelFunc
	loops       sync.WaitGroup
	cancelRuns  context.CancelFunc
	runs        sync.WaitGroup
	slots       chan struct{}
	running     map[string]int  // jobs running now, by kind; guarded by mu
	heavyKinds  map[string]bool // kinds whose handlers entered the heavy lane; guarded by mu
	forced      atomic.Bool
	pause       atomic.Pointer[func(kind string) bool] // see SetPause
	claimable   func(kind string) bool                 // see SetClaimable; set before Start
	cancelNanos atomic.Int64                           // how long Stop waits for cancelled handlers; 0 means the default
	heartbeat   atomic.Int64                           // unix nanoseconds of the last maintenance round
	lastPruneAt time.Time
}

// New creates a queue. Register kinds and schedules, then call Start.
func New(pool *pgxpool.Pool, opts Options) *Queue {
	if opts.Workers < 1 {
		opts.Workers = 4
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = time.Second
	}
	if opts.Lease <= 0 {
		opts.Lease = time.Minute
	}
	if opts.KeepFinished <= 0 {
		opts.KeepFinished = 7 * 24 * time.Hour
	}
	if opts.KeepDead <= 0 {
		opts.KeepDead = 30 * 24 * time.Hour
	}
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}
	return &Queue{
		pool:       pool,
		opts:       opts,
		log:        opts.Log,
		kinds:      map[string]*kindEntry{},
		schedules:  map[string]*scheduleEntry{},
		running:    map[string]int{},
		heavyKinds: map[string]bool{},
	}
}

// Tune sets the priority and the concurrency cap of a registered kind, for a
// caller that registers kinds it does not own the options of. Call it before
// Start.
func (q *Queue) Tune(kind string, priority, maxConcurrent int) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.started {
		return errors.New("jobs: Tune after Start")
	}
	entry, ok := q.kinds[kind]
	if !ok {
		return fmt.Errorf("jobs: Tune: unknown kind %q", kind)
	}
	entry.opts.Priority = priority
	entry.opts.MaxConcurrent = maxConcurrent
	return nil
}

// SetPause installs a function that says, for a kind, whether its jobs wait
// right now: a paused kind is not claimed, so its jobs stay queued (and their
// schedules keep queueing them) until the function says false again. A job that
// already runs is not interrupted. The disk-full guard uses it to hold back
// jobs that write while the instance is read-only (M5-S08). The function is
// called under the queue's polling, so it must be quick and must not block.
func (q *Queue) SetPause(paused func(kind string) bool) {
	if paused == nil {
		q.pause.Store(nil)
		return
	}
	q.pause.Store(&paused)
}

// isPaused reports whether the kind waits: paused, or left to another process.
func (q *Queue) isPaused(kind string) bool {
	if !q.owns(kind) {
		return true
	}
	if p := q.pause.Load(); p != nil {
		return (*p)(kind)
	}
	return false
}

// SetClaimable limits the kinds this process claims, and schedules, to those
// for which claimable is true (M5 review S1). Every kind is still registered,
// so jobs of the others can be enqueued; another process that claims them
// runs them and keeps their schedules (`deskdb serve` leaves the jobs that
// need the owner role to `deskdb maintain`). Call it before Start.
func (q *Queue) SetClaimable(claimable func(kind string) bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.started {
		panic("jobs: SetClaimable after Start")
	}
	q.claimable = claimable
}

// slotKey carries a running job's *runSlot in its handler's context.
type slotKey struct{}

// runSlot is the worker slot a claimed job runs in.
type runSlot struct {
	q    *Queue
	kind string
	once sync.Once
}

// free hands the slot back to the dispatcher, once.
func (s *runSlot) free() { s.once.Do(func() { <-s.q.slots }) }

// detach moves the job out of the queue's workers into the heavy lane
// (Runner.Heavy calls it): its slot goes back to the dispatcher, so other
// kinds run while the heavy job waits and works, and from now on the queue
// claims at most one job of the kind at a time in this process.
func (s *runSlot) detach() {
	s.q.mu.Lock()
	s.q.heavyKinds[s.kind] = true
	s.q.mu.Unlock()
	s.free()
}

// priorityOf is the priority of a kind.
func (q *Queue) priorityOf(kind string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	if e, ok := q.kinds[kind]; ok {
		return e.opts.Priority
	}
	return 0
}

// capOf is how many jobs of a kind may run at once in this process, or 0 for
// no cap. The caller holds q.mu.
func (q *Queue) capOf(entry *kindEntry) int {
	switch c := entry.opts.MaxConcurrent; {
	case c == AllButOne:
		return max(1, q.opts.Workers-1)
	case c > 0:
		return c
	}
	return 0
}

// Register adds a kind of job. Every kind is registered before Start; a
// queue only claims the kinds it knows, so a job of an unknown kind waits
// until a process that knows it runs. Register panics on a duplicate name or
// after Start, both programming errors.
func Register[T any](q *Queue, name string, opts KindOptions, handle func(ctx context.Context, job Job[T]) error) Kind[T] {
	opts = opts.withDefaults()
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.started {
		panic("jobs: Register " + name + " after Start")
	}
	if _, dup := q.kinds[name]; dup {
		panic("jobs: kind " + name + " is registered twice")
	}
	q.kinds[name] = &kindEntry{
		opts: opts,
		run: func(ctx context.Context, id uuid.UUID, attempt, maxAttempts int, payload []byte) error {
			var args T
			if err := json.Unmarshal(payload, &args); err != nil {
				return Permanent(fmt.Errorf("decode arguments: %w", err))
			}
			return handle(ctx, Job[T]{ID: id, Attempt: attempt, MaxAttempts: maxAttempts, Args: args})
		},
	}
	return Kind[T]{q: q, name: name, opts: opts}
}

// EnqueueOption adjusts one enqueued job.
type EnqueueOption func(*enqueueOptions)

type enqueueOptions struct {
	runAt time.Time
}

// RunAt makes the job due at t instead of now.
func RunAt(t time.Time) EnqueueOption { return func(o *enqueueOptions) { o.runAt = t } }

// Enqueue adds a job. Pass the caller's transaction so the job commits or
// rolls back with the change that asked for it.
func (k Kind[T]) Enqueue(ctx context.Context, db DB, args T, opts ...EnqueueOption) (uuid.UUID, error) {
	var o enqueueOptions
	for _, opt := range opts {
		opt(&o)
	}
	payload, err := json.Marshal(args)
	if err != nil {
		return uuid.Nil, fmt.Errorf("jobs: encode %s arguments: %w", k.name, err)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, err
	}
	var runAt any
	if !o.runAt.IsZero() {
		runAt = o.runAt
	}
	if _, err := db.Exec(ctx, `
		INSERT INTO deskdb.jobs (id, kind, payload, max_attempts, run_at, priority)
		VALUES ($1, $2, $3, $4, COALESCE($5::timestamptz, now()), $6)`,
		id, k.name, payload, k.opts.MaxAttempts, runAt, k.q.priorityOf(k.name)); err != nil {
		return uuid.Nil, fmt.Errorf("jobs: enqueue %s: %w", k.name, err)
	}
	return id, nil
}

// EnqueueMany adds one job for each of args in one statement, all due now.
// Like Enqueue, it writes with the caller's transaction.
func (k Kind[T]) EnqueueMany(ctx context.Context, db DB, args []T) ([]uuid.UUID, error) {
	if len(args) == 0 {
		return nil, nil
	}
	ids := make([]uuid.UUID, len(args))
	payloads := make([]string, len(args))
	for i, a := range args {
		payload, err := json.Marshal(a)
		if err != nil {
			return nil, fmt.Errorf("jobs: encode %s arguments: %w", k.name, err)
		}
		if ids[i], err = uuid.NewV7(); err != nil {
			return nil, err
		}
		payloads[i] = string(payload)
	}
	if _, err := db.Exec(ctx, `
		INSERT INTO deskdb.jobs (id, kind, payload, max_attempts, priority)
		SELECT id, $3::text, payload::jsonb, $4::integer, $5::smallint
		FROM unnest($1::uuid[], $2::text[]) AS t(id, payload)`,
		ids, payloads, k.name, k.opts.MaxAttempts, k.q.priorityOf(k.name)); err != nil {
		return nil, fmt.Errorf("jobs: enqueue %s: %w", k.name, err)
	}
	return ids, nil
}

// Every runs a job of this kind with args on a recurring schedule (see
// ParseSchedule). The name identifies the schedule across restarts; changing
// the spec moves the next run. Call it before Start.
func (k Kind[T]) Every(name, spec string, args T) error {
	sched, err := ParseSchedule(spec)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(args)
	if err != nil {
		return fmt.Errorf("jobs: encode %s arguments: %w", name, err)
	}
	q := k.q
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.started {
		return fmt.Errorf("jobs: schedule %s added after Start", name)
	}
	if _, dup := q.schedules[name]; dup {
		return fmt.Errorf("jobs: schedule %s is defined twice", name)
	}
	q.schedules[name] = &scheduleEntry{name: name, kind: k.name, spec: spec, schedule: sched, payload: payload}
	return nil
}

// permanentError marks a failure that a retry cannot fix.
type permanentError struct{ err error }

func (e permanentError) Error() string { return e.err.Error() }
func (e permanentError) Unwrap() error { return e.err }

// Permanent wraps an error so the job is dead at once instead of retried.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return permanentError{err}
}

// skipError marks a job that was deliberately not done.
type skipError struct{ reason string }

func (e skipError) Error() string { return e.reason }

// Skip returns an error that finishes the job as skipped, with the reason
// kept in the table. Use it when the job cannot do anything useful and
// retrying would not change that, such as mail without an SMTP server.
func Skip(reason string) error { return skipError{reason} }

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

// syncSchedules writes this process's schedules. A schedule whose spec did not
// change keeps its next run, which is what lets it survive restarts. Schedules
// no longer defined anywhere in the code are removed. A process with a claim
// filter (SetClaimable) writes and removes only the schedules of the kinds it
// claims: the other process owns the rest, with its own configuration.
func (q *Queue) syncSchedules(ctx context.Context) error {
	now := time.Now()
	names := make([]string, 0, len(q.schedules))
	return pgx.BeginFunc(ctx, q.pool, func(tx pgx.Tx) error {
		for _, s := range q.schedules {
			if !q.owns(s.kind) {
				continue
			}
			names = append(names, s.name)
			if _, err := tx.Exec(ctx, `
				INSERT INTO deskdb.job_schedules (name, kind, spec, payload, next_run_at)
				VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (name) DO UPDATE SET
					kind = EXCLUDED.kind,
					payload = EXCLUDED.payload,
					spec = EXCLUDED.spec,
					next_run_at = CASE WHEN deskdb.job_schedules.spec = EXCLUDED.spec
						THEN deskdb.job_schedules.next_run_at ELSE EXCLUDED.next_run_at END,
					updated_at = now()`,
				s.name, s.kind, s.spec, s.payload, s.schedule.Next(now)); err != nil {
				return fmt.Errorf("jobs: register schedule %s: %w", s.name, err)
			}
		}
		rows, err := tx.Query(ctx, `SELECT name, kind FROM deskdb.job_schedules WHERE NOT (name = ANY($1))`, names)
		if err != nil {
			return fmt.Errorf("jobs: list old schedules: %w", err)
		}
		var stale []string
		for rows.Next() {
			var name, kind string
			if err := rows.Scan(&name, &kind); err != nil {
				rows.Close()
				return err
			}
			if q.owns(kind) {
				stale = append(stale, name)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.job_schedules WHERE name = ANY($1)`, stale); err != nil {
			return fmt.Errorf("jobs: remove old schedules: %w", err)
		}
		return nil
	})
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
// has them: jobs that ended without a worker, such as those whose lease
// expired too often, and those whose scrub failed.
func (q *Queue) scrubEnded(ctx context.Context) error {
	q.mu.Lock()
	kinds := make(map[string][]string)
	for name, entry := range q.kinds {
		if len(entry.opts.ScrubOnEnd) > 0 {
			kinds[name] = entry.opts.ScrubOnEnd
		}
	}
	q.mu.Unlock()
	for name, keys := range kinds {
		if _, err := q.pool.Exec(ctx, `
			UPDATE deskdb.jobs SET payload = payload - $2::text[]
			WHERE kind = $1 AND state IN ('done', 'skipped', 'dead') AND payload ?| $2::text[]`, name, keys); err != nil {
			return err
		}
	}
	return nil
}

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
// finished jobs.
func (q *Queue) maintain(ctx context.Context) {
	t := time.NewTicker(q.opts.PollInterval)
	defer t.Stop()
	for {
		if err := q.Tick(ctx); err != nil && ctx.Err() == nil {
			q.log.Warn("jobs: maintenance failed", "err", err)
		}
		q.heartbeat.Store(time.Now().UnixNano())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick runs one round of maintenance at once. The queue does this every poll
// interval; tests call it to avoid waiting.
func (q *Queue) Tick(ctx context.Context) error {
	if err := q.reclaim(ctx); err != nil {
		return fmt.Errorf("reclaim expired leases: %w", err)
	}
	if err := q.scrubEnded(ctx); err != nil {
		return fmt.Errorf("scrub finished jobs: %w", err)
	}
	if err := q.enqueueDue(ctx); err != nil {
		return fmt.Errorf("enqueue scheduled jobs: %w", err)
	}
	if time.Since(q.lastPruneAt) > time.Hour {
		if err := q.prune(ctx); err != nil {
			return fmt.Errorf("remove old jobs: %w", err)
		}
		q.lastPruneAt = time.Now()
	}
	return nil
}

// reclaim hands back jobs whose worker stopped renewing the lease, as after a
// crash. The lost attempt counts, so a job that crashes its worker every time
// ends up dead instead of looping forever.
func (q *Queue) reclaim(ctx context.Context) error {
	tag, err := q.pool.Exec(ctx, `
		UPDATE deskdb.jobs SET
			state = CASE WHEN attempts >= max_attempts THEN 'dead' ELSE 'failed' END,
			finished_at = CASE WHEN attempts >= max_attempts THEN now() END,
			last_error = 'the worker stopped before finishing (lease expired)',
			claim_token = NULL, lease_until = NULL, run_at = now()
		WHERE state = 'running' AND lease_until < now()`)
	if err == nil && tag.RowsAffected() > 0 {
		q.log.Warn("jobs: reclaimed jobs whose worker stopped", "count", tag.RowsAffected())
	}
	return err
}

// enqueueDue enqueues one run of each due schedule and moves it to its next
// time, in one transaction. A run missed while the server was down is made up
// once, not once per missed time. While an earlier run has not finished, the
// next one is not added, so a slow job never piles up.
func (q *Queue) enqueueDue(ctx context.Context) error {
	names := make([]string, 0, len(q.schedules))
	for name, s := range q.schedules {
		if q.owns(s.kind) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	return pgx.BeginFunc(ctx, q.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT name, next_run_at FROM deskdb.job_schedules
			WHERE next_run_at <= now() AND name = ANY($1)
			FOR UPDATE SKIP LOCKED`, names)
		if err != nil {
			return err
		}
		type due struct {
			name string
			at   time.Time
		}
		dues, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (due, error) {
			var d due
			return d, row.Scan(&d.name, &d.at)
		})
		if err != nil {
			return err
		}
		now := time.Now()
		for _, d := range dues {
			s := q.schedules[d.name]
			entry := q.kinds[s.kind]
			id, err := uuid.NewV7()
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO deskdb.jobs (id, kind, payload, max_attempts, schedule, priority)
				SELECT $1, $2, $3, $4, $5, $6
				WHERE NOT EXISTS (
					SELECT 1 FROM deskdb.jobs
					WHERE schedule = $5 AND state IN ('queued', 'running', 'failed'))`,
				id, s.kind, s.payload, entry.opts.MaxAttempts, s.name, entry.opts.Priority); err != nil {
				return err
			}
			next := s.schedule.Next(now)
			if _, err := tx.Exec(ctx, `
				UPDATE deskdb.job_schedules SET next_run_at = $2, last_run_at = now()
				WHERE name = $1`, s.name, next); err != nil {
				return err
			}
		}
		return nil
	})
}

func (q *Queue) prune(ctx context.Context) error {
	_, err := q.pool.Exec(ctx, `
		DELETE FROM deskdb.jobs
		WHERE (state IN ('done', 'skipped') AND finished_at < now() - $1 * interval '1 millisecond')
		   OR (state = 'dead' AND finished_at < now() - $2 * interval '1 millisecond')`,
		q.opts.KeepFinished.Milliseconds(), q.opts.KeepDead.Milliseconds())
	return err
}

// Counts returns how many jobs are in each unfinished state, and in dead.
func Counts(ctx context.Context, db interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}) (map[string]int64, error) {
	rows, err := db.Query(ctx, `
		SELECT state, count(*) FROM deskdb.jobs
		WHERE state IN ('queued', 'running', 'failed', 'dead')
		GROUP BY state`)
	if err != nil {
		return nil, err
	}
	out := map[string]int64{StateQueued: 0, StateRunning: 0, StateFailed: 0, StateDead: 0}
	for rows.Next() {
		var state string
		var n int64
		if err := rows.Scan(&state, &n); err != nil {
			rows.Close()
			return nil, err
		}
		out[state] = n
	}
	return out, rows.Err()
}

// Heartbeat is when the queue's maintenance loop last ran, which it does every
// poll interval while the queue works. The zero time means the queue has not
// started. /readyz reads it (docs/OPERATIONS.md).
func (q *Queue) Heartbeat() time.Time {
	n := q.heartbeat.Load()
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n)
}

// PollInterval is how often the queue looks for work and runs maintenance.
func (q *Queue) PollInterval() time.Duration { return q.opts.PollInterval }

// Kinds lists the registered job kinds, sorted.
func (q *Queue) Kinds() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	return slices.Sorted(maps.Keys(q.kinds))
}

// KindCount is how many jobs of one kind are in one state.
type KindCount struct {
	Kind  string `json:"kind"`
	State string `json:"state"`
	Count int64  `json:"count"`
}

// CountsByKind returns how many jobs there are of each kind and state.
func CountsByKind(ctx context.Context, db interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}) ([]KindCount, error) {
	rows, err := db.Query(ctx, `
		SELECT kind, state, count(*) FROM deskdb.jobs GROUP BY kind, state ORDER BY kind, state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []KindCount
	for rows.Next() {
		var c KindCount
		if err := rows.Scan(&c.Kind, &c.State, &c.Count); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
