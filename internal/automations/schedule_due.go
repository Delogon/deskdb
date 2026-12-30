package automations

// A schedule with a due field runs once for each record whose date in that
// field has passed and that meets the automation's conditions, such as a
// daily reminder for overdue tasks (docs/AUTOMATIONS.md).

import (
	"context"
	"fmt"
	"maps"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/workspaces"
)

// MaxDueRecords bounds the records one firing of a due schedule runs for,
// the latest dates first.
const MaxDueRecords = 500

func validateDue(ctx context.Context, env *Env, def *api.AutomationTrigger) error {
	if def.DueFieldID == nil {
		def.TableID = nil
		return nil
	}
	if def.TableID == nil {
		return kernel.Invalid("A schedule for due records needs a table.")
	}
	_, f, err := env.Field(ctx, *def.TableID, *def.DueFieldID)
	if err != nil {
		return err
	}
	if f.Type != fieldtypes.Date && f.Type != fieldtypes.DateTime {
		return kernel.Invalid("A schedule for due records needs a date field.")
	}
	return nil
}

// DueFilter is the filter of the records that are due: those that meet the
// conditions and whose date has passed.
func DueFilter(t tables.Table, dueFieldID uuid.UUID, conditions *api.Filter, now time.Time) (*api.Filter, error) {
	f, ok := t.Field(dueFieldID)
	if !ok {
		return nil, kernel.Invalid("The date field of the schedule no longer exists.")
	}
	value := now.Format(time.DateOnly)
	if f.Type == fieldtypes.DateTime {
		value = now.UTC().Format(time.RFC3339)
	}
	past := api.Filter{Operator: string(fieldtypes.OpLt), FieldID: &dueFieldID, Value: value}
	if conditions == nil {
		return &past, nil
	}
	return &api.Filter{Operator: "and", Args: []api.Filter{*conditions, past}}, nil
}

// dueRuns are the runs of one firing of a due schedule. When the records
// cannot be listed (the owner lost the right, the field is gone), one run
// without a record is returned: it fails and says why.
func (s *Service) dueRuns(ctx context.Context, id uuid.UUID, def api.AutomationTrigger, data map[string]any) ([]pending, error) {
	failed := []pending{{automationID: id, trigger: data}}
	a, err := load(ctx, s.pool, id, false)
	if err != nil {
		return nil, err
	}
	if a.OwnerID == nil || def.TableID == nil || def.Schedule == nil {
		return failed, nil
	}
	owner := auth.Actor{UserID: *a.OwnerID}
	zone := def.Schedule.TimeZone
	if zone == "" {
		zone = workspaces.DefaultTimeZone
	}
	loc, err := workspaces.Location(zone)
	if err != nil {
		return failed, nil
	}
	t, err := s.tables.Get(ctx, owner, *def.TableID, authz.ActionRead)
	if err != nil {
		return failed, nil
	}
	filter, err := DueFilter(t, *def.DueFieldID, a.Conditions, time.Now().In(loc))
	if err != nil {
		return failed, nil
	}
	var ids []uuid.UUID
	q := records.Query{
		Filter: filter, FieldIDs: []uuid.UUID{*def.DueFieldID}, Limit: 200,
		Sorts: []api.Sort{{FieldID: *def.DueFieldID, Direction: api.Descending}},
	}
	for len(ids) < MaxDueRecords {
		page, err := s.records.Query(ctx, owner, t.ID, q)
		if err != nil {
			s.log.Warn("automations: due records", "automation", id, "err", err)
			return failed, nil
		}
		for _, r := range page.Records {
			ids = append(ids, r.ID)
		}
		if page.NextCursor == "" || len(page.Records) == 0 {
			break
		}
		q.Cursor = page.NextCursor
	}
	ids = ids[:min(len(ids), MaxDueRecords)]
	if len(ids) == 0 {
		return nil, nil
	}
	creators, err := s.creators(ctx, t, ids)
	if err != nil {
		return nil, err
	}
	out := make([]pending, len(ids))
	for i, rec := range ids {
		d := maps.Clone(data)
		d["tableId"] = t.ID.String()
		d["record"] = map[string]any{"id": rec.String()}
		if c, ok := creators[rec]; ok {
			d["creator"] = map[string]any{"id": c.String()}
		}
		out[i] = pending{automationID: id, trigger: d}
	}
	return out, nil
}

// creators are who created the records, where the creator is known.
func (s *Service) creators(ctx context.Context, t tables.Table, ids []uuid.UUID) (map[uuid.UUID]uuid.UUID, error) {
	b := sqlbuilder.New()
	b.SQL("SELECT ").Ident(tables.ColID).SQL(", ").Ident(tables.ColCreatedBy).SQL(" FROM ").QualIdent(t.SchemaName, t.PhysicalName).
		SQL(" WHERE ").Ident(tables.ColID).SQL(" = ANY(").Param(ids).SQL(") AND ").Ident(tables.ColCreatedBy).SQL(" IS NOT NULL")
	sql, args := b.Build()
	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("automations: read creators: %w", err)
	}
	out := map[uuid.UUID]uuid.UUID{}
	var id, by uuid.UUID
	if _, err := pgx.ForEachRow(rows, []any{&id, &by}, func() error { out[id] = by; return nil }); err != nil {
		return nil, fmt.Errorf("automations: read creators: %w", err)
	}
	return out, nil
}
