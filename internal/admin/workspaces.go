package admin

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/quota"
)

// Owner is a workspace's owner.
type Owner struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Email string    `json:"email"`
}

// Limits are limits as numbers. Absent means no limit.
type Limits struct {
	MaxBases           *int64 `json:"maxBases,omitempty" doc:"Most bases. Absent: unlimited."`
	MaxAttachmentBytes *int64 `json:"maxAttachmentBytes,omitempty" doc:"Most attachment storage, in bytes. Absent: unlimited."`
}

// Override is a workspace's own limits. Absent inherits the instance default.
type Override struct {
	MaxBases           *int64 `json:"maxBases,omitempty" minimum:"-1" doc:"Most bases. Absent: the instance default. -1: unlimited."`
	MaxAttachmentBytes *int64 `json:"maxAttachmentBytes,omitempty" minimum:"-1" doc:"Most attachment storage, in bytes. Absent: the instance default. -1: unlimited."`
}

// Usage is what a workspace holds.
type Usage struct {
	Bases           int64 `json:"bases"`
	Records         int64 `json:"records"`
	AttachmentBytes int64 `json:"attachmentBytes"`
}

// Workspace is a workspace as the admin panel lists it.
type Workspace struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	CreatedAt   time.Time `json:"createdAt"`
	Owner       *Owner    `json:"owner,omitempty" doc:"The longest-standing owner. Absent when nobody owns the workspace."`
	MemberCount int       `json:"memberCount"`
	Usage       Usage     `json:"usage"`
	Override    Override  `json:"override" doc:"The workspace's own limits."`
	Effective   Limits    `json:"effective" doc:"The limits that apply: its own, else the instance default."`
}

// WorkspacePage is a page of workspaces.
type WorkspacePage struct {
	Items []Workspace `json:"items"`
	Total int         `json:"total"`
}

// ListWorkspaces returns workspaces with their usage, filtered by name.
func (s *Service) ListWorkspaces(ctx context.Context, search string, limit, offset int) (WorkspacePage, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT w.id, w.name, w.created_at,
		       (SELECT count(*) FROM deskdb.memberships m WHERE m.workspace_id = w.id),
		       count(*) OVER ()
		FROM deskdb.workspaces w
		WHERE $1 = '' OR w.name ILIKE $2
		ORDER BY lower(w.name), w.id
		LIMIT $3 OFFSET $4`, strings.TrimSpace(search), likePattern(strings.TrimSpace(search)), limit, offset)
	if err != nil {
		return WorkspacePage{}, fmt.Errorf("admin: list workspaces: %w", err)
	}
	page := WorkspacePage{Items: []Workspace{}}
	for rows.Next() {
		var w Workspace
		if err := rows.Scan(&w.ID, &w.Name, &w.CreatedAt, &w.MemberCount, &page.Total); err != nil {
			rows.Close()
			return WorkspacePage{}, fmt.Errorf("admin: scan workspace: %w", err)
		}
		w.CreatedAt = w.CreatedAt.UTC()
		page.Items = append(page.Items, w)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return WorkspacePage{}, fmt.Errorf("admin: list workspaces: %w", err)
	}
	for i := range page.Items {
		if err := s.describe(ctx, &page.Items[i]); err != nil {
			return WorkspacePage{}, err
		}
	}
	return page, nil
}

// describe adds the owner, usage and limits to a workspace.
func (s *Service) describe(ctx context.Context, w *Workspace) error {
	var o Owner
	err := s.pool.QueryRow(ctx, `
		SELECT u.id, u.name, u.email FROM deskdb.memberships m JOIN deskdb.users u ON u.id = m.user_id
		WHERE m.workspace_id = $1 AND m.role = 'owner'
		ORDER BY m.created_at, u.id LIMIT 1`, w.ID).Scan(&o.ID, &o.Name, &o.Email)
	switch {
	case err == nil:
		w.Owner = &o
	case errors.Is(err, pgx.ErrNoRows):
	default:
		return fmt.Errorf("admin: find owner: %w", err)
	}
	u, err := s.quota.Usage(ctx, w.ID)
	if err != nil {
		return err
	}
	w.Usage = Usage{Bases: u.Bases, Records: u.Records, AttachmentBytes: u.AttachmentBytes}
	own, err := s.quota.Override(ctx, w.ID)
	if err != nil {
		return err
	}
	w.Override = Override{MaxBases: own.Bases, MaxAttachmentBytes: own.AttachmentBytes}
	eff, err := s.quota.Effective(ctx, s.pool, w.ID)
	if err != nil {
		return err
	}
	w.Effective = Limits{MaxBases: eff.Bases, MaxAttachmentBytes: eff.AttachmentBytes}
	return nil
}

// SetWorkspaceQuota replaces a workspace's own limits.
func (s *Service) SetWorkspaceQuota(ctx context.Context, actorID, workspaceID uuid.UUID, o Override) (Workspace, error) {
	err := s.quota.SetOverride(ctx, actorID, workspaceID, quota.Override{Bases: o.MaxBases, AttachmentBytes: o.MaxAttachmentBytes})
	if err != nil {
		return Workspace{}, err
	}
	var w Workspace
	err = s.pool.QueryRow(ctx, `
		SELECT w.id, w.name, w.created_at, (SELECT count(*) FROM deskdb.memberships m WHERE m.workspace_id = w.id)
		FROM deskdb.workspaces w WHERE w.id = $1`, workspaceID).Scan(&w.ID, &w.Name, &w.CreatedAt, &w.MemberCount)
	if err != nil {
		return Workspace{}, kernel.NotFound("workspace")
	}
	w.CreatedAt = w.CreatedAt.UTC()
	return w, s.describe(ctx, &w)
}
