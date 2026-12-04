// Package quota limits what a workspace may hold: its number of bases and its
// attachment storage. A workspace's own limits (deskdb.workspace_quotas)
// win over the instance defaults (internal/settings); without either, the
// workspace is unlimited.
//
// A limit stops new data only. Creating a base or uploading a file past the
// limit is refused with a problem the client can act on
// (kernel.CodeQuotaExceeded); data that is already there is never removed,
// so lowering a limit below the current use only blocks further growth.
//
// Usage is computed from the data itself rather than kept in a counter, so
// it stays right whatever removes data (trash, purge, a deleted table).
package quota

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/settings"
)

// Unlimited as a workspace's own limit means: no limit, whatever the default.
const Unlimited int64 = -1

// Limits are the effective limits of a workspace. A nil limit is no limit.
type Limits struct {
	Bases           *int64
	AttachmentBytes *int64
}

// Override is a workspace's own limits. A nil field inherits the default;
// Unlimited removes the limit.
type Override struct {
	Bases           *int64
	AttachmentBytes *int64
}

// Usage is what a workspace holds.
type Usage struct {
	Bases           int64
	Records         int64
	AttachmentBytes int64
}

// Service computes usage and enforces limits.
type Service struct {
	pool     *pgxpool.Pool
	settings *settings.Store
}

// New creates the service.
func New(pool *pgxpool.Pool, store *settings.Store) *Service {
	return &Service{pool: pool, settings: store}
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Effective returns the limits that apply to a workspace.
func (s *Service) Effective(ctx context.Context, q querier, workspaceID uuid.UUID) (Limits, error) {
	var own Override
	err := q.QueryRow(ctx, `
		SELECT max_bases, max_attachment_bytes FROM deskdb.workspace_quotas WHERE workspace_id = $1`, workspaceID).
		Scan(&own.Bases, &own.AttachmentBytes)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Limits{}, fmt.Errorf("quota: read limits: %w", err)
	}
	defBases, err := s.settings.Int(ctx, settings.KeyQuotaDefaultBases)
	if err != nil {
		return Limits{}, err
	}
	defBytes, err := s.settings.Int(ctx, settings.KeyQuotaDefaultAttachmentBytes)
	if err != nil {
		return Limits{}, err
	}
	return Limits{Bases: resolve(own.Bases, defBases), AttachmentBytes: resolve(own.AttachmentBytes, defBytes)}, nil
}

// resolve picks a workspace's own value, else the default (0 is none).
func resolve(own *int64, def int64) *int64 {
	switch {
	case own != nil && *own == Unlimited:
		return nil
	case own != nil:
		return own
	case def > 0:
		return &def
	}
	return nil
}

// CheckNewBase refuses a new base when the workspace has reached its limit.
// Call it inside the transaction that inserts the base: the workspace row is
// locked, so two requests cannot both take the last place.
func (s *Service) CheckNewBase(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID) error {
	limits, err := s.Effective(ctx, tx, workspaceID)
	if err != nil || limits.Bases == nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM deskdb.workspaces WHERE id = $1 FOR UPDATE`, workspaceID); err != nil {
		return fmt.Errorf("quota: lock workspace: %w", err)
	}
	var have int64
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FROM deskdb.bases WHERE workspace_id = $1 AND deleted_at IS NULL`, workspaceID).Scan(&have); err != nil {
		return fmt.Errorf("quota: count bases: %w", err)
	}
	if have >= *limits.Bases {
		return kernel.ForbiddenWithCode(kernel.CodeQuotaExceeded, fmt.Sprintf(
			"This workspace has reached its limit of %d bases. Delete a base or ask an administrator to raise the limit.", *limits.Bases))
	}
	return nil
}

// CheckAttachment refuses a file of size bytes when it would take the
// workspace past its attachment storage limit.
func (s *Service) CheckAttachment(ctx context.Context, workspaceID uuid.UUID, size int64) error {
	limits, err := s.Effective(ctx, s.pool, workspaceID)
	if err != nil || limits.AttachmentBytes == nil {
		return err
	}
	used, err := s.AttachmentBytes(ctx, workspaceID)
	if err != nil {
		return err
	}
	if used+size > *limits.AttachmentBytes {
		return kernel.ForbiddenWithCode(kernel.CodeQuotaExceeded, fmt.Sprintf(
			"This workspace has reached its attachment storage limit of %s (%s in use). Remove files or ask an administrator to raise the limit.",
			HumanBytes(*limits.AttachmentBytes), HumanBytes(used)))
	}
	return nil
}

// HumanBytes writes a size the way a person reads it.
func HumanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// column is one physical table of a base, and optionally a column of it.
type column struct{ schema, table, column string }

// AttachmentBytes sums the sizes of the files in a workspace's attachment
// fields (also in trashed bases, tables and records, whose files remain until
// purged) and in its comments.
func (s *Service) AttachmentBytes(ctx context.Context, workspaceID uuid.UUID) (int64, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT b.schema_name, t.physical_name, f.physical_name
		FROM deskdb.fields f
		JOIN deskdb.tables t ON t.id = f.table_id
		JOIN deskdb.bases b ON b.id = t.base_id
		WHERE b.workspace_id = $1 AND f.type = 'attachment'`, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("quota: list attachment fields: %w", err)
	}
	cols, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (column, error) {
		var c column
		return c, r.Scan(&c.schema, &c.table, &c.column)
	})
	if err != nil {
		return 0, fmt.Errorf("quota: list attachment fields: %w", err)
	}
	var total int64
	for _, c := range cols {
		var sum int64
		q := fmt.Sprintf(`
			SELECT coalesce(sum(coalesce((a->>'size')::bigint, 0)), 0)::bigint
			FROM %s t, jsonb_array_elements(CASE WHEN jsonb_typeof(t.%s) = 'array' THEN t.%s ELSE '[]'::jsonb END) a`,
			pgx.Identifier{c.schema, c.table}.Sanitize(), pgx.Identifier{c.column}.Sanitize(), pgx.Identifier{c.column}.Sanitize())
		if err := s.pool.QueryRow(ctx, q).Scan(&sum); err != nil {
			// A table dropped between the listing and now holds nothing.
			continue
		}
		total += sum
	}
	var comments int64
	if err := s.pool.QueryRow(ctx, `
		SELECT coalesce(sum(coalesce((a->>'size')::bigint, 0)), 0)::bigint
		FROM deskdb.record_comments c, jsonb_array_elements(c.attachments) a
		WHERE c.workspace_id = $1`, workspaceID).Scan(&comments); err != nil {
		return 0, fmt.Errorf("quota: sum comment attachments: %w", err)
	}
	// Snapshots of the workspace's bases are kept in the same storage (#84).
	var snapshots int64
	if err := s.pool.QueryRow(ctx, `
		SELECT coalesce(sum(size_bytes), 0)::bigint FROM deskdb.base_snapshots
		WHERE workspace_id = $1 AND state = 'ready'`, workspaceID).Scan(&snapshots); err != nil {
		return 0, fmt.Errorf("quota: sum snapshots: %w", err)
	}
	return total + comments + snapshots, nil
}

// Usage returns what a workspace holds.
func (s *Service) Usage(ctx context.Context, workspaceID uuid.UUID) (Usage, error) {
	var u Usage
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM deskdb.bases WHERE workspace_id = $1 AND deleted_at IS NULL`, workspaceID).Scan(&u.Bases); err != nil {
		return u, fmt.Errorf("quota: count bases: %w", err)
	}
	records, err := s.Records(ctx, workspaceID)
	if err != nil {
		return u, err
	}
	u.Records = records
	if u.AttachmentBytes, err = s.AttachmentBytes(ctx, workspaceID); err != nil {
		return u, err
	}
	return u, nil
}

// Records counts the records in a workspace's bases that are not in the trash.
func (s *Service) Records(ctx context.Context, workspaceID uuid.UUID) (int64, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT b.schema_name, t.physical_name
		FROM deskdb.tables t JOIN deskdb.bases b ON b.id = t.base_id
		WHERE b.workspace_id = $1 AND b.deleted_at IS NULL AND t.deleted_at IS NULL`, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("quota: list tables: %w", err)
	}
	tbls, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (column, error) {
		var c column
		return c, r.Scan(&c.schema, &c.table)
	})
	if err != nil {
		return 0, fmt.Errorf("quota: list tables: %w", err)
	}
	var total int64
	for _, t := range tbls {
		var n int64
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{t.schema, t.table}.Sanitize()).Scan(&n); err != nil {
			continue
		}
		total += n
	}
	return total, nil
}

// SetOverride stores a workspace's own limits and audits the change.
func (s *Service) SetOverride(ctx context.Context, actorID, workspaceID uuid.UUID, o Override) error {
	for _, v := range []*int64{o.Bases, o.AttachmentBytes} {
		if v != nil && *v < Unlimited {
			return kernel.Invalid("A limit is a number of at least 0, or -1 for unlimited.")
		}
	}
	if o.Bases != nil && *o.Bases > 1<<31-1 {
		return kernel.Invalid("That is more bases than a workspace can hold.")
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.workspaces WHERE id = $1)`, workspaceID).Scan(&exists); err != nil {
			return fmt.Errorf("quota: find workspace: %w", err)
		}
		if !exists {
			return kernel.NotFound("workspace")
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.workspace_quotas (workspace_id, max_bases, max_attachment_bytes, updated_by)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (workspace_id) DO UPDATE
			SET max_bases = $2, max_attachment_bytes = $3, updated_by = $4, updated_at = now()`,
			workspaceID, o.Bases, o.AttachmentBytes, actorID); err != nil {
			return fmt.Errorf("quota: store limits: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &workspaceID, ActorID: &actorID, Action: audit.AdminWorkspaceQuotaUpdate,
			ObjectType: "workspace", ObjectID: workspaceID.String(),
			Details: map[string]any{"maxBases": o.Bases, "maxAttachmentBytes": o.AttachmentBytes},
		})
	})
}

// Override returns a workspace's own limits.
func (s *Service) Override(ctx context.Context, workspaceID uuid.UUID) (Override, error) {
	var o Override
	err := s.pool.QueryRow(ctx, `
		SELECT max_bases::bigint, max_attachment_bytes FROM deskdb.workspace_quotas WHERE workspace_id = $1`, workspaceID).
		Scan(&o.Bases, &o.AttachmentBytes)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return o, fmt.Errorf("quota: read limits: %w", err)
	}
	return o, nil
}
