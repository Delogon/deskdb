package tablehealth

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// This file is what the REST endpoints call. Every method checks what the
// caller may do through authz and the tables service, and narrows what it
// returns with tables.Access: a table the caller may not see is not listed,
// and a finding about a field they cannot see is left out. The numbers come
// from the catalogue and never include a value.

// baseWorkspace returns the workspace of a live base.
func (s *Service) baseWorkspace(ctx context.Context, baseID uuid.UUID) (uuid.UUID, error) {
	var ws uuid.UUID
	err := s.o.Pool.QueryRow(ctx, `SELECT workspace_id FROM deskdb.bases WHERE id = $1 AND deleted_at IS NULL`, baseID).Scan(&ws)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, kernel.NotFound("base")
	}
	return ws, err
}

// baseHealthBudget is the time the sources of one base health request share.
const baseHealthBudget = 5 * time.Second

// BaseHealth lists the health of the tables of a base the actor may see
// (capability group read).
func (s *Service) BaseHealth(ctx context.Context, actor auth.Actor, baseID uuid.UUID) (BaseHealth, error) {
	ws, err := s.baseWorkspace(ctx, baseID)
	if err != nil {
		return BaseHealth{}, err
	}
	m, err := s.o.Authz.RequireIn(ctx, actor.UserID, ws, baseID, authz.ActionRead)
	if err != nil {
		return BaseHealth{}, err
	}
	access, err := s.o.Tables.AccessForMember(ctx, s.o.Pool, baseID, m)
	if err != nil {
		return BaseHealth{}, err
	}
	// Only the tables the actor sees are loaded and checked, and the sources
	// that sample values get a time budget for the whole request: what they
	// do not reach is cached by the next one.
	all, err := s.tableIDs(ctx, &baseID)
	if err != nil {
		return BaseHealth{}, err
	}
	ids := make([]uuid.UUID, 0, len(all))
	for _, id := range all {
		if access.TableVisible(id) {
			ids = append(ids, id)
		}
	}
	ts, err := s.loadAll(ctx, ids)
	if err != nil {
		return BaseHealth{}, err
	}
	visible, err := s.build(withFindBudget(ctx, baseHealthBudget), &baseID, nil, ts)
	if err != nil {
		return BaseHealth{}, err
	}
	ids = ids[:0]
	for _, e := range visible {
		ids = append(ids, e.Table.ID)
	}
	dis, err := s.readDismissals(ctx, ids)
	if err != nil {
		return BaseHealth{}, err
	}
	heavy, err := s.openJobs(ctx, &baseID)
	if err != nil {
		return BaseHealth{}, err
	}
	for i := range visible {
		visible[i].findings = forRole(visible[i].findings, m)
	}
	out := BaseHealth{Tables: make([]TableHealth, 0, len(visible)), Jobs: []jobs.HeavyStatus{}, LargeRows: s.largeRows(ctx)}
	for _, e := range visible {
		out.Tables = append(out.Tables, view(e, access, dis[e.Table.ID], heavy))
	}
	for _, j := range heavy {
		if j.TableID == nil {
			out.Jobs = append(out.Jobs, j)
		}
	}
	return out, nil
}

func (s *Service) openJobs(ctx context.Context, base *uuid.UUID) ([]jobs.HeavyStatus, error) {
	if s.o.Heavy == nil {
		return nil, nil
	}
	return s.o.Heavy.Open(ctx, base)
}

// tableFor loads a table for the actor with the action, and checks that it is
// in the base of the path.
func (s *Service) tableFor(ctx context.Context, actor auth.Actor, baseID, tableID uuid.UUID, action authz.Action) (tables.Table, error) {
	t, err := s.o.Tables.Get(ctx, actor, tableID, action)
	if err != nil {
		return tables.Table{}, err
	}
	if t.BaseID != baseID {
		return tables.Table{}, kernel.NotFound("table")
	}
	return t, nil
}

// one builds the entry of one table.
func (s *Service) one(ctx context.Context, tableID uuid.UUID) (entry, error) {
	sys, err := s.o.Tables.Load(ctx, tableID)
	if err != nil {
		return entry{}, err
	}
	es, err := s.build(ctx, nil, &tableID, []tables.Table{sys})
	if err != nil {
		return entry{}, err
	}
	if len(es) == 0 {
		return entry{}, kernel.NotFound("table")
	}
	return es[0], nil
}

func (s *Service) viewOf(ctx context.Context, e entry, access *tables.Access) (TableHealth, error) {
	dis, err := s.readDismissals(ctx, []uuid.UUID{e.Table.ID})
	if err != nil {
		return TableHealth{}, err
	}
	var heavy []jobs.HeavyStatus
	if s.o.Heavy != nil {
		heavy, err = s.o.Heavy.Recent(ctx, e.Table.ID, 20)
		if err != nil {
			return TableHealth{}, err
		}
		open := heavy[:0]
		for _, j := range heavy {
			if j.State == jobs.HeavyQueued || j.State == jobs.HeavyRunning {
				open = append(open, j)
			}
		}
		heavy = open
	}
	return view(e, access, dis[e.Table.ID], heavy), nil
}

// forRole leaves out the findings that need a right the member's role does not
// have. Only the role counts: an API token that may only read still reads them.
func forRole(fs []Finding, m authz.Membership) []Finding {
	return slices.DeleteFunc(fs, func(f Finding) bool { return f.Needs != "" && !m.Can(f.Needs) })
}

// narrowToRole applies forRole with the actor's role in the table's base.
func (s *Service) narrowToRole(ctx context.Context, actor auth.Actor, e *entry) error {
	if !slices.ContainsFunc(e.findings, func(f Finding) bool { return f.Needs != "" }) {
		return nil
	}
	m, err := s.o.Authz.MembershipIn(ctx, actor.UserID, e.Table.WorkspaceID, e.Table.BaseID)
	if err != nil {
		return err
	}
	e.findings = forRole(e.findings, m)
	return nil
}

// TableHealth returns the health of one table (capability group read).
func (s *Service) TableHealth(ctx context.Context, actor auth.Actor, baseID, tableID uuid.UUID) (TableHealth, error) {
	t, err := s.tableFor(ctx, actor, baseID, tableID, authz.ActionRead)
	if err != nil {
		return TableHealth{}, err
	}
	e, err := s.one(ctx, tableID)
	if err != nil {
		return TableHealth{}, err
	}
	if err := s.narrowToRole(ctx, actor, &e); err != nil {
		return TableHealth{}, err
	}
	return s.viewOf(ctx, e, t.Access)
}

// findingOf finds the current finding of a kind about the given fields.
func findingOf(e entry, kind string, fieldIDs []uuid.UUID) (Finding, bool) {
	for _, f := range e.findings {
		if f.Kind == kind && sameFields(f.FieldIDs, fieldIDs) {
			return f, true
		}
	}
	return Finding{}, false
}

func actorID(actor auth.Actor) *uuid.UUID {
	if actor.UserID == uuid.Nil {
		return nil
	}
	id := actor.UserID
	return &id
}

// Apply carries out the action of a finding (capability group schema). The
// finding is found again from the table's current state: the caller names its
// kind and fields, never its content.
func (s *Service) Apply(ctx context.Context, actor auth.Actor, baseID, tableID uuid.UUID, kind string, fieldIDs []uuid.UUID) (TableHealth, error) {
	t, err := s.tableFor(ctx, actor, baseID, tableID, authz.ActionSchemaEdit)
	if err != nil {
		return TableHealth{}, err
	}
	e, err := s.one(ctx, tableID)
	if err != nil {
		return TableHealth{}, err
	}
	if err := s.narrowToRole(ctx, actor, &e); err != nil {
		return TableHealth{}, err
	}
	f, ok := findingOf(e, kind, fieldIDs)
	if !ok || !seeable(f, t.Access) {
		return TableHealth{}, kernel.NotFound("finding")
	}
	if f.Action == nil {
		return TableHealth{}, kernel.Invalid("This finding has nothing to apply.")
	}
	src := SourceFor(kind)
	if src == nil {
		return TableHealth{}, kernel.Invalid("This finding has nothing to apply.")
	}
	if err := src.Apply(ctx, actor, f); err != nil {
		return TableHealth{}, err
	}
	if err := audit.Add(ctx, s.o.Pool, audit.Entry{
		WorkspaceID: &t.WorkspaceID, ActorID: actorID(actor), Action: audit.TableHealthApplied,
		ObjectType: "table", ObjectID: tableID.String(),
		Details: map[string]any{"baseId": baseID, "kind": kind, "action": f.Action.Kind, "fieldIds": f.FieldIDs},
	}); err != nil {
		return TableHealth{}, err
	}
	after, err := s.one(ctx, tableID)
	if err != nil {
		return TableHealth{}, err
	}
	if err := s.narrowToRole(ctx, actor, &after); err != nil {
		return TableHealth{}, err
	}
	return s.viewOf(ctx, after, t.Access)
}

// Dismiss hides a finding kind of a table until its severity rises
// (capability group schema).
func (s *Service) Dismiss(ctx context.Context, actor auth.Actor, baseID, tableID uuid.UUID, kind string) (TableHealth, error) {
	t, err := s.tableFor(ctx, actor, baseID, tableID, authz.ActionSchemaEdit)
	if err != nil {
		return TableHealth{}, err
	}
	e, err := s.one(ctx, tableID)
	if err != nil {
		return TableHealth{}, err
	}
	if err := s.narrowToRole(ctx, actor, &e); err != nil {
		return TableHealth{}, err
	}
	var found *Finding
	for i, f := range e.findings {
		if f.Kind == kind && seeable(f, t.Access) {
			if found == nil || f.Severity > found.Severity {
				found = &e.findings[i]
			}
		}
	}
	if found == nil {
		return TableHealth{}, kernel.NotFound("finding")
	}
	err = pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.health_dismissals (table_id, kind, severity, dismissed_by, dismissed_at)
			VALUES ($1, $2, $3, $4, now())
			ON CONFLICT (table_id, kind) DO UPDATE
			   SET severity = EXCLUDED.severity, dismissed_by = EXCLUDED.dismissed_by, dismissed_at = EXCLUDED.dismissed_at`,
			tableID, kind, int16(found.Severity), actorID(actor)); err != nil {
			return fmt.Errorf("tablehealth: store dismissal: %w", err)
		}
		return audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &t.WorkspaceID, ActorID: actorID(actor), Action: audit.TableHealthDismissed,
			ObjectType: "table", ObjectID: tableID.String(),
			Details: map[string]any{"baseId": baseID, "kind": kind, "severity": found.Severity.String()},
		})
	})
	if err != nil {
		return TableHealth{}, err
	}
	return s.viewOf(ctx, e, t.Access)
}

// CancelJob asks a heavy job of the base to stop (the schema right on its
// table, or on the base for a job of no table).
func (s *Service) CancelJob(ctx context.Context, actor auth.Actor, baseID, jobID uuid.UUID) error {
	if s.o.Heavy == nil {
		return kernel.NotFound("job")
	}
	j, err := s.o.Heavy.Get(ctx, jobID)
	if errors.Is(err, pgx.ErrNoRows) {
		return kernel.NotFound("job")
	}
	if err != nil {
		return err
	}
	if j.BaseID == nil || *j.BaseID != baseID {
		return kernel.NotFound("job")
	}
	ws, err := s.baseWorkspace(ctx, baseID)
	if err != nil {
		return err
	}
	if j.TableID != nil {
		if _, err := s.tableFor(ctx, actor, baseID, *j.TableID, authz.ActionSchemaEdit); err != nil {
			return err
		}
	} else if _, err := s.o.Authz.RequireIn(ctx, actor.UserID, ws, baseID, authz.ActionSchemaEdit); err != nil {
		return err
	}
	if ok, err := s.o.Heavy.Cancel(ctx, jobID); err != nil {
		return err
	} else if !ok {
		return kernel.Conflict("The job has already ended.")
	}
	details := map[string]any{"jobId": jobID, "kind": j.Kind}
	if j.TableID != nil {
		details["tableId"] = *j.TableID
	}
	return audit.Add(ctx, s.o.Pool, audit.Entry{
		WorkspaceID: &ws, ActorID: actorID(actor), Action: audit.TableHealthJobCancel,
		ObjectType: "base", ObjectID: baseID.String(), Details: details,
	})
}
