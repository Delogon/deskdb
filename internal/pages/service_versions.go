package pages

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/kernel"
	kpage "github.com/Delogon/deskdb/internal/kernel/page"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/trash"
)

// Every change of a page's name, icon or document is a version. Restoring one
// and undoing a change both write what was there before as a new version.
// Neither is refused because the base changed since: the page then has
// problems, as it would have had if it had stayed that way.

// Version is one entry of a page's history.
type Version struct {
	Version int    `json:"version"`
	Name    string `json:"name"`
	Icon    string `json:"icon"`
	// AuthorID is absent when nobody is known, and AuthorName when the
	// account is gone.
	AuthorID   *uuid.UUID `json:"authorId,omitempty"`
	AuthorName string     `json:"authorName,omitempty"`
	Source     string     `json:"source" enum:"web,api,import,automation,form,mcp" doc:"What the change came through, as in the list of changes. The command line is api."`
	ChangeID   *uuid.UUID `json:"changeId,omitempty" doc:"The change set, to read or undo with /changes/{changeId}."`
	CreatedAt  time.Time  `json:"createdAt"`
}

// VersionDetail is a version with its document.
type VersionDetail struct {
	Version
	Document Document `json:"document"`
}

// VersionList is a page of a page's versions, newest first.
type VersionList struct {
	Versions []Version `json:"versions"`
	// NextCursor continues with older versions. It is absent at the end.
	NextCursor string `json:"nextCursor,omitempty"`
}

// Bounds of a page of versions.
const (
	defaultVersionPage = 50
	maxVersionPage     = 200
)

const versionColumns = `v.version, v.name, v.icon, v.author_id, coalesce(u.name, ''), v.source, v.change_id, v.created_at`

const versionFrom = ` FROM deskdb.page_versions v LEFT JOIN deskdb.users u ON u.id = v.author_id WHERE v.page_id = $1`

func (v *Version) targets() []any {
	return []any{&v.Version, &v.Name, &v.Icon, &v.AuthorID, &v.AuthorName, &v.Source, &v.ChangeID, &v.CreatedAt}
}

// Versions lists the versions of a page to somebody who may change it.
func (s *Service) Versions(ctx context.Context, actor auth.Actor, pageID uuid.UUID, limit int, cursor string) (VersionList, error) {
	out := VersionList{Versions: []Version{}}
	if limit < 0 || limit > maxVersionPage {
		return out, kernel.Invalid(fmt.Sprintf("Ask for between 1 and %d versions at once.", maxVersionPage))
	}
	limit = kpage.Limit(limit, defaultVersionPage, maxVersionPage)
	var before *int
	if cursor != "" {
		n, err := kpage.Decode[int](cursor)
		if err != nil {
			return out, err
		}
		before = &n
	}
	if err := s.mayReadVersions(ctx, actor, pageID); err != nil {
		return out, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+versionColumns+versionFrom+`
		AND ($2::int IS NULL OR v.version < $2) ORDER BY v.version DESC LIMIT $3`, pageID, before, limit+1)
	if err != nil {
		return out, fmt.Errorf("pages: list versions: %w", err)
	}
	out.Versions, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Version, error) {
		var v Version
		err := r.Scan(v.targets()...)
		v.CreatedAt = v.CreatedAt.UTC()
		return v, err
	})
	if err != nil {
		return out, fmt.Errorf("pages: list versions: %w", err)
	}
	if len(out.Versions) > limit {
		out.Versions = out.Versions[:limit]
		out.NextCursor = kpage.Encode(out.Versions[limit-1].Version)
	}
	return out, nil
}

// VersionOf returns one version of a page to somebody who may change it.
func (s *Service) VersionOf(ctx context.Context, actor auth.Actor, pageID uuid.UUID, version int) (VersionDetail, error) {
	if err := s.mayReadVersions(ctx, actor, pageID); err != nil {
		return VersionDetail{}, err
	}
	var v VersionDetail
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT `+versionColumns+`, v.document`+versionFrom+` AND v.version = $2`, pageID, version).
		Scan(append(v.targets(), &raw)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return VersionDetail{}, kernel.NotFound("version")
	}
	if err != nil {
		return VersionDetail{}, fmt.Errorf("pages: read version: %w", err)
	}
	v.CreatedAt = v.CreatedAt.UTC()
	if v.Document, err = decodeDocument(raw); err != nil {
		return VersionDetail{}, fmt.Errorf("pages: read version: %w", err)
	}
	return v, nil
}

// mayReadVersions checks that the actor may change the page: an old version
// may name what the page no longer shows.
func (s *Service) mayReadVersions(ctx context.Context, actor auth.Actor, pageID uuid.UUID) error {
	p, r, err := s.open(ctx, s.pool, actor, pageID)
	if err != nil || r.canEdit {
		return err
	}
	// The write check names the reason.
	return s.authorizeWrite(ctx, s.pool, actor, p.WorkspaceID, p.BaseID)
}

// RestoreVersion gives a page the name, icon and document of an older version,
// as a new version.
func (s *Service) RestoreVersion(ctx context.Context, actor auth.Actor, pageID uuid.UUID, version int) (Page, error) {
	var out Page
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		old, err := s.openToWrite(ctx, tx, actor, pageID, true)
		if err != nil {
			return err
		}
		c, err := scanContent(tx.QueryRow(ctx, `SELECT `+contentColumns+` FROM deskdb.page_versions
			WHERE page_id = $1 AND version = $2`, pageID, version))
		if err != nil {
			return err
		}
		next := old
		next.Name, next.Icon, next.Document = c.Name, c.Icon, c.Document
		if err := s.save(ctx, tx, actor, old, &next); err != nil {
			return err
		}
		if err := auditPage(ctx, tx, actor, next, audit.PageRestore, map[string]any{"restored": version, "version": next.Version}); err != nil {
			return err
		}
		out, err = s.page(ctx, tx, next, reach{canEdit: true})
		return err
	})
	return out, err
}

// ---------------------------------------------------------------- undo

// errChangedSince refuses to undo a change under later ones.
func errChangedSince() error {
	return kernel.Conflict("The page was changed again after this change, so it was left as it is. Undo the later change first, or restore an older version of the page.")
}

// Undo reverses a change to a page (records.PageUndo). The name, the icon and
// the document go back one by one: what the change did not touch may have
// changed since.
func (s *Service) Undo(ctx context.Context, tx pgx.Tx, actor auth.Actor, c records.PageChange) error {
	if c.Kind == history.KindDelete {
		return s.untrash(ctx, tx, actor, c.PageID)
	}
	old, err := s.openToWrite(ctx, tx, actor, c.PageID, true)
	if kernel.AsNotFound(err) {
		return kernel.Conflict("The page is in the trash. Restore it first.")
	}
	if err != nil {
		return err
	}
	if c.Kind == history.KindRestore {
		return s.trashPage(ctx, tx, actor, old)
	}
	// The version the change made, and the one before it.
	rows, err := tx.Query(ctx, `
		SELECT `+contentColumns+` FROM deskdb.page_versions
		WHERE page_id = $1 AND version <= (SELECT version FROM deskdb.page_versions WHERE page_id = $1 AND change_id = $2)
		ORDER BY version DESC LIMIT 2`, c.PageID, c.ID)
	if err != nil {
		return fmt.Errorf("pages: undo: read versions: %w", err)
	}
	kept, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (content, error) { return scanContent(r) })
	if err != nil {
		return err
	}
	if len(kept) == 0 || (c.Kind == history.KindUpdate && (len(kept) < 2 || kept[1].Version != kept[0].Version-1)) {
		return kernel.Conflict("The versions of this change are no longer kept, so it cannot be undone.")
	}
	made := kept[0]
	if c.Kind == history.KindCreate {
		if old.Name != made.Name || old.Icon != made.Icon || !sameDocument(old.Document, made.Document) {
			return errChangedSince()
		}
		return s.trashPage(ctx, tx, actor, old)
	}
	before, next := kept[1], old
	if made.Name != before.Name {
		if old.Name != made.Name {
			return errChangedSince()
		}
		next.Name = before.Name
	}
	if made.Icon != before.Icon {
		if old.Icon != made.Icon {
			return errChangedSince()
		}
		next.Icon = before.Icon
	}
	if !sameDocument(made.Document, before.Document) {
		if !sameDocument(old.Document, made.Document) {
			return errChangedSince()
		}
		next.Document = before.Document
	}
	return s.save(ctx, tx, actor, old, &next)
}

// untrash takes a page out of the trash again.
func (s *Service) untrash(ctx context.Context, tx pgx.Tx, actor auth.Actor, pageID uuid.UUID) error {
	var baseID, workspaceID uuid.UUID
	err := tx.QueryRow(ctx, `
		SELECT p.base_id, b.workspace_id FROM deskdb.pages p JOIN deskdb.bases b ON b.id = p.base_id
		WHERE p.id = $1 FOR UPDATE OF p`, pageID).Scan(&baseID, &workspaceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return kernel.NotFound("page")
	}
	if err != nil {
		return fmt.Errorf("pages: undo: %w", err)
	}
	if err := s.authorizeWrite(ctx, tx, actor, workspaceID, baseID); err != nil {
		return err
	}
	return trash.RestoreObjectsTx(ctx, tx, actor, trash.KindPage, baseID, []uuid.UUID{pageID}, s.restore)
}

// ---------------------------------------------------------------- trash

// RegisterTrash wires restore and purge of pages into the trash.
func (s *Service) RegisterTrash(t *trash.Service) {
	t.RegisterKind(trash.KindPage, trash.Hooks{Restore: s.restore, Purge: s.purge})
}

func (s *Service) restore(ctx context.Context, tx pgx.Tx, snap trash.Snapshot) error {
	if snap.ParentID == nil {
		return kernel.NotFound("page")
	}
	if _, err := workspaceOf(ctx, tx, *snap.ParentID); err != nil {
		if kernel.AsNotFound(err) {
			return kernel.Invalid("Restore the page's base before the page itself.")
		}
		return err
	}
	if err := tables.RefuseWhileRestoring(ctx, tx, *snap.ParentID); err != nil {
		return err
	}
	p := Stored{ID: snap.ObjectID, BaseID: *snap.ParentID, WorkspaceID: snap.WorkspaceID}
	err := tx.QueryRow(ctx, `
		UPDATE deskdb.pages SET deleted_at = NULL, deleted_by = NULL, updated_at = now(), position = (
			SELECT COALESCE(max(o.position) + 1, 0) FROM deskdb.pages o WHERE o.base_id = $2 AND o.deleted_at IS NULL)
		WHERE id = $1 AND base_id = $2 AND deleted_at IS NOT NULL
		RETURNING access, created_by`, p.ID, p.BaseID).Scan(&p.Access, &p.CreatedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return kernel.NotFound("page")
	}
	if err != nil {
		return fmt.Errorf("pages: restore: %w", err)
	}
	var live int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM deskdb.pages WHERE base_id = $1 AND deleted_at IS NULL`, p.BaseID).Scan(&live); err != nil {
		return fmt.Errorf("pages: restore: %w", err)
	}
	if live > MaxPages {
		return kernel.Invalid(fmt.Sprintf("A base can have at most %d pages.", MaxPages))
	}
	actor, _ := auth.ActorFrom(ctx)
	if _, _, err := records.NotePageChange(ctx, tx, actor, p.WorkspaceID, p.BaseID, p.ID, history.KindRestore); err != nil {
		return err
	}
	return announce(ctx, tx, p, p.Access)
}

func (s *Service) purge(ctx context.Context, tx pgx.Tx, snap trash.Snapshot) error {
	if _, err := tx.Exec(ctx, `DELETE FROM deskdb.pages WHERE id = $1 AND deleted_at IS NOT NULL`, snap.ObjectID); err != nil {
		return fmt.Errorf("pages: purge: %w", err)
	}
	return nil
}

// AnnounceBase tells the clients of a base to read its pages again, after a
// snapshot replaced them.
func AnnounceBase(ctx context.Context, tx pgx.Tx, workspaceID, baseID uuid.UUID) error {
	return outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: workspaceID, Topic: outbox.TopicBase, Key: baseID, Name: outbox.EventPageChanged,
	})
}
