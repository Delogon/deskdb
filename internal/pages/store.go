package pages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/kernel"
)

// How many versions of a page stay: the newest keepVersions, and everything
// younger than keepVersionDays.
const (
	keepVersions    = 100
	keepVersionDays = 30
)

// MaxPages bounds the pages of a base.
const MaxPages = 200

// Stored is a page as it is stored, with nothing left out. Only code that
// applies the rights of whoever asks may use its document.
type Stored struct {
	ID          uuid.UUID
	BaseID      uuid.UUID
	WorkspaceID uuid.UUID
	Name        string
	Icon        string
	Position    int
	Access      string
	Version     int
	Document    Document
	CreatedBy   *uuid.UUID
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// visibleTo reports whether somebody who may read the base sees the page.
func (p *Stored) visibleTo(actor auth.Actor) bool {
	return p.Access == AccessBase || p.isCreator(actor)
}

func (p *Stored) isCreator(actor auth.Actor) bool {
	return p.CreatedBy != nil && *p.CreatedBy == actor.UserID
}

const pageColumns = `p.id, p.base_id, b.workspace_id, p.name, p.icon, p.position, p.access, p.version,
	p.created_by, p.created_at, p.updated_at, p.document`

const livePages = ` FROM deskdb.pages p JOIN deskdb.bases b ON b.id = p.base_id
	WHERE p.deleted_at IS NULL AND b.deleted_at IS NULL`

func scanPage(r pgx.Row) (Stored, error) {
	var p Stored
	var raw []byte
	err := r.Scan(&p.ID, &p.BaseID, &p.WorkspaceID, &p.Name, &p.Icon, &p.Position, &p.Access, &p.Version,
		&p.CreatedBy, &p.CreatedAt, &p.UpdatedAt, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return Stored{}, kernel.NotFound("page")
	}
	if err != nil {
		return Stored{}, fmt.Errorf("pages: read page: %w", err)
	}
	if p.Document, err = decodeDocument(raw); err != nil {
		return Stored{}, fmt.Errorf("pages: read page %s: %w", p.ID, err)
	}
	p.CreatedAt, p.UpdatedAt = p.CreatedAt.UTC(), p.UpdatedAt.UTC()
	return p, nil
}

func decodeDocument(raw []byte) (Document, error) {
	var doc Document
	if err := kernel.Unmarshal(raw, &doc); err != nil {
		return Document{}, err
	}
	if doc.Blocks == nil {
		doc.Blocks = []Block{}
	}
	return doc, nil
}

func loadPage(ctx context.Context, q db.Querier, id uuid.UUID, lock bool) (Stored, error) {
	sql := `SELECT ` + pageColumns + livePages + ` AND p.id = $1`
	if lock {
		sql += ` FOR UPDATE OF p`
	}
	return scanPage(q.QueryRow(ctx, sql, id))
}

// loadPages reads the live pages of a base, in order.
func loadPages(ctx context.Context, q db.Querier, baseID uuid.UUID) ([]Stored, error) {
	rows, err := q.Query(ctx, `SELECT `+pageColumns+livePages+` AND p.base_id = $1
		ORDER BY p.position, p.created_at, p.id`, baseID)
	if err != nil {
		return nil, fmt.Errorf("pages: list: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Stored, error) { return scanPage(r) })
}

// insertPage stores a new page at the end of its base.
func insertPage(ctx context.Context, tx pgx.Tx, p *Stored) error {
	raw, err := json.Marshal(p.Document)
	if err != nil {
		return fmt.Errorf("pages: write document: %w", err)
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO deskdb.pages (id, base_id, name, icon, access, document, version, created_by, position)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8, COALESCE(max(position) + 1, 0)
		FROM deskdb.pages WHERE base_id = $2 AND deleted_at IS NULL
		RETURNING position, created_at, updated_at`,
		p.ID, p.BaseID, p.Name, p.Icon, p.Access, raw, p.Version, p.CreatedBy).
		Scan(&p.Position, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return fmt.Errorf("pages: create: %w", err)
	}
	p.CreatedAt, p.UpdatedAt = p.CreatedAt.UTC(), p.UpdatedAt.UTC()
	return nil
}

// updatePage stores the name, icon, access, document and version of p.
func updatePage(ctx context.Context, tx pgx.Tx, p *Stored) error {
	raw, err := json.Marshal(p.Document)
	if err != nil {
		return fmt.Errorf("pages: write document: %w", err)
	}
	err = tx.QueryRow(ctx, `
		UPDATE deskdb.pages SET name = $2, icon = $3, access = $4, document = $5, version = $6, updated_at = now()
		WHERE id = $1 RETURNING updated_at`,
		p.ID, p.Name, p.Icon, p.Access, raw, p.Version).Scan(&p.UpdatedAt)
	if err != nil {
		return fmt.Errorf("pages: update: %w", err)
	}
	p.UpdatedAt = p.UpdatedAt.UTC()
	return nil
}

// addVersion keeps what the page is now as its newest version, and drops the
// versions nobody keeps any longer. changeID is nil for an imported page.
func addVersion(ctx context.Context, tx pgx.Tx, p *Stored, author *uuid.UUID, source string, changeID *uuid.UUID) error {
	raw, err := json.Marshal(p.Document)
	if err != nil {
		return fmt.Errorf("pages: write document: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO deskdb.page_versions (page_id, version, name, icon, document, author_id, source, change_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		p.ID, p.Version, p.Name, p.Icon, raw, author, source, changeID); err != nil {
		return fmt.Errorf("pages: keep version: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM deskdb.page_versions
		WHERE page_id = $1 AND version <= $2 AND created_at < now() - make_interval(days => $3)`,
		p.ID, p.Version-keepVersions, keepVersionDays); err != nil {
		return fmt.Errorf("pages: drop old versions: %w", err)
	}
	return nil
}

// content is what a version keeps.
type content struct {
	Version  int
	Name     string
	Icon     string
	Document Document
}

const contentColumns = `version, name, icon, document`

func scanContent(r pgx.Row) (content, error) {
	var c content
	var raw []byte
	err := r.Scan(&c.Version, &c.Name, &c.Icon, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return content{}, kernel.NotFound("version")
	}
	if err != nil {
		return content{}, fmt.Errorf("pages: read version: %w", err)
	}
	if c.Document, err = decodeDocument(raw); err != nil {
		return content{}, fmt.Errorf("pages: read version: %w", err)
	}
	return c, nil
}
