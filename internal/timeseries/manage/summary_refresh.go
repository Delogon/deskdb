package manage

// M7-D14: the summary.refresh heavy job. Dirty ranges of a summary
// (deskdb.summary_dirty) are computed again bucket by bucket in chunks, each
// chunk in its own transaction that also trims the dirty range, so a crash
// leaves what was not computed on the list. The first fill is the same job
// over everything.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/timeseries"
)

// Job kinds of the summary module.
const (
	KindSummaryRefresh = "summaries.refresh"
	KindSummarySweep   = "summaries.sweep"
)

type refreshArgs struct {
	SummaryID uuid.UUID `json:"summaryId"`
}

// chunkBuckets is how many buckets one transaction computes.
var chunkBuckets = map[string]int{"minute": 360, "hour": 168, "day": 90, "week": 52, "month": 24}

// RegisterJobs adds the refresh job and the sweep that queues a refresh for
// every summary with work left (after a crash, or a failed attempt). Call it
// while the app is built, before the queue starts.
func (s *Summaries) RegisterJobs(q *jobs.Queue) error {
	s.o.Queue = q
	s.refresh = jobs.Register(q, KindSummaryRefresh, jobs.KindOptions{MaxAttempts: 5, Timeout: 6 * time.Hour, MaxConcurrent: 1},
		func(ctx context.Context, j jobs.Job[refreshArgs]) error { return s.Refresh(ctx, j.Args.SummaryID) })
	s.sweep = jobs.Register(q, KindSummarySweep, jobs.KindOptions{MaxAttempts: 1},
		func(ctx context.Context, _ jobs.Job[struct{}]) error { return s.Sweep(ctx) })
	return s.sweep.Every("summaries-sweep", "*/5 * * * *", struct{}{})
}

// Sweep queues a refresh for each summary that has dirty ranges.
func (s *Summaries) Sweep(ctx context.Context) error {
	rows, err := s.o.Pool.Query(ctx, `
		SELECT DISTINCT d.summary_id FROM deskdb.summary_dirty d JOIN deskdb.tables t ON t.id = d.summary_id
		WHERE t.deleted_at IS NULL`)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.enqueueRefresh(ctx, s.o.Pool, id); err != nil {
			return err
		}
	}
	return nil
}

// enqueueRefresh queues a refresh unless one waits already.
func (s *Summaries) enqueueRefresh(ctx context.Context, db dbq, id uuid.UUID) error {
	var waiting bool
	err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.jobs WHERE kind = $1 AND state IN ('queued', 'failed') AND payload->>'summaryId' = $2)`,
		KindSummaryRefresh, id.String()).Scan(&waiting)
	if err != nil || waiting {
		return err
	}
	_, err = s.refresh.Enqueue(ctx, db, refreshArgs{SummaryID: id})
	return err
}

// Refresh computes what is dirty, in the heavy lane.
func (s *Summaries) Refresh(ctx context.Context, summaryID uuid.UUID) error {
	sm, err := s.Get(ctx, summaryID)
	if err != nil {
		return nil // the summary is gone
	}
	st, err := s.o.Tables.Load(ctx, summaryID)
	if err != nil {
		return nil // in the trash
	}
	run := func(ctx context.Context, p jobs.Progress) error { return s.run(ctx, sm.TableID, p) }
	if s.o.Heavy == nil {
		return s.fail(ctx, summaryID, run(ctx, nil))
	}
	base, id := st.BaseID, summaryID
	return s.fail(ctx, summaryID, s.o.Heavy.Heavy(ctx, jobs.HeavyJob{
		Kind: jobs.HeavySummaryRefresh, BaseID: &base, TableID: &id, Need: 64 << 20, Run: run,
	}))
}

// fail stores the error of a refresh, so that the table shows it.
func (s *Summaries) fail(ctx context.Context, id uuid.UUID, err error) error {
	if err == nil || errors.Is(err, jobs.ErrCancelled) || errors.Is(err, jobs.ErrDiskGuard) || errors.Is(err, context.Canceled) {
		return err
	}
	// The table shows the reason of a refusal; anything else (a database
	// error says too much) only in the log.
	text := "The refresh failed with an unexpected error; the server log has the details."
	var inv *kernel.InvalidError
	var con *kernel.ConflictError
	switch {
	case errors.As(err, &inv):
		text = inv.Reason
	case errors.As(err, &con):
		text = con.Reason
	default:
		if s.o.Log != nil {
			s.o.Log.Error("summary: the refresh failed", "summary", id, "err", err)
		}
	}
	_, _ = s.o.Pool.Exec(context.WithoutCancel(ctx), `UPDATE deskdb.summaries SET state = 'failed', error = $2 WHERE table_id = $1`, id, text)
	return err
}

// plan is what a refresh needs to know about the two tables.
type plan struct {
	sm       Summary
	src, dst tables.Table
	colTypes map[string]string // physical column of the summary -> type
}

func (s *Summaries) load(ctx context.Context, id uuid.UUID) (plan, error) {
	var pl plan
	var err error
	if pl.sm, err = s.Get(ctx, id); err != nil {
		return pl, err
	}
	if pl.src, err = s.o.Tables.Load(ctx, pl.sm.SourceID); err != nil {
		return pl, err
	}
	if pl.dst, err = s.o.Tables.Load(ctx, id); err != nil {
		return pl, err
	}
	pl.src, pl.dst = pl.src.Unrestricted(), pl.dst.Unrestricted()
	rows, err := s.o.Pool.Query(ctx, `
		SELECT a.attname, format_type(a.atttypid, a.atttypmod) FROM pg_attribute a
		WHERE a.attrelid = $1::regclass AND a.attnum > 0 AND NOT a.attisdropped`,
		pgx.Identifier{pl.dst.SchemaName, pl.dst.PhysicalName}.Sanitize())
	if err != nil {
		return pl, err
	}
	pl.colTypes = map[string]string{}
	for rows.Next() {
		var n, t string
		if err := rows.Scan(&n, &t); err != nil {
			return pl, err
		}
		pl.colTypes[n] = t
	}
	return pl, rows.Err()
}

func (s *Summaries) run(ctx context.Context, id uuid.UUID, p jobs.Progress) error {
	var done int64
	for {
		pl, err := s.load(ctx, id)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) || strings.Contains(err.Error(), "not found") {
				return nil
			}
			return err
		}
		var rowID int64
		var from, to time.Time
		err = s.o.Pool.QueryRow(ctx, `SELECT id, from_ts, to_ts FROM deskdb.summary_dirty WHERE summary_id = $1 ORDER BY from_ts, id LIMIT 1`, id).
			Scan(&rowID, &from, &to)
		if errors.Is(err, pgx.ErrNoRows) {
			_, err = s.o.Pool.Exec(ctx, `UPDATE deskdb.summaries SET state = 'current', error = NULL, current_up_to = $2, refreshed_at = now() WHERE table_id = $1`, id, s.now().UTC())
			return err
		}
		if err != nil {
			return err
		}
		if err := s.runRange(ctx, pl, rowID, from, to, p, &done); err != nil {
			return err
		}
	}
}

// runRange computes one dirty range. The other ranges on the list that lie
// inside it are dropped first: what they stand for is computed now (a range
// added from here on stays).
func (s *Summaries) runRange(ctx context.Context, pl plan, rowID int64, from, to time.Time, p jobs.Progress, done *int64) error {
	if _, err := s.o.Pool.Exec(ctx, `DELETE FROM deskdb.summary_dirty WHERE summary_id = $1 AND id <> $2 AND from_ts >= $3 AND to_ts <= $4`,
		pl.sm.TableID, rowID, from, to); err != nil {
		return err
	}
	bucket := pl.sm.Bucket
	lo, hi := from, to
	if pl.sm.FrozenBefore != nil && lo.Before(*pl.sm.FrozenBefore) {
		lo = *pl.sm.FrozenBefore
	}
	// Clip an open range to where the source has data.
	first, last, any, err := s.dataBounds(ctx, pl)
	if err != nil {
		return err
	}
	finish := func() error {
		_, err := s.o.Pool.Exec(ctx, `DELETE FROM deskdb.summary_dirty WHERE id = $1`, rowID)
		return err
	}
	if !any {
		// No raw data: whatever the summary holds in the range is stale,
		// except what retention froze.
		if err := s.deleteRange(ctx, pl, lo, hi, nil); err != nil {
			return err
		}
		return finish()
	}
	if c := floorBucket(bucket, first); lo.Before(c) {
		// Buckets before the first reading hold nothing now.
		if err := s.deleteRange(ctx, pl, lo, minTime(hi, c), nil); err != nil {
			return err
		}
		lo = c
	}
	if c := addBuckets(bucket, floorBucket(bucket, last), 1); hi.After(c) {
		if err := s.deleteRange(ctx, pl, maxTime(lo, c), hi, nil); err != nil {
			return err
		}
		hi = c
	}
	if !lo.Before(hi) {
		return finish()
	}
	n := chunkBuckets[bucket]
	for a := lo; a.Before(hi); {
		b := minTime(addBuckets(bucket, a, n), hi)
		if p != nil {
			if err := p.Checkpoint(ctx); err != nil {
				return err
			}
			p.Set(*done, *done+1, "computing")
		}
		if err := s.chunk(ctx, pl, rowID, a, b, !b.Before(hi)); err != nil {
			return err
		}
		*done++
		a = b
	}
	return nil
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// dataBounds returns the time of the first and the last record of the source.
func (s *Summaries) dataBounds(ctx context.Context, pl plan) (first, last time.Time, ok bool, err error) {
	tf, _ := pl.src.TimeField()
	q := func(dir string) (time.Time, error) {
		var t time.Time
		err := s.o.Pool.QueryRow(ctx, fmt.Sprintf(`SELECT %s FROM %s ORDER BY id %s LIMIT 1`,
			pgx.Identifier{tf.PhysicalName}.Sanitize(), pgx.Identifier{pl.src.SchemaName, pl.src.PhysicalName}.Sanitize(), dir)).Scan(&t)
		return t, err
	}
	if first, err = q("ASC"); errors.Is(err, pgx.ErrNoRows) {
		return first, last, false, nil
	} else if err != nil {
		return
	}
	last, err = q("DESC")
	return first, last, err == nil, err
}

func (s *Summaries) deleteRange(ctx context.Context, pl plan, lo, hi time.Time, keep []string) error {
	if !lo.Before(hi) {
		return nil
	}
	tf, _ := pl.dst.Field(pl.sm.Def.TimeField)
	if keep == nil {
		keep = []string{}
	}
	_, err := s.o.Pool.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE %s >= $1 AND %s < $2 AND id <> ALL($3::uuid[])`,
		pgx.Identifier{pl.dst.SchemaName, pl.dst.PhysicalName}.Sanitize(),
		pgx.Identifier{tf.PhysicalName}.Sanitize(), pgx.Identifier{tf.PhysicalName}.Sanitize()), lo, hi, keep)
	return err
}

// column is one value column of the summary: its field and aggregate.
type column struct {
	field tables.Field // the summary's
	src   tables.Field
	agg   string
}

func (pl plan) columns() []column {
	var out []column
	for _, v := range pl.sm.Def.Values {
		sf, ok := pl.src.Field(v.Source)
		if !ok {
			continue
		}
		for _, a := range allAggregates {
			id, ok := v.Cols[a]
			if !ok {
				continue
			}
			if df, ok := pl.dst.Field(id); ok {
				out = append(out, column{field: df, src: sf, agg: a})
			}
		}
	}
	return out
}

func ident(s string) string { return pgx.Identifier{s}.Sanitize() }

// chunk computes the buckets in [a, b) and replaces what the summary holds
// there, in one transaction that also trims the dirty range.
func (s *Summaries) chunk(ctx context.Context, pl plan, rowID int64, a, b time.Time, last bool) error {
	tf, _ := pl.src.TimeField()
	tcol := "t." + ident(tf.PhysicalName)
	var sel, grp []string
	sel = append(sel, fmt.Sprintf("date_trunc('%s', %s, 'UTC')", pl.sm.Bucket, tcol))
	grp = append(grp, "1")
	var seriesCols []tables.Field
	for i, c := range pl.sm.Def.Series {
		sf, ok := pl.src.Field(c.Source)
		if !ok {
			return fmt.Errorf("summary: series field %s of the source is gone", c.Source)
		}
		seriesCols = append(seriesCols, sf)
		sel = append(sel, "t."+ident(sf.PhysicalName)+"::text")
		grp = append(grp, fmt.Sprint(i+2))
	}
	sel = append(sel, "count(*)::text")
	cols := pl.columns()
	for _, c := range cols {
		v := "t." + ident(c.src.PhysicalName)
		order := tcol + ", t.id"
		switch c.agg {
		case AggMin:
			sel = append(sel, "min("+v+")::text")
		case AggMax:
			sel = append(sel, "max("+v+")::text")
		case AggSum:
			sel = append(sel, "sum("+v+")::text")
		case AggCount:
			sel = append(sel, "count("+v+")::text")
		case AggAvg:
			sel = append(sel, "(sum("+v+"::numeric) / nullif(count("+v+"), 0))::text")
		case AggFirst:
			sel = append(sel, "(array_agg("+v+" ORDER BY "+order+") FILTER (WHERE "+v+" IS NOT NULL))[1]::text")
		case AggLast:
			sel = append(sel, "(array_agg("+v+" ORDER BY "+tcol+" DESC, t.id DESC) FILTER (WHERE "+v+" IS NOT NULL))[1]::text")
		}
	}
	query := fmt.Sprintf(`SELECT %s FROM %s t WHERE t.id >= $1 AND t.id < $2 AND %s >= $3 AND %s < $4 GROUP BY %s`,
		strings.Join(sel, ", "), pgx.Identifier{pl.src.SchemaName, pl.src.PhysicalName}.Sanitize(), tcol, tcol, strings.Join(grp, ", "))

	return pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, timeseries.Floor(a).String(), timeseries.Floor(b).String(), a, b)
		if err != nil {
			return fmt.Errorf("summary: compute buckets: %w", err)
		}
		nText := len(sel) - 1
		var ids []string
		var times []time.Time
		texts := make([][]*string, nText)
		for rows.Next() {
			var at time.Time
			vals := make([]*string, nText)
			targets := []any{&at}
			for i := range vals {
				targets = append(targets, &vals[i])
			}
			if err := rows.Scan(targets...); err != nil {
				return err
			}
			series := make([]any, len(seriesCols))
			for i := range series {
				if vals[i] != nil {
					series[i] = *vals[i]
				}
			}
			ids = append(ids, timeseries.IDForSeries(at, series).String())
			times = append(times, at)
			for i := range vals {
				texts[i] = append(texts[i], vals[i])
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		dst := pgx.Identifier{pl.dst.SchemaName, pl.dst.PhysicalName}.Sanitize()
		dtf, _ := pl.dst.Field(pl.sm.Def.TimeField)
		if _, err := tx.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE %s >= $1 AND %s < $2 AND id <> ALL($3::uuid[])`,
			dst, ident(dtf.PhysicalName), ident(dtf.PhysicalName)), a, b, ids); err != nil {
			return fmt.Errorf("summary: remove stale buckets: %w", err)
		}
		if len(ids) > 0 {
			names := []string{"id", ident(dtf.PhysicalName)}
			selects := []string{"x.id::uuid", "x.t"}
			args := []any{ids, times}
			unn := []string{"$1::text[]", "$2::timestamptz[]"}
			aliases := []string{"id", "t"}
			add := func(f tables.Field, k int) {
				n := len(args) + 1
				args = append(args, texts[k])
				alias := fmt.Sprintf("c%d", n)
				unn = append(unn, fmt.Sprintf("$%d::text[]", n))
				aliases = append(aliases, alias)
				names = append(names, ident(f.PhysicalName))
				selects = append(selects, fmt.Sprintf("x.%s::%s", alias, pl.colTypes[f.PhysicalName]))
			}
			for i, c := range pl.sm.Def.Series {
				if f, ok := pl.dst.Field(c.Field); ok {
					add(f, i)
				}
			}
			if f, ok := pl.dst.Field(pl.sm.Def.Records); ok {
				add(f, len(seriesCols))
			}
			for i, c := range cols {
				add(c.field, len(seriesCols)+1+i)
			}
			var set []string
			for _, n := range names[1:] {
				set = append(set, n+" = EXCLUDED."+n)
			}
			stmt := fmt.Sprintf(`INSERT INTO %s (%s) SELECT %s FROM unnest(%s) AS x(%s) ON CONFLICT (id) DO UPDATE SET %s`,
				dst, strings.Join(names, ", "), strings.Join(selects, ", "), strings.Join(unn, ", "), strings.Join(aliases, ", "), strings.Join(set, ", "))
			if _, err := tx.Exec(ctx, stmt, args...); err != nil {
				return fmt.Errorf("summary: write buckets: %w", err)
			}
		}
		if last {
			_, err = tx.Exec(ctx, `DELETE FROM deskdb.summary_dirty WHERE id = $1`, rowID)
		} else {
			_, err = tx.Exec(ctx, `UPDATE deskdb.summary_dirty SET from_ts = $2 WHERE id = $1`, rowID, b)
		}
		return err
	})
}

// dbq is a pool or a transaction.
type dbq interface {
	jobs.DB
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}
