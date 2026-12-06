package partition

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/jobs"
)

// MaintainKind is the job kind of the daily partition maintenance, and
// MaintainSchedule the name of its schedule (04:17 UTC, after the history
// retention at 03:43). It analyses the record history, which only its owner
// may do, so it runs in the maintenance process (internal/app/maintain.go).
// Nothing depends on it running: a write that finds no partition for its
// moment makes one itself.
const (
	MaintainKind     = "partition.maintain"
	MaintainSchedule = "partition-maintenance"
	maintainSpec     = "17 4 * * *"
)

// SpecSource lists partitioned tables the daily job keeps partitions ready
// for (time-series tables register theirs).
type SpecSource func(ctx context.Context) ([]Spec, error)

// Watch adds partitioned tables to the daily premake. Call it while the app
// is built.
func (e *Engine) Watch(src SpecSource) {
	e.specsMu.Lock()
	defer e.specsMu.Unlock()
	e.specs = append(e.specs, src)
}

func (e *Engine) watched(ctx context.Context) ([]Spec, error) {
	e.specsMu.Lock()
	srcs := append([]SpecSource(nil), e.specs...)
	e.specsMu.Unlock()
	out := []Spec{History}
	for _, src := range srcs {
		more, err := src(ctx)
		if err != nil {
			return out, err
		}
		out = append(out, more...)
	}
	return out, nil
}

// Report is what one run of the daily maintenance did.
type Report struct {
	Created  map[string]int // partitions made per parent ("schema.table")
	Analyzed []string
	Budget   Budget
}

// ahead returns the moment premake partitions of width lie ahead of now.
func ahead(now time.Time, width string, n int) time.Time {
	switch width {
	case WidthDay:
		return now.AddDate(0, 0, n+1)
	case WidthWeek:
		return now.AddDate(0, 0, 7*(n+1))
	case WidthYear:
		return now.AddDate(n+1, 0, 0)
	}
	return now.AddDate(0, n+1, 0)
}

// Maintain is the daily work: partitions ready ahead of now for every
// watched table, every partitioned parent analysed, and the lock budget read
// (and logged when it runs short).
func (e *Engine) Maintain(ctx context.Context, log *slog.Logger) (Report, error) {
	r := Report{Created: map[string]int{}}
	var errs []error
	list, err := e.watched(ctx)
	if err != nil {
		errs = append(errs, err)
	}
	now := time.Now().UTC()
	for _, s := range list {
		width := s.width()
		if s.isHistory() && e.settings != nil {
			if w, err := e.settings.String(ctx, KeyHistoryWidth); err == nil && w != "" {
				width = w
			}
		}
		before, err := e.List(ctx, s)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if err := e.Ensure(ctx, s, now, ahead(now, width, s.premake())); err != nil {
			errs = append(errs, err)
			continue
		}
		after, err := e.List(ctx, s)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if n := len(after) - len(before); n > 0 {
			r.Created[s.Schema+"."+s.Table] = n
		}
	}

	// Every partitioned parent, also those nobody watches.
	rows, err := e.pool.Query(ctx, `
		SELECT n.nspname, c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind = 'p' AND NOT c.relispartition AND (n.nspname = 'deskdb' OR n.nspname LIKE 'b\_%')
		ORDER BY 1, 2`)
	if err != nil {
		errs = append(errs, fmt.Errorf("partition: list parents: %w", err))
	} else {
		parents, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) ([2]string, error) {
			var p [2]string
			return p, row.Scan(&p[0], &p[1])
		})
		if err != nil {
			errs = append(errs, err)
		}
		for _, p := range parents {
			name := pgx.Identifier{p[0], p[1]}.Sanitize()
			if _, err := e.pool.Exec(ctx, "ANALYZE "+name); err != nil {
				errs = append(errs, fmt.Errorf("partition: analyze %s: %w", name, err))
				continue
			}
			r.Analyzed = append(r.Analyzed, p[0]+"."+p[1])
		}
	}

	if r.Budget, err = LockBudget(ctx, e.pool); err != nil {
		errs = append(errs, err)
	} else if sev, ok := r.Budget.Severity(); ok && log != nil {
		log.Warn("a backup locks many tables and partitions; raise max_locks_per_transaction in postgresql.conf",
			"relations", r.Budget.Relations, "capacity", r.Budget.Capacity, "suggested", r.Budget.Suggested,
			"severity", sev.String())
	}
	return r, errors.Join(errs...)
}

// RegisterMaintenance adds the daily maintenance job to the queue. Call it
// while the app is built, before the queue starts.
func (e *Engine) RegisterMaintenance(q *jobs.Queue, log *slog.Logger) error {
	kind := jobs.Register(q, MaintainKind, jobs.KindOptions{MaxAttempts: 3, Timeout: time.Hour},
		func(ctx context.Context, _ jobs.Job[struct{}]) error {
			r, err := e.Maintain(ctx, log)
			for parent, n := range r.Created {
				log.Info("partitions made ahead", "table", parent, "partitions", n)
			}
			return err
		})
	return kind.Every(MaintainSchedule, maintainSpec, struct{}{})
}
