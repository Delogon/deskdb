package tablehealth

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/jobs"
)

// The daily sample: one row per table and day in deskdb.table_stats, from one
// catalogue query for every table of every base (not one per table). The
// samples give growth per day and the share of updates over inserts; they are
// kept for 400 days.

// SampleKind is the queue job that takes the daily sample.
const SampleKind = "tablehealth.sample"

// SampleKeepDays is how long samples are kept.
const SampleKeepDays = 400

type sampleArgs struct{}

type jobContext struct{}

// InJob reports that the findings are asked for by the daily sample job: a
// source may then do work it would not do inside a request (M8-P17).
func InJob(ctx context.Context) bool {
	in, _ := ctx.Value(jobContext{}).(bool)
	return in
}

func (s *Service) registerSampleJob(q *jobs.Queue) error {
	s.sampleJob = jobs.Register(q, SampleKind, jobs.KindOptions{
		MaxAttempts: 3, Timeout: 15 * time.Minute, Priority: -10, MaxConcurrent: 1,
	}, func(ctx context.Context, _ jobs.Job[sampleArgs]) error {
		_, err := s.RunSample(ctx)
		return err
	})
	return s.sampleJob.Every("tablehealth-sample-daily", "10 3 * * *", sampleArgs{})
}

type findingBrief struct {
	Kind     string `json:"kind"`
	Severity int    `json:"severity"`
}

// RunSample takes today's sample of every table and removes samples older
// than SampleKeepDays. It returns how many tables were sampled. Running it
// again the same day replaces that day's rows.
func (s *Service) RunSample(ctx context.Context) (int, error) {
	es, err := s.snapshotsOf(context.WithValue(ctx, jobContext{}, true), nil)
	if err != nil {
		return 0, err
	}
	now := s.o.Now().UTC()
	n := len(es)
	var (
		ids                             = make([]uuid.UUID, 0, n)
		rows, dead, bytes, index, toast = make([]int64, 0, n), make([]int64, 0, n), make([]int64, 0, n), make([]int64, 0, n), make([]int64, 0, n)
		ins, upd, del                   = make([]int64, 0, n), make([]int64, 0, n), make([]int64, 0, n)
		briefs                          = make([]string, 0, n)
	)
	for _, e := range es {
		ids = append(ids, e.Table.ID)
		rows = append(rows, e.stat.Rows)
		dead = append(dead, e.stat.Dead)
		bytes = append(bytes, e.stat.Bytes)
		index = append(index, e.stat.IndexBytes)
		toast = append(toast, e.stat.ToastBytes)
		ins = append(ins, e.stat.Inserts)
		upd = append(upd, e.stat.Updates)
		del = append(del, e.stat.Deletes)
		list := make([]findingBrief, 0, len(e.findings))
		for _, f := range e.findings {
			list = append(list, findingBrief{Kind: f.Kind, Severity: int(f.Severity)})
		}
		b, _ := json.Marshal(list)
		briefs = append(briefs, string(b))
	}
	if n > 0 {
		_, err = s.o.Pool.Exec(ctx, `
			INSERT INTO deskdb.table_stats
			       (table_id, day, sampled_at, rows, dead_rows, bytes, index_bytes, toast_bytes, inserts, updates, deletes, findings)
			SELECT id, $1::date, $2, r, d, b, i, t, ins, upd, del, f::jsonb
			FROM unnest($3::uuid[], $4::bigint[], $5::bigint[], $6::bigint[], $7::bigint[], $8::bigint[],
			            $9::bigint[], $10::bigint[], $11::bigint[], $12::text[])
			     AS u(id, r, d, b, i, t, ins, upd, del, f)
			ON CONFLICT (table_id, day) DO UPDATE SET
			       sampled_at = EXCLUDED.sampled_at, rows = EXCLUDED.rows, dead_rows = EXCLUDED.dead_rows,
			       bytes = EXCLUDED.bytes, index_bytes = EXCLUDED.index_bytes, toast_bytes = EXCLUDED.toast_bytes,
			       inserts = EXCLUDED.inserts, updates = EXCLUDED.updates, deletes = EXCLUDED.deletes,
			       findings = EXCLUDED.findings`,
			now.Format("2006-01-02"), now, ids, rows, dead, bytes, index, toast, ins, upd, del, briefs)
		if err != nil {
			return 0, fmt.Errorf("tablehealth: store samples: %w", err)
		}
	}
	if _, err := s.o.Pool.Exec(ctx,
		`DELETE FROM deskdb.table_stats WHERE day < $1::date`,
		now.AddDate(0, 0, -SampleKeepDays).Format("2006-01-02")); err != nil {
		return n, fmt.Errorf("tablehealth: prune samples: %w", err)
	}
	return n, nil
}
