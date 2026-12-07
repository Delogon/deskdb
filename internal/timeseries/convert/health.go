package convert

import (
	"context"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
)

// Finding kinds of the source.
const (
	// KindCandidate proposes converting a table to a time series.
	KindCandidate = "table.timeseries_candidate"
	// KindConverting shows a conversion that runs.
	KindConverting = "table.converting"
)

// Thresholds of the proposal (the spec's numbers).
const (
	candidateInsertShare = 0.95
	candidateShapeShare  = 0.5
	candidateDays        = 90
	// minShapeUses: fewer recorded list queries say nothing.
	minShapeUses = 20
)

// Source returns the table health source of conversions: the proposal and
// the progress of a running conversion. It reads catalogue statistics and the
// advisor's recorded query shapes, never a value.
func (s *Service) Source() tablehealth.Source { return source{s} }

type source struct{ s *Service }

func (source) Kind() string { return "table" }

func (src source) Findings(ctx context.Context, snap tablehealth.Snapshot) []tablehealth.Finding {
	t := snap.Table
	if c, ok := src.s.Live(ctx, t.ID); ok {
		return []tablehealth.Finding{{Kind: KindConverting, Severity: tablehealth.Info, Evidence: map[string]any{
			"conversionId": c.ID, "direction": c.Direction, "phase": c.Phase,
			"copied": c.Copied, "total": c.Total, "percent": c.Percent, "cancelRequested": c.CancelRequested,
		}}}
	}
	if f, ok := src.s.candidate(ctx, snap); ok {
		return []tablehealth.Finding{f}
	}
	return nil
}

// candidate is the proposal: the table is large, or will be within 90 days
// at its growth; it has a date and time field that is never empty; at least
// 95 percent of its changes are inserts; and most of its recorded list
// queries filter or sort by that field. Never automatic.
func (s *Service) candidate(ctx context.Context, snap tablehealth.Snapshot) (tablehealth.Finding, bool) {
	t := snap.Table
	if t.Storage.Kind != tables.StorageStandard {
		return tablehealth.Finding{}, false
	}
	large := s.largeRows(ctx)
	projected := snap.Rows + snap.GrowthPerDay*candidateDays
	if snap.Class != tablehealth.Large && projected < large {
		return tablehealth.Finding{}, false
	}
	changes := snap.Inserts + snap.Updates + snap.Deletes
	if snap.Inserts <= 0 || float64(snap.Inserts) < candidateInsertShare*float64(changes) {
		return tablehealth.Finding{}, false
	}
	nulls := map[uuid.UUID]float64{}
	for _, c := range snap.Columns {
		nulls[c.FieldID] = c.NullFrac
	}
	var total int64
	if err := s.o.Pool.QueryRow(ctx, `SELECT coalesce(sum(uses), 0)::bigint FROM deskdb.query_shapes WHERE table_id = $1`, t.ID).Scan(&total); err != nil || total < minShapeUses {
		return tablehealth.Finding{}, false
	}
	var best tables.Field
	var bestUses int64
	for _, f := range t.Unrestricted().Fields {
		if f.Type != fieldtypes.DateTime {
			continue
		}
		if frac, ok := nulls[f.ID]; !ok || frac > 0 {
			continue
		}
		var uses int64
		if err := s.o.Pool.QueryRow(ctx, `SELECT coalesce(sum(uses), 0)::bigint FROM deskdb.query_shapes
			WHERE table_id = $1 AND (sorts @> $2::jsonb OR filters @> $2::jsonb)`,
			t.ID, `[{"field":"`+f.ID.String()+`"}]`).Scan(&uses); err != nil {
			continue
		}
		if uses > bestUses {
			best, bestUses = f, uses
		}
	}
	if bestUses == 0 || float64(bestUses) < candidateShapeShare*float64(total) {
		return tablehealth.Finding{}, false
	}
	ev := map[string]any{
		"rows": snap.Rows, "largeRows": large, "growthPerDay": snap.GrowthPerDay,
		"insertPercent": int(100 * float64(snap.Inserts) / float64(max(changes, 1))),
		"timeField":     best.Name, "queriesByTime": bestUses, "queries": total,
		"queryPercent": int(100 * float64(bestUses) / float64(total)),
	}
	if snap.Class != tablehealth.Large && snap.GrowthPerDay > 0 {
		ev["daysToLarge"] = (large - snap.Rows + snap.GrowthPerDay - 1) / snap.GrowthPerDay
	}
	// No action: the conversion starts only from its dialog, after the
	// pre-flight and the typed name.
	return tablehealth.Finding{
		Kind: KindCandidate, Severity: tablehealth.Advice, FieldIDs: []uuid.UUID{best.ID}, Evidence: ev,
	}, true
}

// Apply never converts: the findings carry no action, and the person reads
// the pre-flight and types the table's name in the dialog.
func (source) Apply(context.Context, auth.Actor, tablehealth.Finding) error {
	return kernel.Invalid("Open \"Convert to time series\" in the table's menu: it shows what changes and asks you to type the table's name.")
}
