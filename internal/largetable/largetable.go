// Package largetable is large-table mode (M7-D08): what DeskDB does
// differently once table health calls a table large. The list, count, group
// and footer behaviour lives in internal/records and asks this package how big
// a table is and how long a list may take; this package also holds a table's
// own history retention.
package largetable

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/settings"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
)

// KeyListTimeout is the instance setting that says how long a list of a large
// table may run before it is stopped with an explanation.
const KeyListTimeout = "storage.list_timeout_seconds"

// DefaultListTimeout is the starting value of storage.list_timeout_seconds.
const DefaultListTimeout = 15

// DefineSettings declares storage.list_timeout_seconds.
func DefineSettings(s *settings.Store) {
	s.Define(settings.Def{
		Key: KeyListTimeout, Kind: settings.KindInt, Default: int64(DefaultListTimeout), Min: 1, Max: 600,
		Description: "How many seconds a list, a count or a footer of a large table may run. A list that takes longer " +
			"is stopped, and the answer says which sort or filter is slow and that an index is being built or can be built.",
	})
}

// Options are what New needs.
type Options struct {
	Pool     *pgxpool.Pool
	Tables   *tables.Service
	Authz    *authz.Service
	Health   *tablehealth.Service
	Settings *settings.Store
	Queue    *jobs.Queue
	Log      *slog.Logger
	// GlobalKeep is how long record history is kept for every table
	// (DESKDB_HISTORY_RETENTION); zero keeps it forever.
	GlobalKeep time.Duration
	// Now is the clock; nil: time.Now.
	Now func() time.Time
}

// Service is large-table mode.
type Service struct {
	o   Options
	log *slog.Logger
}

// New creates the service and, with a queue, registers the daily job that
// applies the tables' own history retention. Call it before the queue starts.
func New(o Options) (*Service, error) {
	s := &Service{o: o, log: o.Log}
	if s.log == nil {
		s.log = slog.Default()
	}
	if o.Now == nil {
		s.o.Now = time.Now
	}
	if o.Queue != nil {
		if err := s.registerPrune(o.Queue); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Estimate is the catalogue's estimate of a table's records and whether the
// table is large (records.LargeMode).
func (s *Service) Estimate(ctx context.Context, t tables.Table) (int64, bool) {
	if s.o.Health == nil {
		return 0, false
	}
	rows, class := s.o.Health.RowEstimate(ctx, t)
	return rows, class == tablehealth.Large
}

// ListTimeout is storage.list_timeout_seconds (records.LargeMode).
func (s *Service) ListTimeout(ctx context.Context) time.Duration {
	n := int64(DefaultListTimeout)
	if s.o.Settings != nil {
		if v, err := s.o.Settings.Int(ctx, KeyListTimeout); err == nil && v > 0 {
			n = v
		}
	}
	return time.Duration(n) * time.Second
}

// IndexState says "building" while an index on any of the fields is being
// built for the table, and "none" otherwise (records.LargeMode).
func (s *Service) IndexState(ctx context.Context, t tables.Table, fieldIDs []uuid.UUID) string {
	var building bool
	err := s.o.Pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM deskdb.managed_indexes
			WHERE table_id = $1 AND state = 'building' AND field_ids && $2::uuid[])`, t.ID, fieldIDs).Scan(&building)
	if err == nil && building {
		return "building"
	}
	return "none"
}
