package jobs

// The heavy lane (M7): work that reads or writes a whole user table (index
// builds, embedding backfills, summary refreshes, conversions, partition work)
// runs one job at a time per instance, never inside a request. A heavy job is
// usually started by an ordinary queue job whose handler calls Runner.Heavy.
//
//   - One at a time: the lane is a PostgreSQL advisory lock held on a
//     dedicated connection, so it spans every process (serve and maintain).
//     Waiting jobs get the lane in the order they asked for it; they wait
//     without a connection.
//   - Own lane in the queue: a queue job that enters Heavy gives its worker
//     slot back, and the queue runs at most one job of such a kind at a time
//     per process (Queue), so mail, webhooks and backups never wait behind a
//     heavy job, even with a single worker.
//   - Disk: the caller states how many bytes the job needs; the lane checks
//     the disk before it starts and while it runs, and stops the job cleanly
//     (ErrDiskGuard) when the guard trips.
//   - Pauses: while a backup, snapshot or restore drill runs, a job waits
//     before it starts and at each Progress.Checkpoint.
//   - Progress and cancel: a row in deskdb.heavy_jobs per job, so that the
//     table health view of any process can show progress and ask for a
//     cancel. A job whose process died is marked failed by the next lane user.
//
// A heavy job's Run must be resumable (it runs again when its queue job is
// retried) or leave nothing behind when its context ends. Heavy jobs can never
// be started through MCP: only people and the system's own schedules start
// them.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	kpage "github.com/Delogon/deskdb/internal/kernel/page"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Heavy job kinds named by the M7 contract. Items may add more.
const (
	HeavyIndexBuild        = "index.build"
	HeavyEmbeddingBackfill = "embedding.backfill"
	HeavySummaryRefresh    = "summary.refresh"
	HeavyTableConvert      = "table.convert"
	HeavyHistoryPartition  = "history.partition"
	HeavyPartitionMaintain = "partition.maintain"
)

// States of a heavy job, as stored in deskdb.heavy_jobs.
const (
	HeavyQueued    = "queued"
	HeavyRunning   = "running"
	HeavyDone      = "done"
	HeavyFailed    = "failed"
	HeavyCancelled = "cancelled"
)

// heavyLock is the advisory lock key of the lane ("M7heavy" in ASCII).
const heavyLock int64 = 0x4d376865617679

var (
	// ErrCancelled: a person cancelled the job (Runner.Cancel).
	ErrCancelled = errors.New("the job was cancelled")
	// ErrDiskGuard: the disk guard tripped, or there is not enough free disk
	// for what the job needs.
	ErrDiskGuard = errors.New("not enough free disk for this job")
)

// HeavyJob is one unit of heavy work.
type HeavyJob struct {
	Kind    string // one of the Heavy* kinds, or an item's own
	BaseID  *uuid.UUID
	TableID *uuid.UUID
	// Need is the free disk in bytes the job needs, estimated by the caller.
	Need int64
	// Run does the work. It reports progress and calls Checkpoint between
	// chunks; its context ends on cancel, on a disk guard trip and on
	// shutdown.
	Run func(ctx context.Context, p Progress) error
}

// Progress is what a running heavy job reports to.
type Progress interface {
	// Set records how far the job is; phase is a short word ("building",
	// "copying"). Cheap: the lane writes it to the database every few
	// seconds.
	Set(done, total int64, phase string)
	// Checkpoint returns the reason when the job must stop (ErrCancelled,
	// ErrDiskGuard or the context's error) and waits while a backup, snapshot
	// or restore drill runs. Call it between chunks of work.
	Checkpoint(ctx context.Context) error
}

// RunnerOptions configures the lane. Zero values select the defaults.
type RunnerOptions struct {
	// Busy says whether a backup, snapshot or restore drill runs now; heavy
	// jobs wait while it does. Nil: never busy.
	Busy func(ctx context.Context) (bool, error)
	// Disk returns ErrDiskGuard (wrapped) when need bytes cannot be written
	// now. Nil: the disk is not checked.
	Disk func(ctx context.Context, need int64) error
	// Poll is how often a running job's row is synchronised (progress out,
	// cancel in), the disk is checked and a pause is re-checked. Default 2s.
	Poll time.Duration
	Log  *slog.Logger
}

// Runner is the heavy lane.
type Runner struct {
	pool *pgxpool.Pool
	o    RunnerOptions
}

// NewRunner creates the lane.
func NewRunner(pool *pgxpool.Pool, o RunnerOptions) *Runner {
	if o.Poll <= 0 {
		o.Poll = 2 * time.Second
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	return &Runner{pool: pool, o: o}
}

// HeavyStatus is a heavy job as the health views show it.
type HeavyStatus struct {
	ID              uuid.UUID  `json:"id"`
	Kind            string     `json:"kind"`
	BaseID          *uuid.UUID `json:"baseId,omitempty"`
	TableID         *uuid.UUID `json:"tableId,omitempty"`
	State           string     `json:"state" enum:"queued,running,done,failed,cancelled"`
	Done            int64      `json:"done"`
	Total           int64      `json:"total"`
	Phase           string     `json:"phase"`
	NeedBytes       int64      `json:"needBytes"`
	CancelRequested bool       `json:"cancelRequested"`
	Error           string     `json:"error,omitempty"`
	CreatedAt       time.Time  `json:"createdAt"`
	StartedAt       *time.Time `json:"startedAt,omitempty"`
	UpdatedAt       time.Time  `json:"updatedAt"`
	FinishedAt      *time.Time `json:"finishedAt,omitempty"`
}

// heavyQueuedStale is how long a queued heavy job may go without its waiter
// touching its row before another process's Recover takes it for left by a
// crash. A waiter touches its row every Poll, which must be well below this.
const heavyQueuedStale = time.Minute

// Heavy runs job in the lane and returns when it has ended: nil when Run
// succeeded, ErrCancelled, ErrDiskGuard (both wrapped), Run's error, or the
// context's error when ctx ended first.
//
// Called from a queue job's handler, Heavy first hands the handler's worker
// slot back to the queue (see Queue): mail, backups and the rest keep running
// while the job waits for the lane and while it runs. While it waits it holds
// no connection; only the job that has the lane holds one, for the lock.
func (r *Runner) Heavy(ctx context.Context, job HeavyJob) (err error) {
	if job.Kind == "" || job.Run == nil {
		return errors.New("jobs: a heavy job needs a kind and a Run function")
	}
	if s, ok := ctx.Value(slotKey{}).(*runSlot); ok {
		s.detach()
	}

	var id uuid.UUID
	if err := r.pool.QueryRow(ctx, `
		INSERT INTO deskdb.heavy_jobs (kind, base_id, table_id, need_bytes)
		VALUES ($1, $2, $3, $4) RETURNING id`,
		job.Kind, job.BaseID, job.TableID, max(job.Need, 0)).Scan(&id); err != nil {
		return fmt.Errorf("jobs: queue heavy job: %w", err)
	}

	var conn *pgxpool.Conn
	defer func() {
		if conn == nil {
			return
		}
		// A fresh context: the lock must go even when ctx has ended.
		uctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := conn.Exec(uctx, "SELECT pg_advisory_unlock_all()"); err != nil {
			// Closing the connection releases the lock for sure.
			_ = conn.Conn().Close(uctx)
		}
		conn.Release()
	}()

	// One deferred finisher ends the row on every path. A panic in Run (the
	// queue recovers it) leaves err at its initial value, so the row never
	// shows as running forever.
	err = errUnexpectedEnd
	defer func() {
		var lost lostPlaceError
		if errors.As(err, &lost) {
			return // The row already ended; there is nothing to finish.
		}
		state := HeavyDone
		if err != nil {
			state = stateFor(err)
		}
		r.finishRow(id, state, err)
	}()

	if conn, err = r.waitForLane(ctx, id); err != nil {
		return err
	}

	runCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	p := &progress{r: r, id: id, cancel: stop}

	// Before starting: not cancelled while waiting, no backup running, disk.
	if err = p.Checkpoint(runCtx); err != nil {
		return err
	}
	if err = r.checkDisk(runCtx, job.Need); err != nil {
		return err
	}
	if _, err = r.pool.Exec(ctx, `
		UPDATE deskdb.heavy_jobs SET state = 'running', started_at = now(), updated_at = now() WHERE id = $1`, id); err != nil {
		return err
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		r.watch(runCtx, p, job.Need)
	}()
	err = job.Run(runCtx, p)
	if err != nil {
		// Report why the context ended rather than what Run made of it.
		if c := context.Cause(runCtx); c != nil && (errors.Is(c, ErrCancelled) || errors.Is(c, ErrDiskGuard)) {
			err = c
		}
	}
	stop(nil)
	wg.Wait()
	p.flush(context.Background())
	return err
}

var errUnexpectedEnd = errors.New("the job ended unexpectedly")

// lostPlaceError: the row left the queued state while its waiter waited.
type lostPlaceError struct{ state string }

func (e lostPlaceError) Error() string {
	return fmt.Sprintf("jobs: the heavy job lost its place in the lane (%s)", e.state)
}

// finishRow records the end of the row on a fresh context, so it is written
// even when the caller's context has ended.
func (r *Runner) finishRow(id uuid.UUID, state string, cause error) {
	fctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var msg *string
	if cause != nil {
		s := cause.Error()
		msg = &s
	}
	if _, err := r.pool.Exec(fctx, `
		UPDATE deskdb.heavy_jobs SET state = $2, error = $3, finished_at = now(), updated_at = now()
		WHERE id = $1 AND state IN ('queued', 'running')`, id, state, msg); err != nil {
		r.o.Log.Warn("heavy job: record end", "id", id, "err", err)
	}
}

// waitForLane waits for the lane, in the order the jobs asked for it: a job
// tries the lock only when no older live job is still queued, and takes a
// connection only for that try. Each round touches the row, which tells
// Recover that the waiter is alive. A cancel while waiting ends the wait. It
// returns the connection that holds the lane's lock.
func (r *Runner) waitForLane(ctx context.Context, id uuid.UUID) (*pgxpool.Conn, error) {
	for {
		if err := r.Recover(ctx); err != nil {
			return nil, ctxCause(ctx, err)
		}
		var state string
		var cancelled, first bool
		err := r.pool.QueryRow(ctx, `
			UPDATE deskdb.heavy_jobs h SET updated_at = now() WHERE id = $1
			RETURNING state, cancel_requested,
			          NOT EXISTS (SELECT 1 FROM deskdb.heavy_jobs o WHERE o.state = 'queued' AND o.id < h.id)`,
			id).Scan(&state, &cancelled, &first)
		if err != nil {
			return nil, ctxCause(ctx, err)
		}
		if state != HeavyQueued {
			return nil, lostPlaceError{state}
		}
		if cancelled {
			return nil, ErrCancelled
		}
		if first {
			conn, err := r.tryLane(ctx, id)
			if err != nil {
				return nil, ctxCause(ctx, err)
			}
			if conn != nil {
				return conn, nil
			}
		}
		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case <-time.After(r.o.Poll):
		}
	}
}

// tryLane takes the lane's lock for job id on a connection of its own and
// returns that connection, or nil when another job holds the lane. The row
// then names the connection's backend, whose end (a crash) frees the lane and
// lets Recover mark the job failed.
func (r *Runner) tryLane(ctx context.Context, id uuid.UUID) (*pgxpool.Conn, error) {
	conn, err := r.pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	var got bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, heavyLock).Scan(&got); err != nil || !got {
		conn.Release()
		return nil, err
	}
	tag, err := conn.Exec(ctx, `
		UPDATE deskdb.heavy_jobs SET backend_pid = pg_backend_pid(), updated_at = now()
		WHERE id = $1 AND state = 'queued'`, id)
	if err == nil && tag.RowsAffected() == 0 {
		err = errors.New("jobs: the heavy job ended while it took the lane")
	}
	if err != nil {
		uctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, uerr := conn.Exec(uctx, "SELECT pg_advisory_unlock_all()"); uerr != nil {
			_ = conn.Conn().Close(uctx)
		}
		conn.Release()
		return nil, err
	}
	return conn, nil
}

func stateFor(err error) string {
	if errors.Is(err, ErrCancelled) {
		return HeavyCancelled
	}
	return HeavyFailed
}

func ctxCause(ctx context.Context, err error) error {
	if c := context.Cause(ctx); c != nil {
		return c
	}
	return err
}

func (r *Runner) checkDisk(ctx context.Context, need int64) error {
	if r.o.Disk == nil {
		return nil
	}
	if err := r.o.Disk(ctx, need); err != nil {
		if errors.Is(err, ErrDiskGuard) {
			return err
		}
		return fmt.Errorf("%w: %v", ErrDiskGuard, err)
	}
	return nil
}

// watch synchronises the job's row and checks the disk until ctx ends.
func (r *Runner) watch(ctx context.Context, p *progress, need int64) {
	t := time.NewTicker(r.o.Poll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		p.flush(ctx)
		if err := r.checkDisk(ctx, need); err != nil {
			p.cancel(err)
			return
		}
		var cancel bool
		if err := r.pool.QueryRow(ctx, `SELECT cancel_requested FROM deskdb.heavy_jobs WHERE id = $1`, p.id).Scan(&cancel); err == nil && cancel {
			p.cancel(ErrCancelled)
			return
		}
	}
}

type progress struct {
	r      *Runner
	id     uuid.UUID
	cancel context.CancelCauseFunc

	mu          sync.Mutex
	done, total int64
	phase       string
	dirty       bool
}

func (p *progress) Set(done, total int64, phase string) {
	p.mu.Lock()
	p.done, p.total, p.phase, p.dirty = done, total, phase, true
	p.mu.Unlock()
}

func (p *progress) flush(ctx context.Context) {
	p.mu.Lock()
	if !p.dirty {
		p.mu.Unlock()
		return
	}
	done, total, phase := p.done, p.total, p.phase
	p.dirty = false
	p.mu.Unlock()
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := p.r.pool.Exec(fctx, `
		UPDATE deskdb.heavy_jobs SET done = $2, total = $3, phase = $4, updated_at = now() WHERE id = $1`,
		p.id, done, total, phase); err != nil {
		p.r.o.Log.Warn("heavy job: record progress", "id", p.id, "err", err)
	}
}

func (p *progress) Checkpoint(ctx context.Context) error {
	for {
		if err := context.Cause(ctx); err != nil {
			return err
		}
		var cancel bool
		if err := p.r.pool.QueryRow(ctx, `SELECT cancel_requested FROM deskdb.heavy_jobs WHERE id = $1`, p.id).Scan(&cancel); err != nil {
			return ctxCause(ctx, err)
		}
		if cancel {
			p.cancel(ErrCancelled)
			return ErrCancelled
		}
		if p.r.o.Busy == nil {
			return nil
		}
		busy, err := p.r.o.Busy(ctx)
		if err != nil {
			return ctxCause(ctx, err)
		}
		if !busy {
			return nil
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(p.r.o.Poll):
		}
	}
}

// Recover marks the open heavy jobs whose backend is gone (a crashed or
// killed process) as failed. Heavy calls it; the app also calls it at start.
func (r *Runner) Recover(ctx context.Context) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE deskdb.heavy_jobs SET state = 'failed', error = 'interrupted: the process that ran the job ended',
		       finished_at = now(), updated_at = now()
		WHERE (state IN ('queued', 'running') AND backend_pid IS NOT NULL
		       AND backend_pid NOT IN (SELECT pid FROM pg_stat_activity WHERE pid IS NOT NULL))
		   -- A queued job waits without a connection and touches its row
		   -- every poll; one left untouched was left by a process that ended.
		   OR (state = 'queued' AND backend_pid IS NULL AND updated_at < now() - $2 * interval '1 millisecond')
		   -- A running job's backend holds the lane; one that no longer does
		   -- was left by a process that lost track of it.
		   OR (state = 'running' AND NOT EXISTS (
		       SELECT 1 FROM pg_locks l
		       WHERE l.locktype = 'advisory' AND l.granted AND l.pid = backend_pid AND l.objsubid = 1
		         AND l.classid::bigint = ($1::bigint >> 32) AND l.objid::bigint = ($1::bigint & 4294967295)))`, heavyLock, heavyQueuedStale.Milliseconds())
	return err
}

// Cancel asks a queued or running heavy job to stop. It reports whether there
// was such a job; the job ends within a few seconds (Poll).
func (r *Runner) Cancel(ctx context.Context, id uuid.UUID) (bool, error) {
	tag, err := r.pool.Exec(ctx, `
		UPDATE deskdb.heavy_jobs SET cancel_requested = true, updated_at = now()
		WHERE id = $1 AND state IN ('queued', 'running')`, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// Get returns one heavy job, or pgx.ErrNoRows.
func (r *Runner) Get(ctx context.Context, id uuid.UUID) (HeavyStatus, error) {
	list, err := r.query(ctx, `WHERE id = $1`, id)
	if err != nil {
		return HeavyStatus{}, err
	}
	if len(list) == 0 {
		return HeavyStatus{}, pgx.ErrNoRows
	}
	return list[0], nil
}

// Open lists the queued and running heavy jobs, oldest first; with base set,
// only that base's.
func (r *Runner) Open(ctx context.Context, base *uuid.UUID) ([]HeavyStatus, error) {
	if base != nil {
		return r.query(ctx, `WHERE state IN ('queued', 'running') AND base_id = $1 ORDER BY id`, *base)
	}
	return r.query(ctx, `WHERE state IN ('queued', 'running') ORDER BY id`)
}

// Recent lists a table's latest heavy jobs, newest first.
func (r *Runner) Recent(ctx context.Context, table uuid.UUID, limit int) ([]HeavyStatus, error) {
	limit = kpage.Limit(limit, 20, 100)
	return r.query(ctx, `WHERE table_id = $1 ORDER BY id DESC LIMIT $2`, table, limit)
}

func (r *Runner) query(ctx context.Context, where string, args ...any) ([]HeavyStatus, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, kind, base_id, table_id, state, done, total, phase, need_bytes, cancel_requested,
		       coalesce(error, ''), created_at, started_at, updated_at, finished_at
		FROM deskdb.heavy_jobs `+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (HeavyStatus, error) {
		var s HeavyStatus
		err := row.Scan(&s.ID, &s.Kind, &s.BaseID, &s.TableID, &s.State, &s.Done, &s.Total, &s.Phase, &s.NeedBytes,
			&s.CancelRequested, &s.Error, &s.CreatedAt, &s.StartedAt, &s.UpdatedAt, &s.FinishedAt)
		return s, err
	})
}

// Prune deletes finished heavy jobs older than keep.
func (r *Runner) Prune(ctx context.Context, keep time.Duration) error {
	_, err := r.pool.Exec(ctx, `
		DELETE FROM deskdb.heavy_jobs WHERE state IN ('done', 'failed', 'cancelled') AND finished_at < now() - $1::interval`,
		fmt.Sprintf("%d seconds", int64(keep.Seconds())))
	return err
}
