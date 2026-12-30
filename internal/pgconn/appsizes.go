package pgconn

// PC07: sizes of app databases over time, for the growth in the instance's
// table health. One sample per database and day, kept in a state entry of
// deskdb.instance_settings, written at most once a day per database.

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/settings"
)

const (
	sizesStateKey = "pgconn.state.appsizes"
	// sizeDays is how far back growth looks.
	sizeDays = 30
)

type sizeSample struct {
	Day   string `json:"day"` // 2006-01-02, UTC
	Bytes int64  `json:"bytes"`
}

type sizeHistory map[uuid.UUID][]sizeSample

// addSample keeps the first size of each day of the last sizeDays. It reports
// whether anything changed.
func addSample(have []sizeSample, now time.Time, bytes int64) ([]sizeSample, bool) {
	day := now.UTC().Format(time.DateOnly)
	if n := len(have); n > 0 && have[n-1].Day >= day {
		return have, false
	}
	from := now.UTC().AddDate(0, 0, -sizeDays).Format(time.DateOnly)
	kept := slices.DeleteFunc(slices.Clone(have), func(s sizeSample) bool { return s.Day < from })
	return append(kept, sizeSample{Day: day, Bytes: bytes}), true
}

// growthPerDay is the change per day since the oldest sample, 0 on the first
// day.
func growthPerDay(have []sizeSample, now time.Time, bytes int64) int64 {
	if len(have) == 0 {
		return 0
	}
	first, err := time.Parse(time.DateOnly, have[0].Day)
	if err != nil {
		return 0
	}
	days := int64(now.UTC().Truncate(24*time.Hour).Sub(first) / (24 * time.Hour))
	if days < 1 {
		return 0
	}
	return (bytes - have[0].Bytes) / days
}

// noteSizes adds today's samples and forgets databases that are gone.
func (a *AppDatabases) noteSizes(ctx context.Context) error {
	pool := a.s.Manager.pool
	hist := sizeHistory{}
	if _, err := settings.ReadState(ctx, pool, sizesStateKey, &hist); err != nil {
		return err
	}
	now := time.Now()
	next, changed := sizeHistory{}, false
	rows, err := pool.Query(ctx, `SELECT id, size_bytes FROM deskdb.app_databases WHERE state <> 'dropping' AND size_bytes IS NOT NULL`)
	if err != nil {
		return err
	}
	var id uuid.UUID
	var size int64
	if _, err := pgx.ForEachRow(rows, []any{&id, &size}, func() error {
		s, added := addSample(hist[id], now, size)
		next[id], changed = s, changed || added
		return nil
	}); err != nil {
		return err
	}
	if !changed && len(next) == len(hist) {
		return nil
	}
	return settings.WriteState(ctx, pool, sizesStateKey, next)
}

// AppSize is the size of one app database, never anything of its contents.
type AppSize struct {
	Name      string `json:"name"`
	Database  string `json:"database"`
	SizeBytes int64  `json:"sizeBytes" doc:"0 before the first measurement."`
	// SizeLimitBytes is 0 without a limit.
	SizeLimitBytes    int64      `json:"sizeLimitBytes"`
	BytesGrowthPerDay int64      `json:"bytesGrowthPerDay" doc:"Average over the last 30 days, 0 on the first day."`
	MeasuredAt        *time.Time `json:"measuredAt,omitempty"`
}

// AppSizes lists the app databases, the largest first.
func AppSizes(ctx context.Context, q db.Querier) ([]AppSize, error) {
	hist := sizeHistory{}
	if _, err := settings.ReadState(ctx, q, sizesStateKey, &hist); err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `
		SELECT id, slug, COALESCE(size_bytes, 0), COALESCE(size_limit_bytes, 0), measured_at
		FROM deskdb.app_databases WHERE state <> 'dropping' ORDER BY size_bytes DESC NULLS LAST, slug`)
	if err != nil {
		return nil, fmt.Errorf("pgconn: read the sizes: %w", err)
	}
	now := time.Now()
	out := []AppSize{}
	var id uuid.UUID
	var s AppSize
	if _, err := pgx.ForEachRow(rows, []any{&id, &s.Name, &s.SizeBytes, &s.SizeLimitBytes, &s.MeasuredAt}, func() error {
		s.Database = "app_" + s.Name
		s.BytesGrowthPerDay = 0
		if s.MeasuredAt != nil {
			s.BytesGrowthPerDay = growthPerDay(hist[id], now, s.SizeBytes)
		}
		out = append(out, s)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("pgconn: read the sizes: %w", err)
	}
	return out, nil
}
