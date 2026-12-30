package tablehealth

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/settings"
	"github.com/Delogon/deskdb/internal/tables"
)

// KeyLargeRows is the instance setting that says from how many estimated rows
// a table is large (contracts section 14).
const KeyLargeRows = "storage.large_rows"

// DefineSettings declares storage.large_rows. Its starting value depends on
// the profile (kernel.LargeRows).
func DefineSettings(s *settings.Store, profile kernel.Profile) {
	s.Define(settings.Def{
		Key: KeyLargeRows, Kind: settings.KindInt, Default: kernel.LargeRows(profile), Min: 1, Max: 1 << 40,
		Description: "From how many records a table counts as large. A large table runs in large-table mode: " +
			"record counts are capped, the indexes its views need are built in the background, and search uses a full-text index. " +
			"The starting value depends on the profile: 1,000,000 on standard, 250,000 on pi. " +
			"A table enters large-table mode at 95 % of the value and leaves it below 90 %.",
	})
}

// Options are what New needs.
type Options struct {
	Pool     *pgxpool.Pool
	Tables   *tables.Service
	Authz    *authz.Service
	Settings *settings.Store
	// Heavy is the heavy lane whose jobs the views show and cancel. Nil: none.
	Heavy *jobs.Runner
	// Queue runs the daily sample job. Nil: no job is registered (tests).
	Queue *jobs.Queue
	// DiskRoom returns how many bytes the database volume can still grow
	// before the disk guard makes the instance read-only. ok is false when
	// the disk is not watched.
	DiskRoom func(ctx context.Context) (room int64, ok bool)
	Log      *slog.Logger
	// Now is the clock; nil: time.Now.
	Now func() time.Time
}

// Service knows how each user table is doing.
type Service struct {
	o        Options
	log      *slog.Logger
	builtins []builtinSource

	sampleJob jobs.Kind[sampleArgs]

	mu   sync.Mutex
	rows map[uuid.UUID]rowsCache
	// classes is the last size class of each table (see ClassAfter).
	classes map[uuid.UUID]SizeClass
	// seen are the suggestions requests have found (see remember).
	seen map[uuid.UUID]seenSuggestions
}

type rowsCache struct {
	rows int64
	at   time.Time
}

// rowsTTL is how long a table's row estimate is reused by SizeClass: callers
// ask on every list request.
const rowsTTL = 30 * time.Second

// New creates the service and, with a queue, registers the daily sample job
// (03:10 UTC). Call it before the queue starts.
func New(o Options) (*Service, error) {
	if o.Pool == nil || o.Tables == nil {
		return nil, fmt.Errorf("tablehealth: a pool and the tables service are required")
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	s := &Service{o: o, log: o.Log, rows: map[uuid.UUID]rowsCache{}, classes: map[uuid.UUID]SizeClass{}, seen: map[uuid.UUID]seenSuggestions{}}
	if s.log == nil {
		s.log = slog.Default()
	}
	s.builtins = builtinSources()
	if o.Queue != nil {
		if err := s.registerSampleJob(o.Queue); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// largeRows is storage.large_rows.
func (s *Service) largeRows(ctx context.Context) int64 { return LargeRows(ctx, s.o.Settings) }

// LargeRows is storage.large_rows in st (the standard profile's value when st
// is nil or holds none).
func LargeRows(ctx context.Context, st *settings.Store) int64 {
	if st == nil {
		return kernel.LargeRowsStandard
	}
	n, err := st.Int(ctx, KeyLargeRows)
	if err != nil || n <= 0 {
		return kernel.LargeRowsStandard
	}
	return n
}

// ClassOf is the size class of a row estimate for a large threshold, for a
// table of no known class: Large from about the threshold, Medium from about
// a tenth of it (ClassAfter).
func ClassOf(rows, largeRows int64) SizeClass { return ClassAfter(Small, rows, largeRows) }

// ClassAfter is the size class of a row estimate for a table whose class was
// prev. The estimate is not a count, and moves by a few per cent as
// statistics are refreshed, so a table enters a class from 95 % of its
// threshold (a table of "a million" records is large however its estimate
// rounds) and leaves it only below 90 %: a table near the line does not
// switch large-table mode on and off.
func ClassAfter(prev SizeClass, rows, largeRows int64) SizeClass {
	in := func(th int64, c SizeClass) bool {
		return rows*100 >= th*95 || (prev >= c && rows*10 >= th*9)
	}
	switch {
	case in(largeRows, Large):
		return Large
	case in(max(largeRows/10, 1), Medium):
		return Medium
	default:
		return Small
	}
}

// classFor is ClassAfter of the table's last class, which it remembers.
func (s *Service) classFor(id uuid.UUID, rows, largeRows int64) SizeClass {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := ClassAfter(s.classes[id], rows, largeRows)
	if len(s.classes) > 4096 {
		clear(s.classes)
	}
	s.classes[id] = c
	return c
}

// SizeClass says how big a table is: the one place that decides "large"
// (contracts section 4). It uses the catalogue's row estimate, cached for a
// short while, never a count of the table. A table without storage is Small.
func (s *Service) SizeClass(ctx context.Context, t tables.Table) SizeClass {
	return s.classFor(t.ID, s.rowEstimate(ctx, t.ID), s.largeRows(ctx))
}

func (s *Service) rowEstimate(ctx context.Context, id uuid.UUID) int64 {
	now := s.o.Now()
	s.mu.Lock()
	c, ok := s.rows[id]
	s.mu.Unlock()
	if ok && now.Sub(c.at) < rowsTTL {
		return c.rows
	}
	stats, err := readStats(ctx, s.o.Pool, nil, &id)
	if err != nil {
		s.log.Warn("table health: row estimate", "err", err)
		return c.rows
	}
	rows := stats[id].Rows
	s.mu.Lock()
	if len(s.rows) > 4096 {
		clear(s.rows)
	}
	s.rows[id] = rowsCache{rows: rows, at: now}
	s.mu.Unlock()
	return rows
}

// entry is a table with everything the sources and the views need.
type entry struct {
	Snapshot
	stat  tableStat
	facts Facts
	// findings are what the sources found, unfiltered and sorted by
	// severity (highest first).
	findings []Finding
	// partial: not every source had the time to look.
	partial bool
}

// Facts are numbers the built-in sources use beyond the Snapshot (the
// contract's Snapshot is fixed, and the sources of other items need no more).
type Facts struct {
	// Large is storage.large_rows.
	Large int64
	// LastVacuum and LastAnalyze are the latest manual or automatic run;
	// LastAutovacuum the latest automatic vacuum. Nil: never.
	LastVacuum, LastAutovacuum, LastAnalyze *time.Time
	// ModSinceAnalyze is the rows changed since the last analyze.
	ModSinceAnalyze int64
	// DeadRows is the estimate of dead row versions.
	DeadRows int64
	// TotalBytes is what the table takes on disk: heap, indexes and toast.
	TotalBytes int64
	// HasHistory is true when growth could be computed; BytesPerDay is the
	// growth of TotalBytes per day over DaysOfHistory days.
	HasHistory    bool
	BytesPerDay   int64
	DaysOfHistory float64
	// FirstSample is when the first daily sample was taken; zero when none.
	FirstSample time.Time
	// DiskRoom is how many bytes the database volume can grow before the
	// disk guard trips; DiskRoomKnown is false when the disk is not watched.
	DiskRoom      int64
	DiskRoomKnown bool
	// Partitions is the number of relations the table is stored in.
	Partitions int
	Now        time.Time
}

// build makes the entries of tables (loaded as the system) from one catalogue
// read. base or table narrow the read; nil reads everything.
func (s *Service) build(ctx context.Context, base, table *uuid.UUID, ts []tables.Table) ([]entry, error) {
	return s.entries(ctx, base, table, ts, true)
}

// SnapshotOf is the snapshot of a table already loaded as the system, without
// running the sources: what a source that needs the numbers of a table it was
// not handed (the index advisor's Apply) reads.
func (s *Service) SnapshotOf(ctx context.Context, t tables.Table) (Snapshot, error) {
	es, err := s.entries(ctx, &t.BaseID, &t.ID, []tables.Table{t}, false)
	if err != nil {
		return Snapshot{}, err
	}
	if len(es) == 0 {
		return Snapshot{Table: t}, nil
	}
	return es[0].Snapshot, nil
}

func (s *Service) entries(ctx context.Context, base, table *uuid.UUID, ts []tables.Table, findings bool) ([]entry, error) {
	stats, err := readStats(ctx, s.o.Pool, base, table)
	if err != nil {
		return nil, err
	}
	cols, err := readColumns(ctx, s.o.Pool, base, table)
	if err != nil {
		return nil, err
	}
	var ids []uuid.UUID
	if base != nil || table != nil {
		ids = make([]uuid.UUID, 0, len(ts))
		for _, t := range ts {
			ids = append(ids, t.ID)
		}
	}
	now := s.o.Now()
	hist, err := readHistory(ctx, s.o.Pool, ids, now)
	if err != nil {
		return nil, err
	}
	large := s.largeRows(ctx)
	var room int64
	var roomKnown bool
	if s.o.DiskRoom != nil {
		room, roomKnown = s.o.DiskRoom(ctx)
	}
	out := make([]entry, 0, len(ts))
	for _, t := range ts {
		st := stats[t.ID]
		h := hist[t.ID]
		f := Facts{
			Large: large, LastVacuum: st.LastVacuum, LastAutovacuum: st.LastAutovacuum, LastAnalyze: st.LastAnalyze,
			ModSinceAnalyze: st.ModSinceAnalyze, DeadRows: st.Dead, Now: now, Partitions: st.Partitions,
			DiskRoom: room, DiskRoomKnown: roomKnown, TotalBytes: st.Total(),
		}
		snap := Snapshot{
			Table: t, Rows: st.Rows, Bytes: st.Bytes, IndexBytes: st.IndexBytes, ToastBytes: st.ToastBytes,
			DeadRatio: st.DeadRatio(), Columns: cols[t.ID], Class: s.classFor(t.ID, st.Rows, large),
		}
		if h.First.ok() {
			f.FirstSample = h.First.SampledAt
			snap.Inserts = max(st.Inserts-h.First.Inserts, 0)
			snap.Updates = max(st.Updates-h.First.Updates, 0)
			snap.Deletes = max(st.Deletes-h.First.Deletes, 0)
		}
		if w := h.Window; w.ok() {
			days := now.Sub(w.SampledAt).Hours() / 24
			if days >= minGrowthDays {
				f.HasHistory = true
				f.DaysOfHistory = days
				snap.GrowthPerDay = roundDiv(float64(st.Rows-w.Rows), days)
				f.BytesPerDay = roundDiv(float64(st.Total()-w.Total), days)
			}
		}
		out = append(out, entry{Snapshot: snap, stat: st, facts: f})
	}
	if !findings {
		return out, nil
	}
	fctx := ctx
	if d, ok := ctx.Value(findBudgetKey{}).(time.Duration); ok {
		var cancel context.CancelFunc
		fctx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}
	for i := range out {
		out[i].findings = s.find(fctx, &out[i])
		out[i].partial = fctx.Err() != nil
	}
	return out, nil
}

type findBudgetKey struct{}

// withFindBudget bounds the time the registered sources of one request may
// take in all.
func withFindBudget(ctx context.Context, d time.Duration) context.Context {
	return context.WithValue(ctx, findBudgetKey{}, d)
}

// minGrowthDays is the shortest span between two samples that growth is
// computed over: a day's growth from a few hours would be noise.
const minGrowthDays = 0.5

func roundDiv(n, d float64) int64 {
	if d <= 0 {
		return 0
	}
	v := n / d
	if v >= 0 {
		return int64(v + 0.5)
	}
	return -int64(-v + 0.5)
}

// find runs the built-in and the registered sources on one table. A source
// that panics loses its findings for the table, nothing more.
func (s *Service) find(ctx context.Context, e *entry) []Finding {
	var out []Finding
	add := func(source string, fs []Finding) {
		for _, f := range fs {
			if f.Kind == "" {
				continue
			}
			f.BaseID, f.TableID = e.Table.BaseID, e.Table.ID
			if f.Evidence == nil {
				f.Evidence = map[string]any{}
			}
			out = append(out, f)
		}
	}
	for _, b := range s.builtins {
		add(b.Kind(), s.guarded(b.Kind(), func() []Finding { return b.Check(e.Snapshot, e.facts) }))
	}
	for _, src := range Sources() {
		if ctx.Err() != nil {
			// The budget of the request is spent: the rest of the sources
			// answer the next request, from what this one cached.
			break
		}
		add(src.Kind(), s.guarded(src.Kind(), func() []Finding { return src.Findings(ctx, e.Snapshot) }))
	}
	slices.SortStableFunc(out, func(a, b Finding) int {
		if a.Severity != b.Severity {
			return int(b.Severity) - int(a.Severity)
		}
		switch {
		case a.Kind < b.Kind:
			return -1
		case a.Kind > b.Kind:
			return 1
		}
		return 0
	})
	return out
}

func (s *Service) guarded(kind string, fn func() []Finding) (out []Finding) {
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("table health: a source panicked", "source", kind, "panic", r)
			out = nil
		}
	}()
	return fn()
}

// tableIDs lists the live tables of a base (or of every base), in display
// order.
func (s *Service) tableIDs(ctx context.Context, base *uuid.UUID) ([]uuid.UUID, error) {
	rows, err := s.o.Pool.Query(ctx, `
		SELECT t.id FROM deskdb.tables t JOIN deskdb.bases b ON b.id = t.base_id
		WHERE t.deleted_at IS NULL AND b.deleted_at IS NULL AND ($1::uuid IS NULL OR t.base_id = $1)
		ORDER BY b.created_at, t.base_id, t.ordinal, t.created_at, t.id`, base)
	if err != nil {
		return nil, fmt.Errorf("tablehealth: list tables: %w", err)
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// loadAll loads the tables as the system, skipping one that vanished
// meanwhile.
func (s *Service) loadAll(ctx context.Context, ids []uuid.UUID) ([]tables.Table, error) {
	out := make([]tables.Table, 0, len(ids))
	for _, id := range ids {
		t, err := s.o.Tables.Load(ctx, id)
		if err != nil {
			if kernel.AsNotFound(err) {
				continue
			}
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// snapshotsOf builds the entries of a base's tables (base set) or of every
// table of the instance (base nil).
func (s *Service) snapshotsOf(ctx context.Context, base *uuid.UUID) ([]entry, error) {
	ids, err := s.tableIDs(ctx, base)
	if err != nil {
		return nil, err
	}
	ts, err := s.loadAll(ctx, ids)
	if err != nil {
		return nil, err
	}
	return s.build(ctx, base, nil, ts)
}

// Snapshot returns the snapshot of one table, loaded as the system: what a
// source gets. Other items use it to show their own evidence.
func (s *Service) Snapshot(ctx context.Context, tableID uuid.UUID) (Snapshot, error) {
	t, err := s.o.Tables.Load(ctx, tableID)
	if err != nil {
		return Snapshot{}, err
	}
	es, err := s.entries(ctx, nil, &tableID, []tables.Table{t}, false)
	if err != nil {
		return Snapshot{}, err
	}
	if len(es) == 0 {
		return Snapshot{}, kernel.NotFound("table")
	}
	return es[0].Snapshot, nil
}
