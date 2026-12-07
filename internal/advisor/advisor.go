// Package advisor is the index advisor and the managed indexes (M7-D02).
//
// DeskDB knows which sorts and filters its views and API calls use. The
// Recorder keeps the shape of each list query of each table (field ids,
// directions and operator classes, never a value) and flushes them to
// deskdb.query_shapes. The Source reads those shapes together with
// PostgreSQL's statistics and proposes the few B-tree indexes that would help,
// as findings of table health ("index.missing", "index.unused"). With
// storage.auto_index on (the default) a job applies one such proposal at a
// time at a quiet moment.
//
// Every index DeskDB builds is listed in deskdb.managed_indexes, is built with
// CREATE INDEX CONCURRENTLY in the heavy lane, and is the only kind of index
// DeskDB ever drops. Index names are di_<hash> and never contain labels.
//
// The tables of this package are instance state (not in a base backup): after
// a restore the advisor proposes again, and an index the restored schema
// already holds is adopted when it is asked for.
package advisor

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/partition"
	"github.com/Delogon/deskdb/internal/settings"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
)

// Settings of the advisor (contracts section 14).
const (
	// KeyAutoIndex switches automatic indexes for the instance; a base can
	// switch them off (or on) for itself.
	KeyAutoIndex = "storage.auto_index"
	// KeyMaxIndexes is the most B-tree indexes DeskDB manages per table.
	KeyMaxIndexes = "storage.max_indexes_per_table"
)

// DefaultMaxIndexes is the default of KeyMaxIndexes.
const DefaultMaxIndexes = 6

// DefineSettings declares the instance settings of the advisor.
func DefineSettings(s *settings.Store) {
	s.Define(settings.Def{
		Key: KeyAutoIndex, Kind: settings.KindBool, Default: true,
		Description: "Let DeskDB build indexes by itself for the sorts and filters that views and API calls use often, " +
			"one at a time and when nothing else heavy runs. A base can switch it off for itself. When off, the advice " +
			"waits for a click in the table health view.",
	})
	s.Define(settings.Def{
		Key: KeyMaxIndexes, Kind: settings.KindInt, Default: int64(DefaultMaxIndexes), Min: 1, Max: 64,
		Description: "The most B-tree indexes DeskDB keeps for one table. Every index makes writes a little slower and uses disk.",
	})
}

// Index kinds.
const (
	KindBTree    = "btree"
	KindFullText = "fulltext"
	KindVector   = "vector"
)

// Index states.
const (
	StateBuilding = "building"
	StateReady    = "ready"
	StateFailed   = "failed"
	StateDropping = "dropping"
)

// Job kinds and schedules.
const (
	// KindBuild is the queue job that runs one index build in the heavy lane.
	KindBuild = "advisor.build"
	// KindFlush adds the shapes in memory to deskdb.query_shapes.
	KindFlush = "advisor.flush"
	// KindMaintain proposes (and, when automatic, builds) one index, looks at
	// which indexes are used and drops unused system-made ones.
	KindMaintain = "advisor.maintain"

	flushSchedule    = "@every 5m"
	maintainSchedule = "17 * * * *"
)

// UnusedAfter is how long a system-made index may go unused before DeskDB
// drops it.
const UnusedAfter = 30 * 24 * time.Hour

// Options builds a Service.
type Options struct {
	Pool     *pgxpool.Pool
	Tables   *tables.Service
	Settings *settings.Store
	Queue    *jobs.Queue
	Heavy    *jobs.Runner
	Log      *slog.Logger
	// Authz checks who may read and switch the per-base setting.
	Authz BaseAuthz
	// Snapshot gives the statistics of one table; nil uses the catalogue
	// snapshot of this package. The table health service replaces it.
	Snapshot func(ctx context.Context, t tables.Table) (tablehealth.Snapshot, error)
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// VectorMemoryMB is the maintenance_work_mem of a vector index build
	// (M7-D12); 0 leaves the server's setting.
	VectorMemoryMB int
}

// Service is the advisor: shapes, managed indexes and the health source.
type Service struct {
	pool     *pgxpool.Pool
	tables   *tables.Service
	settings *settings.Store
	heavy    *jobs.Runner
	log      *slog.Logger
	authz    BaseAuthz
	snapshot func(ctx context.Context, t tables.Table) (tablehealth.Snapshot, error)
	now      func() time.Time
	vecMemMB int
	// partitions builds the indexes of time series, partition by partition.
	partitions *partition.Engine

	// Shapes is the recorder the records service is given.
	Shapes *Recorder

	build    jobs.Kind[buildArgs]
	flush    jobs.Kind[struct{}]
	maintain jobs.Kind[struct{}]
}

// New creates the service and registers its jobs on the queue (before the
// queue starts).
func New(o Options) (*Service, error) {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	s := &Service{
		pool: o.Pool, tables: o.Tables, settings: o.Settings, heavy: o.Heavy, log: o.Log,
		authz: o.Authz, snapshot: o.Snapshot, now: o.Now, Shapes: NewRecorder(), vecMemMB: o.VectorMemoryMB,
		partitions: partition.New(o.Pool, o.Settings),
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.snapshot == nil {
		s.snapshot = s.CatalogueSnapshot
	}
	if o.Queue != nil {
		s.build = jobs.Register(o.Queue, KindBuild, jobs.KindOptions{MaxAttempts: 3, Timeout: 12 * time.Hour, Backoff: time.Minute},
			func(ctx context.Context, j jobs.Job[buildArgs]) error { return s.runBuild(ctx, j.Args.IndexID) })
		s.flush = jobs.Register(o.Queue, KindFlush, jobs.KindOptions{MaxAttempts: 1, Timeout: time.Minute},
			func(ctx context.Context, _ jobs.Job[struct{}]) error { return s.Flush(ctx) })
		s.maintain = jobs.Register(o.Queue, KindMaintain, jobs.KindOptions{MaxAttempts: 1, Timeout: 30 * time.Minute},
			func(ctx context.Context, _ jobs.Job[struct{}]) error { return s.Maintain(ctx) })
		if err := s.flush.Every("advisor-flush", flushSchedule, struct{}{}); err != nil {
			return nil, err
		}
		if err := s.maintain.Every("advisor-maintain", maintainSchedule, struct{}{}); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Source returns the table health source of the advisor.
func (s *Service) Source() tablehealth.Source { return source{s} }

// autoIndexOn tells whether automatic indexes are on for a base: its own
// switch when it has one, else the instance setting.
func (s *Service) autoIndexOn(ctx context.Context, baseID uuid.UUID) (bool, error) {
	var own *bool
	if err := s.pool.QueryRow(ctx, `SELECT auto_index FROM deskdb.advisor_bases WHERE base_id = $1`, baseID).Scan(&own); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	if own != nil {
		return *own, nil
	}
	return s.instanceAuto(ctx)
}

func (s *Service) instanceAuto(ctx context.Context) (bool, error) {
	if s.settings == nil {
		return true, nil
	}
	return s.settings.Bool(ctx, KeyAutoIndex)
}

func (s *Service) maxIndexes(ctx context.Context) int {
	if s.settings == nil {
		return DefaultMaxIndexes
	}
	n, err := s.settings.Int(ctx, KeyMaxIndexes)
	if err != nil || n < 1 {
		return DefaultMaxIndexes
	}
	return int(n)
}

// record writes one audit event of the advisor inside tx. actor is nil for
// work DeskDB does by itself.
func record(ctx context.Context, tx audit.Execer, action audit.Action, workspaceID uuid.UUID, actor *uuid.UUID, objectType string, objectID uuid.UUID, details map[string]any) error {
	return audit.Record(ctx, tx, audit.Entry{
		WorkspaceID: &workspaceID, ActorID: actor, Action: action,
		ObjectType: objectType, ObjectID: objectID.String(), Details: details,
	})
}

var errNotFound = kernel.NotFound("index")
