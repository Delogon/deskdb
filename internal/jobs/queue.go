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
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/kernel"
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
	// PausesHeavy makes the heavy lane wait while a job of this kind runs:
	// the job reads or copies the whole database, and a heavy job next to it
	// makes both slow and the copy large.
	PausesHeavy bool
	// ReadOnly says what the kind does while the disk guard has made the
	// instance read-only. Default: it waits, like every job that writes.
	ReadOnly ReadOnlyPolicy
}

// ReadOnlyPolicy is what a job kind does while the instance is read-only.
type ReadOnlyPolicy int

const (
	// ReadOnlyPause: the kind waits. The default, so a kind added later is
	// held back until someone decides it may go on.
	ReadOnlyPause ReadOnlyPolicy = iota
	// ReadOnlyKeep: the kind goes on. For jobs that tell the admins, shrink
	// what is stored, or schedule those.
	ReadOnlyKeep
	// ReadOnlyBackup: the kind waits only when its backups go to the full
	// volume (see PausesReadOnly).
	ReadOnlyBackup
)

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

// PausesReadOnly says whether a job of this kind waits while the instance is
// read-only. backupBlocked tells whether the backup directory is on the full
// volume, which only ReadOnlyBackup kinds look at. An unknown kind waits.
func (q *Queue) PausesReadOnly(kind string, backupBlocked bool) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	e, ok := q.kinds[kind]
	if !ok {
		return true
	}
	switch e.opts.ReadOnly {
	case ReadOnlyKeep:
		return false
	case ReadOnlyBackup:
		return backupBlocked
	}
	return true
}

// ReadOnlyKept lists the kinds that go on while the instance is read-only,
// sorted, for tests and docs.
func (q *Queue) ReadOnlyKept() []string {
	return q.kindsWhere(func(o KindOptions) bool { return o.ReadOnly == ReadOnlyKeep })
}

// HeavyPausingKinds lists the kinds during which the heavy lane waits.
func (q *Queue) HeavyPausingKinds() []string {
	return q.kindsWhere(func(o KindOptions) bool { return o.PausesHeavy })
}

func (q *Queue) kindsWhere(match func(KindOptions) bool) []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	var out []string
	for name, e := range q.kinds {
		if match(e.opts) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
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
	id := kernel.NewID()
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
		ids[i] = kernel.NewID()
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

// IsPermanent reports whether err was wrapped with Permanent, for a handler
// that has to clean up after its last attempt.
func IsPermanent(err error) bool {
	var perm permanentError
	return errors.As(err, &perm)
}

// skipError marks a job that was deliberately not done.
type skipError struct{ reason string }

func (e skipError) Error() string { return e.reason }

// Skip returns an error that finishes the job as skipped, with the reason
// kept in the table. Use it when the job cannot do anything useful and
// retrying would not change that, such as mail without an SMTP server.
func Skip(reason string) error { return skipError{reason} }
