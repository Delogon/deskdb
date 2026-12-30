package records

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/kernel"
	kpage "github.com/Delogon/deskdb/internal/kernel/page"
	"github.com/Delogon/deskdb/internal/tables"
)

// Bounds of the pages of changes and of a change's diffs.
const (
	defaultChangePage = 50
	maxChangePage     = 200
	defaultDiffPage   = 50
	maxDiffPage       = 200
)

// ChangeOptions select the changes Changes lists.
type ChangeOptions struct {
	// Mine lists the changes of the caller: those made with the caller's own
	// token, or by the caller.
	Mine   bool
	Limit  int
	Cursor string
}

// DiffOptions page through the per-record diffs of a change.
type DiffOptions struct {
	Limit  int
	Cursor string
}

// changeRow is a row of deskdb.changes with what a verdict needs.
type changeRow struct {
	api.Change
	workspaceID uuid.UUID
	actorID     *uuid.UUID
	// tableID is the table, or the nil id for a change to a page.
	tableID uuid.UUID
	// pageAccess and pageCreator say who sees the page of a change.
	pageAccess  string
	pageCreator *uuid.UUID
	pageRoles   []authz.Role
}

const changeColumns = `c.id, c.workspace_id, c.base_id, c.table_id, coalesce(t.name, ''), c.kind, c.source, c.record_count,
	c.created_at, c.actor_id, coalesce(u.name, ''), c.token_id, c.undo_of, c.undone_by, c.state, coalesce(c.error, ''),
	c.page_id, coalesce(p.name, ''), coalesce(p.access, ''), p.created_by,
	ARRAY(SELECT a.role FROM deskdb.page_access a WHERE a.page_id = p.id)`

const changeFrom = `
	FROM deskdb.changes c
	LEFT JOIN deskdb.tables t ON t.id = c.table_id
	LEFT JOIN deskdb.pages p ON p.id = c.page_id
	LEFT JOIN deskdb.users u ON u.id = c.actor_id`

func scanChange(r pgx.Row) (changeRow, error) {
	var c changeRow
	var actorName string
	err := r.Scan(&c.ID, &c.workspaceID, &c.BaseID, &c.TableID, &c.TableName, &c.Kind, &c.Source, &c.RecordCount,
		&c.CreatedAt, &c.actorID, &actorName, &c.TokenID, &c.UndoOf, &c.UndoneBy, &c.State, &c.Error,
		&c.PageID, &c.PageName, &c.pageAccess, &c.pageCreator, &c.pageRoles)
	if err != nil {
		return c, err
	}
	if c.TableID != nil {
		c.tableID = *c.TableID
	}
	c.CreatedAt = c.CreatedAt.UTC()
	if c.actorID != nil && actorName != "" {
		c.Actor = &api.RecordHistoryActor{ID: *c.actorID, Name: actorName}
	}
	return c, nil
}

// baseCaller is who asks about a base: their role in it and what rules narrow
// them there.
type baseCaller struct {
	m      authz.Membership
	access *tables.Access
}

// admin reports whether the caller owns or administers the workspace.
func (b baseCaller) admin() bool { return b.m.Role.AtLeast(authz.RoleAdmin) }

// callerIn checks that the actor may read the base and returns what narrows
// them there.
func (s *Service) callerIn(ctx context.Context, q db.Querier, actor auth.Actor, workspaceID, baseID uuid.UUID) (baseCaller, error) {
	m, err := authz.New(q).RequireIn(ctx, actor.UserID, workspaceID, baseID, authz.ActionRead)
	if err != nil {
		return baseCaller{}, err
	}
	a, err := s.tables.AccessForMember(ctx, q, baseID, m)
	if err != nil {
		return baseCaller{}, err
	}
	return baseCaller{m: m, access: a}, nil
}

// Changes lists the changes of a base, newest first, to everyone who may read
// the base.
func (s *Service) Changes(ctx context.Context, actor auth.Actor, baseID uuid.UUID, opts ChangeOptions) (api.ChangePage, error) {
	page := api.ChangePage{Changes: []api.Change{}}
	if opts.Limit < 0 || opts.Limit > maxChangePage {
		return page, kernel.Invalid(fmt.Sprintf("Ask for between 1 and %d changes at once.", maxChangePage))
	}
	limit := kpage.Limit(opts.Limit, defaultChangePage, maxChangePage)
	var cursorAt *time.Time
	var cursorID *uuid.UUID
	if opts.Cursor != "" {
		c, err := kpage.Decode[changeCursor](opts.Cursor)
		if err != nil {
			return page, err
		}
		at := c.At.UTC()
		cursorAt, cursorID = &at, &c.ID
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var workspaceID uuid.UUID
		err := tx.QueryRow(ctx, `SELECT workspace_id FROM deskdb.bases WHERE id = $1 AND deleted_at IS NULL`, baseID).Scan(&workspaceID)
		if err != nil {
			return kernel.NotFound("base")
		}
		caller, err := s.callerIn(ctx, tx, actor, workspaceID, baseID)
		if err != nil {
			return err
		}
		var mineToken, mineUser *uuid.UUID
		if opts.Mine {
			if actor.ViaToken() {
				mineToken = &actor.TokenID
			} else {
				mineUser = &actor.UserID
			}
		}
		rows, err := tx.Query(ctx, `SELECT `+changeColumns+changeFrom+`
			WHERE c.base_id = $1
			  AND ($2::uuid IS NULL OR c.token_id = $2)
			  AND ($3::uuid IS NULL OR c.actor_id = $3)
			  AND ($4::timestamptz IS NULL OR (c.created_at, c.id) < ($4, $5::uuid))
			ORDER BY c.created_at DESC, c.id DESC LIMIT $6`,
			baseID, mineToken, mineUser, cursorAt, cursorID, limit+1)
		if err != nil {
			return fmt.Errorf("records: list changes: %w", err)
		}
		changes, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (changeRow, error) { return scanChange(r) })
		if err != nil {
			return fmt.Errorf("records: list changes: %w", err)
		}
		if len(changes) > limit {
			changes = changes[:limit]
			last := changes[len(changes)-1]
			page.NextCursor = kpage.Encode(changeCursor{At: last.CreatedAt.UTC().Truncate(time.Microsecond), ID: last.ID})
		}
		for _, c := range changes {
			s.describe(ctx, actor, caller, &c)
			page.Changes = append(page.Changes, c.Change)
		}
		return nil
	})
	return page, err
}

// changeCursor continues the changes list after the change at (At, ID).
type changeCursor struct {
	At time.Time `json:"t"`
	ID uuid.UUID `json:"id"`
}

// describe fills in what the caller may do with the change: the table name
// when the caller may see the table, and whether and why not they may undo it.
func (s *Service) describe(ctx context.Context, actor auth.Actor, caller baseCaller, c *changeRow) {
	if !caller.access.TableVisible(c.tableID) {
		c.TableName = ""
	}
	if !c.pageVisible(actor, caller.m.Role) {
		c.PageName = ""
	}
	c.CanUndo, c.WhyNot = s.undoVerdict(ctx, actor, caller, c)
}

// undoVerdict says whether the caller may undo the change, and when not why
// not. It does not look at the history: Undo does, and says whether the change
// is too old.
func (s *Service) undoVerdict(ctx context.Context, actor auth.Actor, caller baseCaller, c *changeRow) (bool, string) {
	if c.PageID != nil {
		if why := pageUndoRefusal(ctx, actor, caller, c); why != "" {
			return false, why
		}
	} else if err := caller.m.Allow(ctx, authz.ActionRecordWrite); err != nil {
		return false, "Your role does not allow changing records."
	}
	switch {
	case c.State == "running":
		return false, "This undo is still running."
	case c.State == "failed":
		return false, "This undo did not finish."
	case c.UndoneBy != nil:
		return false, "This change was already undone. Undo the undo to apply it again."
	}
	if actor.ViaToken() {
		if c.TokenID == nil || *c.TokenID != actor.TokenID {
			return false, "A token may undo only the changes made with it."
		}
		return true, ""
	}
	if caller.admin() {
		return true, ""
	}
	if c.actorID == nil {
		return false, "Only an owner or an admin may undo what an automation or a form wrote."
	}
	if *c.actorID != actor.UserID || c.TokenID != nil {
		return false, "You may undo only your own changes. An owner or an admin may undo any change."
	}
	return true, ""
}

// loadChange reads a change and checks that the caller may read its base. A
// change of a base the caller cannot see is not found.
func (s *Service) loadChange(ctx context.Context, q db.Querier, actor auth.Actor, id uuid.UUID, lock bool) (changeRow, baseCaller, error) {
	sql := `SELECT ` + changeColumns + changeFrom + ` WHERE c.id = $1`
	if lock {
		sql += ` FOR UPDATE OF c`
	}
	c, err := scanChange(q.QueryRow(ctx, sql, id))
	if err != nil {
		return changeRow{}, baseCaller{}, kernel.NotFound("change")
	}
	var live bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.bases WHERE id = $1 AND deleted_at IS NULL)`, c.BaseID).Scan(&live); err != nil || !live {
		return changeRow{}, baseCaller{}, kernel.NotFound("change")
	}
	caller, err := s.callerIn(ctx, q, actor, c.workspaceID, c.BaseID)
	if err != nil {
		return changeRow{}, baseCaller{}, kernel.NotFound("change")
	}
	return c, caller, nil
}

// Change returns the summary of a change and a page of its per-record diffs,
// in the order they were written. Only fields the caller can see appear.
func (s *Service) Change(ctx context.Context, actor auth.Actor, changeID uuid.UUID, opts DiffOptions) (api.ChangeDetail, error) {
	detail := api.ChangeDetail{Diffs: []api.ChangeDiff{}}
	if opts.Limit < 0 || opts.Limit > maxDiffPage {
		return detail, kernel.Invalid(fmt.Sprintf("Ask for between 1 and %d diffs at once.", maxDiffPage))
	}
	limit := kpage.Limit(opts.Limit, defaultDiffPage, maxDiffPage)
	var after int64
	if opts.Cursor != "" {
		n, err := kpage.Decode[int64](opts.Cursor)
		if err != nil || n < 0 {
			return detail, kernel.Invalid("The cursor is not valid.")
		}
		after = n
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		c, caller, err := s.loadChange(ctx, tx, actor, changeID, false)
		if err != nil {
			return err
		}
		s.describe(ctx, actor, caller, &c)
		if c.CanUndo {
			if why, err := s.tooOld(ctx, tx, &c); err != nil {
				return err
			} else if why != "" {
				c.CanUndo, c.WhyNot = false, why
			}
		} else if c.WhyNot == "" {
			c.WhyNot = "This change cannot be undone."
		}
		detail.Change = c.Change

		rows, err := tx.Query(ctx, `
			SELECT id, table_id, record_id, action, changes FROM deskdb.record_history
			WHERE change_id = $1 AND id > $2 ORDER BY id LIMIT $3`, changeID, after, limit+1)
		if err != nil {
			return fmt.Errorf("records: change diffs: %w", err)
		}
		type entry struct {
			id int64
			diffSource
		}
		var entries []entry
		for rows.Next() {
			var e entry
			var raw []byte
			if err := rows.Scan(&e.id, &e.table, &e.record, &e.action, &raw); err != nil {
				rows.Close()
				return fmt.Errorf("records: change diffs: %w", err)
			}
			if err := json.Unmarshal(raw, &e.changes); err != nil {
				rows.Close()
				return fmt.Errorf("records: change diffs: entry %d: %w", e.id, err)
			}
			entries = append(entries, e)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("records: change diffs: %w", err)
		}
		if len(entries) > limit {
			entries = entries[:limit]
			detail.NextCursor = kpage.Encode(entries[len(entries)-1].id)
		}
		sources := make([]diffSource, len(entries))
		for i, e := range entries {
			sources[i] = e.diffSource
		}
		diffs, err := s.renderDiffs(ctx, tx, actor, sources)
		if err != nil {
			return err
		}
		for _, d := range diffs {
			if d != nil {
				detail.Diffs = append(detail.Diffs, *d)
			}
		}
		return nil
	})
	return detail, err
}

// tooOld says why a change cannot be undone any more, or "" when its history
// is still there.
func (s *Service) tooOld(ctx context.Context, q db.Querier, c *changeRow) (string, error) {
	// M7-D13: a change that replaced readings that existed cannot be undone,
	// whether or not it kept history entries.
	if why := overwroteWhy(ctx, q, c.ID); why != "" {
		return why, nil
	}
	var kept int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM deskdb.record_history WHERE change_id = $1`, c.ID).Scan(&kept); err != nil {
		return "", fmt.Errorf("records: count the history of a change: %w", err)
	}
	if kept == 0 && c.RecordCount > 0 {
		// M7-D13: a batch of readings keeps its ids, or says why not.
		if ok, why := s.ingestVerdict(ctx, q, c); ok {
			return "", nil
		} else if why != "" {
			return why, nil
		}
		if days, ok := s.tableKeepDays(ctx, c.tableID); ok && time.Since(c.CreatedAt) > time.Duration(days)*24*time.Hour {
			// M7-D08: the table's own retention ended the history.
			return fmt.Sprintf("This table keeps its change history for %d days, and this change is older, so it cannot be undone.", days), nil
		}
		return s.tooOldMessage(c), nil
	}
	return "", nil
}

// tooOldMessage says why the history of a change is gone: it is older than the
// retention, or its records were purged from the trash.
func (s *Service) tooOldMessage(c *changeRow) string {
	if s.retention > 0 && time.Since(c.CreatedAt) > s.retention {
		return fmt.Sprintf("The history of this change is older than the retention of %d days, so it cannot be undone.",
			int(s.retention.Hours()/24))
	}
	if c.Kind == history.KindDelete {
		return "The records of this change were purged from the trash, so it cannot be undone."
	}
	return "The history of this change is gone, so it cannot be undone."
}
