// Package manage is the part of time series tables that needs the
// partitioning engine (M7-D07): the partitions a write needs, the cache of
// what each table covers, the daily premake list, and the work done when a
// time series is created (the tables.TimeSeriesHook).
package manage

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/advisor"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/partition"
	"github.com/Delogon/deskdb/internal/settings"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/timeseries"
)

// DefineSettings declares the settings of time series tables.
func DefineSettings(s *settings.Store) {
	s.Define(settings.Def{
		Key: timeseries.KeyFutureWindowDays, Kind: settings.KindInt, Default: int64(timeseries.DefaultFutureWindowDays), Min: 1, Max: 36500,
		Description: "How many days ahead of now the time of a reading in a time series table may lie. " +
			"Readings further ahead, and readings before 1970, are refused.",
	})
}

// Premake is how many partitions of its width a time series keeps ready
// ahead of now.
const Premake = 3

// SpecOf is the partitioning of a time series table: range partitions on the
// id, whose bounds are Floor of their start.
func SpecOf(t tables.Table) partition.Spec {
	return partition.Spec{
		Schema: t.SchemaName, Table: t.PhysicalName, Key: "id", Kind: partition.KeyUUIDv7,
		Width: t.Storage.PartitionWidth, Premake: Premake,
	}
}

// Service makes sure that the partitions a write needs exist, keeps a cache
// of the ranges each time series covers, and lists the time series for the
// daily premake.
type Service struct {
	pool     *pgxpool.Pool
	engine   *partition.Engine
	settings *settings.Store
	now      func() time.Time
	advisor  *advisor.Service

	mu      sync.Mutex
	covered map[uuid.UUID][]span
}

// span is the range of one partition, From inclusive.
type span struct{ from, to time.Time }

// New returns the service.
func New(pool *pgxpool.Pool, engine *partition.Engine, s *settings.Store) *Service {
	return &Service{pool: pool, engine: engine, settings: s, now: time.Now, covered: map[uuid.UUID][]span{}}
}

// Engine is the partitioning engine the service uses.
func (s *Service) Engine() *partition.Engine { return s.engine }

// FutureWindowDays is timeseries.future_window_days.
func (s *Service) FutureWindowDays(ctx context.Context) int {
	if s == nil || s.settings == nil {
		return timeseries.DefaultFutureWindowDays
	}
	n, err := s.settings.Int(ctx, timeseries.KeyFutureWindowDays)
	if err != nil || n <= 0 {
		return timeseries.DefaultFutureWindowDays
	}
	return int(n)
}

// Check refuses a time outside the range a reading may have, as a message
// for the person.
func (s *Service) Check(ctx context.Context, t time.Time) error {
	if err := timeseries.CheckTime(t, s.clock(), s.FutureWindowDays(ctx)); err != nil {
		return kernel.Invalid(err.Error())
	}
	return nil
}

func (s *Service) clock() time.Time {
	if s == nil || s.now == nil {
		return time.Now()
	}
	return s.now()
}

// Covers reports whether the partitions the cache knows of cover every
// moment in [from, to]. It reads nothing: a miss is answered by Ensure.
func (s *Service) Covers(tableID uuid.UUID, from, to time.Time) bool {
	s.mu.Lock()
	spans := s.covered[tableID]
	s.mu.Unlock()
	return covers(spans, from, to)
}

// covers reports whether spans, oldest first and without overlap, cover
// [from, to].
func covers(spans []span, from, to time.Time) bool {
	cur := from
	for _, sp := range spans {
		if !sp.to.After(cur) {
			continue
		}
		if sp.from.After(cur) {
			return false
		}
		cur = sp.to
		if cur.After(to) {
			return true
		}
	}
	return false
}

// Ensure creates the partitions the moments [from, to] need, in their own
// transaction, and refreshes the cache. The caller has no transaction open on
// the table: creating a partition takes a lock on the parent. A write over
// the partition cap is refused with the engine's message.
func (s *Service) Ensure(ctx context.Context, t tables.Table, from, to time.Time) error {
	if s.refresh(ctx, t) == nil && s.Covers(t.ID, from, to) {
		return nil
	}
	if err := s.engine.Ensure(ctx, SpecOf(t), from, to.Add(time.Millisecond)); err != nil {
		return refusal(err)
	}
	return s.refresh(ctx, t)
}

// EnsureTx creates the partitions [from, to] needs inside tx, for a write
// that runs in a transaction it does not own: an import, a template, a
// duplicate or a restore, whose table may not even be committed yet. The
// transaction keeps the parent's lock until it ends.
//
// It does not trust the cache: a failed insert cannot be tried again inside
// the caller's transaction.
func (s *Service) EnsureTx(ctx context.Context, tx pgx.Tx, t tables.Table, from, to time.Time) error {
	spec := SpecOf(t)
	width := spec.Width
	if width == "" {
		width = partition.WidthMonth
	}
	if err := db.SetBasesRole(ctx, tx); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `SELECT deskdb.partition_ensure($1::regclass, 'uuidv7', $2, $3, $4, $5)`,
		sqlbuilder.Ident(spec.Schema, spec.Table), width, s.maxPartitions(ctx), from, to.Add(time.Millisecond))
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "54000" {
			return kernel.Invalid(pgErr.Message)
		}
		return fmt.Errorf("timeseries: ensure partitions: %w", err)
	}
	// The partitions are only certain once the transaction commits, so the
	// cache is not told.
	return db.ResetRole(ctx, tx)
}

// CoversAt reports whether the partitions the cache knows of contain every
// one of moments. It reads nothing: a miss is answered by EnsureAt.
func (s *Service) CoversAt(tableID uuid.UUID, moments []time.Time) bool {
	s.mu.Lock()
	spans := s.covered[tableID]
	s.mu.Unlock()
	return coversAt(spans, moments)
}

// coversAt reports whether every moment lies in one of spans (oldest first,
// without overlap).
func coversAt(spans []span, moments []time.Time) bool {
	for _, m := range moments {
		i := sort.Search(len(spans), func(i int) bool { return spans[i].to.After(m) })
		if i == len(spans) || spans[i].from.After(m) {
			return false
		}
	}
	return true
}

// EnsureAt creates the partitions that contain one of moments, and no
// others, in their own transaction, and refreshes the cache. The caller has
// no transaction open on the table. A write over the partition cap is
// refused with the engine's message.
func (s *Service) EnsureAt(ctx context.Context, t tables.Table, moments []time.Time) error {
	if s.refresh(ctx, t) == nil && s.CoversAt(t.ID, moments) {
		return nil
	}
	if err := s.engine.EnsureAt(ctx, SpecOf(t), moments); err != nil {
		return refusal(err)
	}
	return s.refresh(ctx, t)
}

// EnsureAtTx is EnsureAt inside tx, for a write in a transaction the caller
// owns (an import, a restore). It does not trust the cache, and tells it
// nothing: the partitions are only certain once the transaction commits.
func (s *Service) EnsureAtTx(ctx context.Context, tx pgx.Tx, t tables.Table, moments []time.Time) error {
	spec := SpecOf(t)
	width := spec.Width
	if width == "" {
		width = partition.WidthMonth
	}
	if err := db.SetBasesRole(ctx, tx); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `SELECT deskdb.partition_ensure_at($1::regclass, 'uuidv7', $2, $3, $4)`,
		sqlbuilder.Ident(spec.Schema, spec.Table), width, s.maxPartitions(ctx), moments)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "54000" {
			return kernel.Invalid(pgErr.Message)
		}
		return fmt.Errorf("timeseries: ensure partitions: %w", err)
	}
	return db.ResetRole(ctx, tx)
}

func (s *Service) maxPartitions(ctx context.Context) int {
	if s.settings != nil {
		if n, err := s.settings.Int(ctx, partition.KeyMaxPartitions); err == nil && n > 0 {
			return int(n)
		}
	}
	return partition.DefaultMaxPartitions
}

// refusal turns the engine's cap error into a message for the person.
func refusal(err error) error {
	if errors.Is(err, partition.ErrTooManyPartitions) {
		msg := err.Error()
		if i := len(partition.ErrTooManyPartitions.Error()) + 2; len(msg) > i {
			msg = msg[i:]
		}
		return kernel.Invalid(msg)
	}
	return err
}

// refresh reads the partitions of t into the cache.
func (s *Service) refresh(ctx context.Context, t tables.Table) error {
	parts, err := s.engine.List(ctx, SpecOf(t))
	if err != nil {
		return err
	}
	spans := make([]span, 0, len(parts))
	for _, p := range parts {
		spans = append(spans, span{from: p.From, to: p.To})
	}
	s.mu.Lock()
	s.covered[t.ID] = spans
	s.mu.Unlock()
	return nil
}

// Forget drops what the cache knows of a table (after a restore that
// replaced its partitions, or a purge).
func (s *Service) Forget(tableID uuid.UUID) {
	s.mu.Lock()
	delete(s.covered, tableID)
	s.mu.Unlock()
}

// Watched lists every live time series for the daily premake of the
// partitioning engine (partition.Engine.Watch).
func (s *Service) Watched(ctx context.Context) ([]partition.Spec, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT b.schema_name, t.physical_name, coalesce(t.partition_width, '')
		FROM deskdb.tables t JOIN deskdb.bases b ON b.id = t.base_id
		WHERE t.storage_kind = '`+string(tables.StorageTimeSeries)+`' AND t.deleted_at IS NULL AND b.deleted_at IS NULL`)
	if err != nil {
		return nil, fmt.Errorf("timeseries: list time series: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (partition.Spec, error) {
		var t tables.Table
		err := r.Scan(&t.SchemaName, &t.PhysicalName, &t.Storage.PartitionWidth)
		return SpecOf(t), err
	})
}

// EnsureAround makes the partitions of a new time series: from one width
// before now to Premake widths ahead.
func (s *Service) EnsureAround(ctx context.Context, t tables.Table) error {
	now := s.clock().UTC()
	from, to := around(now, SpecOf(t).Width)
	return s.Ensure(ctx, t, from, to)
}

func around(now time.Time, width string) (time.Time, time.Time) {
	switch width {
	case partition.WidthDay:
		return now.AddDate(0, 0, -1), now.AddDate(0, 0, Premake)
	case partition.WidthWeek:
		return now.AddDate(0, 0, -7), now.AddDate(0, 0, 7*Premake)
	case partition.WidthYear:
		return now.AddDate(-1, 0, 0), now.AddDate(Premake, 0, 0)
	}
	return now.AddDate(0, -1, 0), now.AddDate(0, Premake, 0)
}
