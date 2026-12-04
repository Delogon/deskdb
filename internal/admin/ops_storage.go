package admin

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
)

// baseSizes is the on-disk size of every base: its tables, indexes and TOAST
// data, trashed bases included because their data stays until purged.
const baseSizes = `
	SELECT b.id, b.name, b.workspace_id, b.deleted_at IS NOT NULL AS trashed,
	       COALESCE((SELECT sum(pg_total_relation_size(c.oid))
	                 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
	                 WHERE n.nspname = b.schema_name AND c.relkind IN ('r', 'm', 'p')), 0)::bigint AS bytes
	FROM deskdb.bases b`

// maxStorageWorkspaces bounds the per-workspace list.
const maxStorageWorkspaces = 200

// WorkspaceStorage is what one workspace takes.
type WorkspaceStorage struct {
	ID              uuid.UUID `json:"id"`
	Name            string    `json:"name"`
	Bases           int       `json:"bases"`
	DataBytes       int64     `json:"dataBytes" doc:"The tables and indexes of its bases in the database."`
	AttachmentBytes int64     `json:"attachmentBytes" doc:"Its attachment files, which are stored outside the database."`
}

// BaseStorage is one of the largest bases.
type BaseStorage struct {
	ID            uuid.UUID `json:"id"`
	Name          string    `json:"name"`
	WorkspaceID   uuid.UUID `json:"workspaceId"`
	WorkspaceName string    `json:"workspaceName"`
	Trashed       bool      `json:"trashed"`
	DataBytes     int64     `json:"dataBytes"`
}

// StorageReport is the Storage section.
type StorageReport struct {
	DatabaseBytes int64 `json:"databaseBytes" doc:"The size of the whole database."`
	// Workspaces are the largest ones by data and attachments together.
	Workspaces []WorkspaceStorage `json:"workspaces"`
	// WorkspaceTotal is how many workspaces there are; Workspaces lists at
	// most the largest 200.
	WorkspaceTotal int           `json:"workspaceTotal"`
	LargestBases   []BaseStorage `json:"largestBases"`
}

type storageOutput struct{ Body StorageReport }

func (o *Ops) getStorage(ctx context.Context, _ *auth.Empty, _ auth.Actor) (*storageOutput, error) {
	r, err := o.storage(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &storageOutput{Body: r}, nil
}

func (o *Ops) storage(ctx context.Context) (StorageReport, error) {
	r := StorageReport{Workspaces: []WorkspaceStorage{}, LargestBases: []BaseStorage{}}
	if err := o.pool.QueryRow(ctx, `SELECT pg_database_size(current_database())`).Scan(&r.DatabaseBytes); err != nil {
		return r, fmt.Errorf("admin: database size: %w", err)
	}

	rows, err := o.pool.Query(ctx, `
		WITH sizes AS (`+baseSizes+`)
		SELECT w.id, w.name, count(s.id)::int, COALESCE(sum(s.bytes), 0)::bigint, count(*) OVER ()
		FROM deskdb.workspaces w LEFT JOIN sizes s ON s.workspace_id = w.id
		GROUP BY w.id, w.name
		ORDER BY 4 DESC, lower(w.name), w.id
		LIMIT $1`, maxStorageWorkspaces)
	if err != nil {
		return r, fmt.Errorf("admin: workspace storage: %w", err)
	}
	for rows.Next() {
		var w WorkspaceStorage
		if err := rows.Scan(&w.ID, &w.Name, &w.Bases, &w.DataBytes, &r.WorkspaceTotal); err != nil {
			rows.Close()
			return r, fmt.Errorf("admin: workspace storage: %w", err)
		}
		r.Workspaces = append(r.Workspaces, w)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return r, fmt.Errorf("admin: workspace storage: %w", err)
	}
	if r.WorkspaceTotal == 0 {
		// An empty list has no row to carry the count.
		r.WorkspaceTotal = len(r.Workspaces)
	}
	for i := range r.Workspaces {
		if r.Workspaces[i].AttachmentBytes, err = o.quota.AttachmentBytes(ctx, r.Workspaces[i].ID); err != nil {
			return r, err
		}
	}
	slices.SortStableFunc(r.Workspaces, func(a, b WorkspaceStorage) int {
		return cmp.Compare(b.DataBytes+b.AttachmentBytes, a.DataBytes+a.AttachmentBytes)
	})

	rows, err = o.pool.Query(ctx, `
		WITH sizes AS (`+baseSizes+`)
		SELECT s.id, s.name, s.workspace_id, w.name, s.trashed, s.bytes
		FROM sizes s JOIN deskdb.workspaces w ON w.id = s.workspace_id
		ORDER BY s.bytes DESC, s.id
		LIMIT 10`)
	if err != nil {
		return r, fmt.Errorf("admin: largest bases: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var b BaseStorage
		if err := rows.Scan(&b.ID, &b.Name, &b.WorkspaceID, &b.WorkspaceName, &b.Trashed, &b.DataBytes); err != nil {
			return r, fmt.Errorf("admin: largest bases: %w", err)
		}
		r.LargestBases = append(r.LargestBases, b)
	}
	return r, rows.Err()
}
