package records

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Changes to the pages of a base (M8-P01) are change sets too: one list, one
// undo, and the same rule that a token undoes only what it did. This package
// keeps the summary rows and decides who may undo; internal/pages knows what
// a change did to its page and reverses it.

// PageChange is the change to a page that an undo reverses.
type PageChange struct {
	ID     uuid.UUID
	PageID uuid.UUID
	// Kind is what the change did to the page: create, update, delete or
	// restore, also when the change is itself an undo.
	Kind string
}

// PageUndo reverses a change to a page in tx, as actor, and notes the undo
// with NotePageChange. The caller has checked that the actor may.
type PageUndo func(ctx context.Context, tx pgx.Tx, actor auth.Actor, c PageChange) error

// SetPageUndo installs what reverses changes to pages. It is a setter because
// pages are built on records.
func (s *Service) SetPageUndo(u PageUndo) { s.pageUndo = u }

// NotePageChange writes the summary row of a change to a page and returns the
// change's id and what it came through. The change of the request, when it has
// one, names the kind.
func NotePageChange(ctx context.Context, tx pgx.Tx, actor auth.Actor, workspaceID, baseID, pageID uuid.UUID, kind string) (uuid.UUID, string, error) {
	c := history.CurrentChange(ctx)
	if c == nil {
		_, c = history.NewChange(ctx, "", uuid.Nil)
	}
	kind, _ = c.Fill(kind, uuid.Nil)
	source := sourceOf(ctx)
	null := func(id uuid.UUID) *uuid.UUID {
		if id == uuid.Nil {
			return nil
		}
		return &id
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO deskdb.changes (id, workspace_id, base_id, page_id, actor_id, token_id, source, kind, undo_of)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (id) DO NOTHING`,
		c.ID, workspaceID, baseID, pageID, null(actor.UserID), null(actor.TokenID), source, kind, null(c.UndoOf))
	if err != nil {
		return uuid.Nil, "", fmt.Errorf("records: note a change to a page: %w", err)
	}
	return c.ID, source, nil
}

// pageVisible reports whether the actor, with this role in the base, may know
// the name of the change's page.
func (c *changeRow) pageVisible(actor auth.Actor, role authz.Role) bool {
	creator := c.pageCreator != nil && *c.pageCreator == actor.UserID
	return authz.PageVisible(c.pageAccess, c.pageRoles, creator, role)
}

// pageUndoRefusal says why the caller may not change the change's page, or "".
func pageUndoRefusal(ctx context.Context, actor auth.Actor, caller baseCaller, c *changeRow) string {
	switch {
	case caller.m.Allow(ctx, authz.ActionPageWrite) != nil || caller.access.Narrows():
		return "Your role does not allow changing pages."
	case c.pageAccess == "":
		return "The page of this change was deleted for good."
	case !c.pageVisible(actor, caller.m.Role) && c.pageAccess == "draft":
		return "Only its creator may change a draft."
	case !c.pageVisible(actor, caller.m.Role):
		return "This page is not shown to your role."
	}
	return ""
}

// undoPageChange reverses a change to a page. A page is one thing, so it
// changes back or, when something else changed it since, stays as it is.
func (s *Service) undoPageChange(ctx context.Context, actor auth.Actor, changeID uuid.UUID) (api.UndoResult, error) {
	if s.pageUndo == nil {
		return api.UndoResult{}, kernel.Invalid("Changes to pages cannot be undone here.")
	}
	ctx, uc := history.NewChange(ctx, history.KindUndo, uuid.Nil)
	uc.UndoOf = changeID
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		c, caller, err := s.loadChange(ctx, tx, actor, changeID, true)
		if err != nil {
			return err
		}
		// It may have been undone since the request looked at it.
		if err := s.undoAllowed(ctx, actor, caller, &c); err != nil {
			return err
		}
		kind, err := pageEffect(ctx, tx, changeID)
		if err != nil {
			return err
		}
		if err := s.pageUndo(ctx, tx, actor, PageChange{ID: c.ID, PageID: *c.PageID, Kind: kind}); err != nil {
			return err
		}
		if err := markUndone(ctx, tx, c, uc.ID); err != nil {
			return err
		}
		return s.auditUndo(ctx, tx, actor, c, uc.ID, 1, 0)
	})
	if err != nil {
		return api.UndoResult{}, err
	}
	return api.UndoResult{ChangeID: &uc.ID, State: "done", Undone: 1, Conflicts: []api.UndoConflict{}}, nil
}

// pageEffect is what a change did to its page. An undo did the opposite of the
// change it reversed, which may be an undo itself.
func pageEffect(ctx context.Context, tx pgx.Tx, changeID uuid.UUID) (string, error) {
	var kind string
	var undos int
	err := tx.QueryRow(ctx, `
		WITH RECURSIVE up AS (
			SELECT kind, undo_of, 0 AS undos FROM deskdb.changes WHERE id = $1
			UNION ALL
			SELECT c.kind, c.undo_of, up.undos + 1 FROM up JOIN deskdb.changes c ON c.id = up.undo_of
		)
		SELECT kind, undos FROM up ORDER BY undos DESC LIMIT 1`, changeID).Scan(&kind, &undos)
	if err != nil {
		return "", fmt.Errorf("records: read what a change did to its page: %w", err)
	}
	if kind == history.KindUndo {
		return "", kernel.Conflict("The change this one reversed is no longer kept, so it cannot be undone.")
	}
	for ; undos > 0; undos-- {
		switch kind {
		case history.KindCreate, history.KindRestore:
			kind = history.KindDelete
		case history.KindDelete:
			kind = history.KindRestore
		}
	}
	return kind, nil
}
