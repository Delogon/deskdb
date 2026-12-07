// Package convert converts a table between the standard and the time-series
// storage (M7-D15). It is the most dangerous job of M7: it rewrites a table
// that holds real data. So it is built to be boring:
//
//   - A pre-flight says what blocks the conversion, what will be different
//     afterwards, how much disk and time it needs. The person confirms by
//     typing the table's name.
//   - The job runs in the heavy lane, in phases stored in
//     deskdb.table_conversions (migration 0090): a safety snapshot, the write
//     block (reads go on), the copy into a new physical table in chunks of
//     10,000 records with a checkpoint each, a verification (count and a
//     checksum over every value), and the swap in one transaction. Until the
//     swap, cancelling or a crash followed by a cancel drops the new table and
//     lifts the block: nothing has changed. A crash followed by a resume goes
//     on from the last checkpoint: the new ids are deterministic
//     (timeseries.ConvertedID).
//   - The swap re-keys everything that names a record by its id (comments,
//     notifications, the record history and through it the change sets and
//     undo, the trash), changes deskdb.tables.physical_name and the storage,
//     and writes one table.converted audit event. Afterwards only the old
//     physical table and the mapping are left to drop, which is idempotent.
//
// The reverse (time series to standard) is the same job without new ids.
// docs/guide/converting-a-table.md explains it to people.
package convert

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/advisor"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/settings"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/timeseries/manage"
)

// Directions of a conversion.
const (
	ToTimeSeries = "to_time_series"
	ToStandard   = "to_standard"
)

// Phases of a conversion, as stored.
const (
	PhaseQueued    = "queued"
	PhaseSnapshot  = "snapshot"
	PhaseBlock     = "block"
	PhaseCopy      = "copy"
	PhaseVerify    = "verify"
	PhaseSwapped   = "swapped"
	PhaseDone      = "done"
	PhaseCancelled = "cancelled"
	PhaseFailed    = "failed"
)

// JobKind is the queue job that runs a conversion in the heavy lane.
const JobKind = "table.convert"

// SweepKind is the job that ends conversions whose job is gone and lifts
// write blocks that nothing holds any more.
const SweepKind = "table.convert_sweep"

// chunkSize is how many records one copy transaction moves.
const chunkSize = 10_000

// Notice is the message to the person who started a conversion when it ends.
type Notice struct {
	Recipient   uuid.UUID
	WorkspaceID uuid.UUID
	TableID     uuid.UUID
	Title       string
	Excerpt     string
}

// Options builds a Service. Pool, Tables, Series, Heavy and Queue are needed.
type Options struct {
	Pool     *pgxpool.Pool
	Tables   *tables.Service
	Series   *manage.Service
	Advisor  *advisor.Service
	Heavy    *jobs.Runner
	Queue    *jobs.Queue
	Settings *settings.Store
	Profile  kernel.Profile
	// Safeguard takes the safety snapshot of a base and returns when its read
	// point is fixed (snapshots.Service.Safeguard). Nil: no snapshot.
	Safeguard func(ctx context.Context, baseID uuid.UUID) error
	// FreeBytes is the free disk of the database volume above its critical
	// line, or -1 when it is not known.
	FreeBytes func(ctx context.Context) int64
	// Notify tells the starter that the conversion ended, in tx.
	Notify func(ctx context.Context, tx pgx.Tx, n Notice) error
	Log    *slog.Logger
}

// Service converts tables.
type Service struct {
	o     Options
	job   jobs.Kind[jobArgs]
	now   func() time.Time
	hooks testHooks
}

type jobArgs struct {
	ConversionID uuid.UUID `json:"conversionId"`
}

// New creates the service and registers its jobs on the queue (before the
// queue starts), and words the refusal of a write to a table being converted.
func New(o Options) (*Service, error) {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	s := &Service{o: o, now: time.Now}
	if o.Queue != nil {
		// A disk guard trip or a shutdown ends an attempt; the next one goes on
		// from the last checkpoint. The attempts are many and the backoff long,
		// so that a full disk pauses the conversion instead of ending it.
		s.job = jobs.Register(o.Queue, JobKind, jobs.KindOptions{
			MaxAttempts: 20, Timeout: 24 * time.Hour, Backoff: time.Minute, MaxBackoff: 30 * time.Minute, MaxConcurrent: 1,
		}, func(ctx context.Context, j jobs.Job[jobArgs]) error {
			return s.runJob(ctx, j.Args.ConversionID, j.Attempt)
		})
		sweep := jobs.Register(o.Queue, SweepKind, jobs.KindOptions{MaxAttempts: 1, Timeout: 30 * time.Minute},
			func(ctx context.Context, _ jobs.Job[struct{}]) error { return s.Sweep(ctx) })
		if err := sweep.Every(SweepKind, "@every 10m", struct{}{}); err != nil {
			return nil, err
		}
	}
	if o.Tables != nil {
		o.Tables.SetWriteBlockText(s.blockText)
	}
	return s, nil
}

// testHooks let the tests stop a run at a phase, as a crash would.
type testHooks struct {
	afterPhase func(phase string) error
	afterChunk func(copied int64) error
}

// SetTestHooks makes a run return the hook's error right after a phase is
// stored, or after a chunk is copied: what a killed process leaves behind.
// For tests only.
func (s *Service) SetTestHooks(afterPhase func(phase string) error, afterChunk func(copied int64) error) {
	s.hooks = testHooks{afterPhase: afterPhase, afterChunk: afterChunk}
}
