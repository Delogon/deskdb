package embeddings

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/advisor"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/tablehealth"
)

// Finding kinds of the health source.
const (
	FindingBehind = "embedding.behind"
	FindingPaused = "embedding.paused"
	FindingIndex  = "embedding.index"
)

// Source is the table health source of embedding fields. Its findings hold
// numbers, states and reasons, never a value.
type Source struct{ s *Service }

// Source returns the health source.
func (s *Service) Source() tablehealth.Source { return Source{s: s} }

// Kind is the area of the findings.
func (Source) Kind() string { return "embedding" }

// Findings looks at the embedding fields of one table: records waiting for a
// vector, a pause and its reason, and a large field searched exactly.
func (src Source) Findings(ctx context.Context, snap tablehealth.Snapshot) []tablehealth.Finding {
	s := src.s
	rows, err := collectRows(s.pool.Query(ctx, `SELECT `+rowColumns+` FROM deskdb.embedding_fields WHERE table_id = $1 ORDER BY field_id, generation`, snap.Table.ID))
	if err != nil || len(rows) == 0 {
		return nil
	}
	var out []tablehealth.Finding
	finding := func(kind string, sev tablehealth.Severity, r row, ev map[string]any) {
		out = append(out, tablehealth.Finding{
			Kind: kind, Severity: sev, BaseID: snap.Table.BaseID, TableID: snap.Table.ID,
			FieldIDs: []uuid.UUID{r.FieldID}, Evidence: ev,
		})
	}
	for _, r := range rows {
		waiting := max(r.Total-r.Done, 0)
		paused := r.State == StatePaused || r.State == StateFailed || (r.State == StateReplacing && r.PausedReason != "")
		switch {
		case paused:
			reason := r.PausedReason
			if r.State == StateFailed {
				reason = "failed"
			}
			finding(FindingPaused, tablehealth.Attention, r, map[string]any{
				"reason": reason, "waiting": waiting, "model": r.Model, "replacing": r.State == StateReplacing,
			})
		case active(r):
			reason := "backfill"
			switch {
			case r.State == StateReplacing:
				reason = "model change"
			case r.Stale:
				reason = "changed records"
			}
			finding(FindingBehind, tablehealth.Info, r, map[string]any{
				"waiting": waiting, "reason": reason, "done": r.Done, "total": r.Total,
			})
		}
		if r.State != StateReady && r.State != StatePaused {
			continue
		}
		var vectors float64
		if err := s.pool.QueryRow(ctx, `SELECT greatest(reltuples, 0) FROM pg_class WHERE oid = to_regclass($1)`,
			qualified(snap.Table.SchemaName, r.SideTable)).Scan(&vectors); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		exact := s.exactRows(ctx)
		if int64(vectors) <= exact {
			continue
		}
		indexed, err := s.hasIndex(ctx, s.pool, qualified(snap.Table.SchemaName, r.SideTable))
		if err != nil || indexed {
			continue
		}
		ev := map[string]any{"vectors": int64(vectors), "exactRows": exact, "index": "none"}
		if d, ok := s.LastLatency(r.FieldID); ok {
			ev["lastSearchMs"] = d.Milliseconds()
		}
		if r.IndexID != nil && s.advisor != nil {
			if x, err := s.advisor.Get(ctx, *r.IndexID); err == nil {
				ev["index"] = x.State
				if x.State == advisor.StateBuilding && x.Error != "" {
					ev["index"] = "waiting"
					ev["waitingFor"] = x.Error
				}
			}
		}
		finding(FindingIndex, tablehealth.Advice, r, ev)
	}
	return out
}

// Apply: the findings have no action; the field settings resume a paused field.
func (Source) Apply(context.Context, auth.Actor, tablehealth.Finding) error {
	return errors.New("embeddings: this finding has no action; resume a paused field in its settings")
}
