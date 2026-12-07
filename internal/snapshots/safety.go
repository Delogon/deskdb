package snapshots

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Safety snapshots (M6-A02). An agent's bulk damage must always be
// recoverable from a snapshot no older than the change. Before a token's first
// write to a base that has no snapshot younger than 24 hours, and before a
// single change above 1,000 records made with a token, DeskDB starts a snapshot
// of kind safety and holds the write until the snapshot's read point is fixed:
// from then on the archive cannot contain the write. The archive itself goes on
// in the background.
const (
	// safetyAge is how young a snapshot must be to count as a recent one.
	safetyAge = 24 * time.Hour
	// safetyLargeChange is the number of records above which a change gets a
	// snapshot of its own.
	safetyLargeChange = 1000
	// safetyBurst is how long a safety snapshot covers further large changes.
	safetyBurst = 60 * time.Second
	// safetyWait is how long a write waits for the read point.
	safetyWait = 10 * time.Second
	// safetyKeep is how many safety snapshots a base keeps.
	safetyKeep = 3
	// safetyFix is what to do about a snapshot that cannot be taken.
	safetyFix = "Free snapshot space in Base settings › Snapshots, or ask an admin."
)

type safetyState struct {
	mu    sync.Mutex
	locks map[uuid.UUID]*sync.Mutex
	// slots holds one entry for each safety dump being written.
	slots chan struct{}
}

// slotsOf returns the channel that limits the dumps of the instance to n.
func (s *safetyState) slotsOf(n int) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.slots == nil {
		s.slots = make(chan struct{}, max(n, 1))
	}
	return s.slots
}

// baseLock serialises the safety decisions of one base, so that two writes
// at once take one snapshot.
func (s *safetyState) baseLock(id uuid.UUID) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.locks == nil {
		s.locks = map[uuid.UUID]*sync.Mutex{}
	}
	l, ok := s.locks[id]
	if !ok {
		l = &sync.Mutex{}
		s.locks[id] = l
	}
	return l
}

// Safeguard takes a safety snapshot of the base when a token's write of
// records needs one, and returns when its read point is fixed. It returns a
// *history.SafetyError when the snapshot cannot be taken. A write that needs
// none returns at once.
func (s *Service) Safeguard(ctx context.Context, baseID uuid.UUID, records int) error {
	lock := s.safety.baseLock(baseID)
	lock.Lock()
	defer lock.Unlock()

	need, err := s.needsSafety(ctx, baseID, records)
	if err != nil {
		return &history.SafetyError{Cause: "the snapshots of the base could not be read", Fix: safetyFix}
	}
	if !need {
		return nil
	}
	return s.takeSafety(ctx, baseID)
}

// needsSafety applies the two triggers: no snapshot younger than 24 hours, or
// a change above 1,000 records without a safety snapshot of the last minute.
func (s *Service) needsSafety(ctx context.Context, baseID uuid.UUID, records int) (bool, error) {
	// A snapshot that was started and never finished stays pending for good.
	if _, err := s.pool.Exec(ctx, `
		UPDATE deskdb.base_snapshots SET state = 'failed', error = 'interrupted', finished_at = now()
		WHERE base_id = $1 AND kind = 'safety' AND state = 'pending' AND created_at < now() - interval '6 hours'`, baseID); err != nil {
		return false, err
	}
	var recent, burst bool
	err := s.pool.QueryRow(ctx, `
		SELECT
		  EXISTS (SELECT 1 FROM deskdb.base_snapshots
		          WHERE base_id = $1 AND coalesce(read_point_at, created_at) > now() - $2::interval
		            AND (state = 'ready' OR (kind = 'safety' AND read_point_at IS NOT NULL AND state <> 'failed'))),
		  EXISTS (SELECT 1 FROM deskdb.base_snapshots
		          WHERE base_id = $1 AND kind = 'safety' AND state <> 'failed'
		            AND (read_point_at > now() - $3::interval
		                 -- A dump of this base still being written covers
		                 -- the burst whatever its age: never two at once.
		                 OR (state = 'pending' AND read_point_at IS NOT NULL)))`,
		baseID, fmt.Sprintf("%d seconds", int(safetyAge.Seconds())), fmt.Sprintf("%d seconds", int(safetyBurst.Seconds()))).
		Scan(&recent, &burst)
	if err != nil {
		return false, err
	}
	if !recent {
		return true, nil
	}
	return records > safetyLargeChange && !burst, nil
}

// takeSafety creates the snapshot and waits until its read point is fixed.
func (s *Service) takeSafety(ctx context.Context, baseID uuid.UUID) error {
	fail := func(cause string) error { return &history.SafetyError{Cause: cause, Fix: safetyFix} }
	if s.engine == nil || s.engine.Tools == nil || s.files == nil {
		return &history.SafetyError{Cause: "snapshots are not available on this instance",
			Fix: "Ask an admin to turn snapshots and backups on."}
	}
	b, err := s.baseOf(ctx, baseID)
	if err != nil {
		return fail("the base could not be read")
	}
	if s.limits != nil {
		// The archive is about as large as the last one; with none yet, any
		// room will do.
		var last int64
		_ = s.pool.QueryRow(ctx, `
			SELECT coalesce((SELECT size_bytes FROM deskdb.base_snapshots
			                 WHERE base_id = $1 AND state = 'ready' ORDER BY created_at DESC LIMIT 1), 0)`, baseID).Scan(&last)
		if err := s.limits.CheckAttachment(ctx, b.WorkspaceID, max(last, 1)); err != nil {
			return fail("the workspace's storage is full (" + err.Error() + ")")
		}
	}
	release, err := s.acquireSafetySlot(ctx)
	if err != nil {
		return err
	}
	var gave bool
	defer func() { // until the goroutine below owns the place
		if !gave {
			release()
		}
	}()

	var snapID, runID uuid.UUID
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if busy, err := activeRun(ctx, tx, baseID, "restore"); err != nil {
			return err
		} else if busy {
			return kernel.Conflict("the base is being restored")
		}
		var err error
		name := "Safety snapshot " + time.Now().UTC().Format("2006-01-02 15:04:05") + " UTC"
		if snapID, err = s.newSnapshot(ctx, tx, b, name, KindSafety, nil); err != nil {
			return err
		}
		runID, err = newRun(ctx, tx, b, "take", &snapID, nil, nil)
		return err
	})
	if err != nil {
		var conflict *kernel.ConflictError
		if errors.As(err, &conflict) {
			return fail(conflict.Reason)
		}
		return fail("the snapshot could not be started")
	}

	// The archive is written by this process, not by the job queue, whose wait
	// is unbounded: the write must not wait for a free worker.
	reached := make(chan struct{})
	var once sync.Once
	readPoint := func() {
		once.Do(func() {
			_, err := s.pool.Exec(context.WithoutCancel(ctx), `UPDATE deskdb.base_snapshots SET read_point_at = now() WHERE id = $1`, snapID)
			if err != nil {
				s.log.Warn("snapshots: note the read point of a safety snapshot", "snapshot", snapID, "err", err)
			}
			close(reached)
		})
	}
	failed := make(chan error, 1)
	bg := context.WithoutCancel(ctx)
	gave = true // the goroutine gives the place back when the dump ends
	go func() {
		defer release()
		bg, cancel := context.WithTimeout(bg, 4*time.Hour)
		defer cancel()
		s.progress(bg, runID, "Reading the base", 5)
		if err := s.writeSnapshotAt(bg, snapID, nil, func(p int) { s.progress(bg, runID, "Storing the snapshot", p) }, readPoint); err != nil {
			s.failRun(runID, err)
			failed <- err
			return
		}
		s.finishRun(bg, runID)
		s.pruneSafety(bg, baseID, b.WorkspaceID)
	}()

	timer := time.NewTimer(safetyWait)
	defer timer.Stop()
	select {
	case <-reached:
		return nil
	case err := <-failed:
		// The details (pg_dump output, paths) go to the log, not the client.
		s.log.Warn("snapshots: safety snapshot failed", "snapshot", snapID, "err", err)
		return fail("the snapshot could not be written")
	case <-timer.C:
		return fail("the snapshot did not start within 10 seconds")
	case <-ctx.Done():
		return ctx.Err()
	}
}

// acquireSafetySlot waits up to safetyWait for a place among the safety dumps
// of the instance and returns the function that gives it back. Without a place
// the write is refused with a message that asks to try again.
func (s *Service) acquireSafetySlot(ctx context.Context) (func(), error) {
	slots := s.safety.slotsOf(s.safetySlots)
	timer := time.NewTimer(s.safetyWait())
	defer timer.Stop()
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, nil
	case <-timer.C:
		return nil, &history.SafetyError{Cause: "other safety snapshots are still being written", Fix: "Try again in a minute."}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Service) safetyWait() time.Duration {
	if s.safetyWaitFor > 0 {
		return s.safetyWaitFor
	}
	return safetyWait
}

// pruneSafety keeps the newest safety snapshots of the base that are ready
// and drops the others, failed attempts included.
func (s *Service) pruneSafety(ctx context.Context, baseID, workspaceID uuid.UUID) {
	rows, err := s.pool.Query(ctx, `
		SELECT id FROM deskdb.base_snapshots
		WHERE base_id = $1 AND kind = 'safety'
		  AND (state = 'failed' OR id NOT IN (
		        SELECT id FROM deskdb.base_snapshots WHERE base_id = $1 AND kind = 'safety' AND state <> 'failed'
		        ORDER BY created_at DESC, id DESC LIMIT $2))
		  AND state <> 'pending'`, baseID, safetyKeep)
	if err != nil {
		s.log.Warn("snapshots: list old safety snapshots", "base", baseID, "err", err)
		return
	}
	old, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		s.log.Warn("snapshots: list old safety snapshots", "base", baseID, "err", err)
		return
	}
	for _, id := range old {
		sn, ws, err := s.loadSnapshot(ctx, s.pool, id)
		if err != nil {
			continue
		}
		if err := s.deleteSnapshot(ctx, sn, ws, nil, "retention"); err != nil {
			s.log.Warn("snapshots: remove an old safety snapshot", "snapshot", id, "err", err)
		}
	}
}

// baseOf reads a live base.
func (s *Service) baseOf(ctx context.Context, baseID uuid.UUID) (baseInfo, error) {
	var b baseInfo
	err := s.pool.QueryRow(ctx, `SELECT id, workspace_id, name FROM deskdb.bases WHERE id = $1 AND deleted_at IS NULL`, baseID).
		Scan(&b.ID, &b.WorkspaceID, &b.Name)
	return b, err
}
