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
	"sync"
	"time"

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
	// uploads holds one gate (a chan struct{} of capacity 1) per workspace:
	// uploads in this process queue there without a connection, so waiting
	// uploads cannot take the pool the lock holder still needs.
	uploads sync.Map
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

// CheckNewWorkspace refuses a new workspace when the person already owns as
// many as the instance allows (quota.workspaces_per_user). Call it inside the
// transaction that creates the workspace: the person's row is locked, so two
// requests cannot both take the last place.
func (s *Service) CheckNewWorkspace(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	limit, err := s.settings.Int(ctx, settings.KeyQuotaWorkspacesPerUser)
	if err != nil || limit <= 0 {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM deskdb.users WHERE id = $1 FOR UPDATE`, userID); err != nil {
		return fmt.Errorf("quota: lock user: %w", err)
	}
	var have int64
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM deskdb.memberships WHERE user_id = $1 AND role = 'owner'`, userID).Scan(&have); err != nil {
		return fmt.Errorf("quota: count workspaces: %w", err)
	}
	if have >= limit {
		return kernel.ForbiddenWithCode(kernel.CodeQuotaExceeded, fmt.Sprintf(
			"You already own %d workspaces, the most this server allows. Delete one or ask an administrator to raise the limit.", have))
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

// LockAttachments serialises the uploads of one workspace while it has an
// attachment limit: the caller holds the lock from the check of the limit until
// the file is referenced by a record, so parallel uploads cannot each pass the
// check and together go past the limit. Call the returned function when done.
// Without a limit it does nothing, so unlimited workspaces upload in parallel.
func (s *Service) LockAttachments(ctx context.Context, workspaceID uuid.UUID) (func(), error) {
	limits, err := s.Effective(ctx, s.pool, workspaceID)
	if err != nil || limits.AttachmentBytes == nil {
		return func() {}, err
	}
	g, _ := s.uploads.LoadOrStore(workspaceID, make(chan struct{}, 1))
	gate := g.(chan struct{})
	select {
	case gate <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("quota: lock attachments: %w", ctx.Err())
	}
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		<-gate
		return nil, fmt.Errorf("quota: lock attachments: %w", err)
	}
	// The advisory lock serialises uploads across server processes.
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtextextended('deskdb.attachments:' || $1::text, 0))`, workspaceID); err != nil {
		conn.Release()
		<-gate
		return nil, fmt.Errorf("quota: lock attachments: %w", err)
	}
	return func() {
		defer func() { <-gate }()
		// A connection whose unlock fails is closed, which drops the lock.
		unlock, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(unlock, `SELECT pg_advisory_unlock(hashtextextended('deskdb.attachments:' || $1::text, 0))`, workspaceID); err != nil {
			_ = conn.Conn().Close(unlock)
		}
		conn.Release()
	}, nil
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

// exactBelow is the row estimate below which Records counts a table: a small
// table is counted exactly (and cheaply, the count stops past this many), a
// larger one is taken from PostgreSQL's statistics.
const exactBelow = 10_000

// recordsSQL lists a workspace's tables with the catalogue's estimate of their
// rows, summed over the partitions of a partitioned table: the live-tuple
// count PostgreSQL keeps (n_live_tup), else the planner's reltuples. Only
// statistics are read, never a row.
const recordsSQL = `
WITH RECURSIVE tbl AS (
	SELECT t.id AS table_id, b.schema_name, t.physical_name, c.oid AS relid
	FROM deskdb.tables t
	JOIN deskdb.bases b ON b.id = t.base_id
	JOIN pg_namespace n ON n.nspname = b.schema_name
	JOIN pg_class c ON c.relnamespace = n.oid AND c.relname = t.physical_name
	WHERE b.workspace_id = $1 AND b.deleted_at IS NULL AND t.deleted_at IS NULL
), rels AS (
	SELECT table_id, relid FROM tbl
	UNION ALL
	SELECT r.table_id, i.inhrelid FROM rels r JOIN pg_inherits i ON i.inhparent = r.relid
)
SELECT tbl.schema_name, tbl.physical_name,
       coalesce(sum(CASE WHEN s.n_live_tup > 0 THEN s.n_live_tup WHEN c.reltuples > 0 THEN c.reltuples::bigint ELSE 0 END), 0)::bigint
FROM tbl
JOIN rels r ON r.table_id = tbl.table_id
JOIN pg_class c ON c.oid = r.relid AND c.relkind IN ('r', 'm', 'f')
LEFT JOIN pg_stat_user_tables s ON s.relid = c.oid
GROUP BY tbl.table_id, tbl.schema_name, tbl.physical_name`

// Records is about how many records a workspace's bases hold, trash
// excluded: exact for small tables, PostgreSQL's estimate for the others
// (M7 review C11), so that listing workspaces never counts a large table.
func (s *Service) Records(ctx context.Context, workspaceID uuid.UUID) (int64, error) {
	rows, err := s.pool.Query(ctx, recordsSQL, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("quota: list tables: %w", err)
	}
	type estimated struct {
		column
		rows int64
	}
	tbls, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (estimated, error) {
		var c estimated
		return c, r.Scan(&c.schema, &c.table, &c.rows)
	})
	if err != nil {
		return 0, fmt.Errorf("quota: list tables: %w", err)
	}
	var total int64
	for _, t := range tbls {
		n := t.rows
		if n < exactBelow {
			// The statistics of a new or small table lag behind; counting it
			// costs at most exactBelow rows.
			var counted int64
			err := s.pool.QueryRow(ctx, `SELECT count(*) FROM (SELECT FROM `+
				pgx.Identifier{t.schema, t.table}.Sanitize()+` LIMIT $1) x`, exactBelow+1).Scan(&counted)
			if err != nil && ctx.Err() != nil {
				return 0, err
			}
			switch {
			case err != nil: // the estimate stands
			case counted <= exactBelow:
				n = counted
			default:
				n = max(n, counted)
			}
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
