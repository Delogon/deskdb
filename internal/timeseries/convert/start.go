package convert

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/naming"
	"github.com/Delogon/deskdb/internal/tables"
)

// Conversion is the state of one conversion, as the dialog and the health
// view show it.
type Conversion struct {
	ID              uuid.UUID        `json:"id"`
	TableID         uuid.UUID        `json:"tableId"`
	Direction       string           `json:"direction" enum:"to_time_series,to_standard"`
	Phase           string           `json:"phase" enum:"queued,snapshot,block,copy,verify,swapped,done,cancelled,failed"`
	Copied          int64            `json:"copied"`
	Total           int64            `json:"total"`
	Percent         int              `json:"percent"`
	CancelRequested bool             `json:"cancelRequested"`
	Error           string           `json:"error,omitempty"`
	Width           string           `json:"width,omitempty"`
	TimeFieldID     *uuid.UUID       `json:"timeFieldId,omitempty"`
	StartedBy       *uuid.UUID       `json:"startedBy,omitempty"`
	CreatedAt       time.Time        `json:"createdAt"`
	FinishedAt      *time.Time       `json:"finishedAt,omitempty"`
	Result          ConversionResult `json:"result"`

	baseID, workspaceID      uuid.UUID
	oldPhysical, newPhysical string
	series                   []uuid.UUID
	historyPerRecord         bool
	lastID                   *uuid.UUID
}

// ConversionResult is what the swap reports.
type ConversionResult struct {
	// Views uses something the new kind of table cannot do.
	Views []ConversionViewNote `json:"views,omitempty"`
	// Indexes are the managed indexes asked for again on the new table.
	Indexes int `json:"indexes,omitempty"`
}

// ConversionViewNote names a view and why it no longer works as before.
type ConversionViewNote struct {
	ID     uuid.UUID `json:"id"`
	Name   string    `json:"name"`
	Kind   string    `json:"kind"`
	Reason string    `json:"reason"`
}

// Live reports whether the conversion has not ended.
func (c Conversion) Live() bool {
	return c.Phase != PhaseDone && c.Phase != PhaseCancelled && c.Phase != PhaseFailed
}

const conversionColumns = `id, table_id, base_id, workspace_id, direction, phase, old_physical, new_physical,
	time_field_id, series_field_ids, coalesce(partition_width, ''), history_per_record, last_id, copied, total,
	cancel_requested, started_by, coalesce(error, ''), result, created_at, finished_at`

func scanConversion(row pgx.Row) (Conversion, error) {
	var c Conversion
	var result []byte
	err := row.Scan(&c.ID, &c.TableID, &c.baseID, &c.workspaceID, &c.Direction, &c.Phase, &c.oldPhysical, &c.newPhysical,
		&c.TimeFieldID, &c.series, &c.Width, &c.historyPerRecord, &c.lastID, &c.Copied, &c.Total,
		&c.CancelRequested, &c.StartedBy, &c.Error, &result, &c.CreatedAt, &c.FinishedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, kernel.NotFound("conversion")
	}
	if err != nil {
		return c, err
	}
	if len(result) > 0 {
		_ = json.Unmarshal(result, &c.Result)
	}
	c.Percent = c.percent()
	return c, nil
}

// percent is how far the conversion is: the copy is most of the work.
func (c Conversion) percent() int {
	switch c.Phase {
	case PhaseQueued, PhaseSnapshot, PhaseBlock:
		return 0
	case PhaseVerify:
		return 95
	case PhaseSwapped:
		return 99
	case PhaseDone:
		return 100
	}
	if c.Total <= 0 {
		return 0
	}
	return int(min(94, c.Copied*94/c.Total))
}

func (s *Service) load(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, id uuid.UUID, lock bool) (Conversion, error) {
	sql := `SELECT ` + conversionColumns + ` FROM deskdb.table_conversions WHERE id = $1`
	if lock {
		sql += ` FOR UPDATE`
	}
	return scanConversion(q.QueryRow(ctx, sql, id))
}

// rewriteActions are the rights a conversion and a retention need
// (contracts section 12): it changes the schema and every record and removes
// what it replaces for good, so schema, delete and the right to empty the
// trash (the base admin role; the manage group of a token), all of them.
var rewriteActions = []authz.Action{authz.ActionSchemaEdit, authz.ActionRecordDelete, authz.ActionSchemaDelete, authz.ActionTrashPurge}

// authorize checks the rights of a conversion: rewriteActions, refused while
// rules or the personal data handling narrow the member, as any structural
// change. With writable, a table that is blocked now is refused, as any
// change is.
func (s *Service) authorize(ctx context.Context, actor auth.Actor, tableID uuid.UUID, writable bool) (tables.Table, error) {
	if auth.ChannelFrom(ctx) == auth.ChannelMCP {
		return tables.Table{}, kernel.Forbidden("Converting a table is not available to agents.")
	}
	t, err := s.o.Tables.GetForRewrite(ctx, actor, tableID, rewriteActions...)
	if err != nil {
		return tables.Table{}, err
	}
	if writable {
		if err := s.o.Tables.CheckWritable(ctx, t); err != nil {
			return tables.Table{}, err
		}
	}
	return t, nil
}

// Start checks the confirmation and the blockers and queues the conversion.
func (s *Service) Start(ctx context.Context, actor auth.Actor, tableID uuid.UUID, req ConversionStart) (Conversion, error) {
	return s.start(ctx, actor, tableID, req, true)
}

// StartWithoutJob is Start without the queue job: the caller runs it with
// Run. For tests, which drive the phases themselves.
func (s *Service) StartWithoutJob(ctx context.Context, actor auth.Actor, tableID uuid.UUID, req ConversionStart) (Conversion, error) {
	return s.start(ctx, actor, tableID, req, false)
}

func (s *Service) start(ctx context.Context, actor auth.Actor, tableID uuid.UUID, req ConversionStart, enqueue bool) (Conversion, error) {
	t, err := s.authorize(ctx, actor, tableID, true)
	if err != nil {
		return Conversion{}, err
	}
	if strings.TrimSpace(req.TypedName) != t.Name {
		return Conversion{}, kernel.Invalid("Type the table's name exactly as it is shown to confirm the conversion.")
	}
	var id uuid.UUID
	err = pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
		if err := db.SetLocalTimeouts(ctx, tx, 0, db.KeepTimeout); err != nil {
			return err
		}
		locked, err := s.o.Tables.LoadWithSchemaLock(ctx, tx, tableID)
		if err != nil {
			return err
		}
		pre, p, err := s.analyze(ctx, tx, locked, req.ConversionRequest)
		if err != nil {
			return err
		}
		if len(pre.Blockers) > 0 {
			return kernel.Conflict("The conversion cannot start: " + pre.Blockers[0].Text)
		}
		id = kernel.NewID()
		var timeField *uuid.UUID
		var width any
		series := []uuid.UUID{}
		if p.direction == ToTimeSeries {
			tf := p.timeField.ID
			timeField, width = &tf, p.width
			if p.series != nil {
				series = p.series
			}
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.table_conversions (id, table_id, base_id, workspace_id, direction, old_physical, new_physical,
				time_field_id, series_field_ids, partition_width, history_per_record, total, started_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
			id, t.ID, t.BaseID, t.WorkspaceID, p.direction, locked.PhysicalName, naming.TableName(),
			timeField, series, width, req.HistoryPerRecord, p.records, actor.UserID); err != nil {
			if strings.Contains(err.Error(), "table_conversions_live_idx") {
				return kernel.Conflict("A conversion of this table is already running.")
			}
			return fmt.Errorf("convert: record the conversion: %w", err)
		}
		if err := audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: audit.TableConversionStarted,
			ObjectType: "table", ObjectID: t.ID.String(), IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
			Details: map[string]any{"conversionId": id, "direction": p.direction, "timeFieldId": timeField,
				"width": width, "records": p.records, "seriesFieldIds": series},
		}); err != nil {
			return err
		}
		if enqueue && s.o.Queue != nil {
			_, err := s.job.Enqueue(ctx, tx, jobArgs{ConversionID: id})
			return err
		}
		return nil
	})
	if err != nil {
		return Conversion{}, err
	}
	return s.load(ctx, s.o.Pool, id, false)
}

// Latest returns the newest conversion of a table, or a NotFound.
func (s *Service) Latest(ctx context.Context, actor auth.Actor, tableID uuid.UUID) (Conversion, error) {
	if _, err := s.authorize(ctx, actor, tableID, false); err != nil {
		return Conversion{}, err
	}
	return scanConversion(s.o.Pool.QueryRow(ctx, `SELECT `+conversionColumns+`
		FROM deskdb.table_conversions WHERE table_id = $1 ORDER BY created_at DESC LIMIT 1`, tableID))
}

// Live returns the conversion of a table that has not ended, if any.
func (s *Service) Live(ctx context.Context, tableID uuid.UUID) (Conversion, bool) {
	c, err := scanConversion(s.o.Pool.QueryRow(ctx, `SELECT `+conversionColumns+`
		FROM deskdb.table_conversions WHERE table_id = $1 AND phase NOT IN ('done', 'cancelled', 'failed')`, tableID))
	return c, err == nil
}

// Cancel asks the live conversion of a table to stop. Until the swap it
// stops: the new table is dropped and the old one unlocked. After the swap it
// is too late (a conflict): the way back is the reverse conversion.
func (s *Service) Cancel(ctx context.Context, actor auth.Actor, tableID uuid.UUID) (Conversion, error) {
	t, err := s.authorize(ctx, actor, tableID, false)
	if err != nil {
		return Conversion{}, err
	}
	var id uuid.UUID
	err = pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
		// The swap locks the same row: either it sees the request, or the
		// request sees that the swap happened.
		c, err := scanConversion(tx.QueryRow(ctx, `SELECT `+conversionColumns+`
			FROM deskdb.table_conversions WHERE table_id = $1 AND phase NOT IN ('done', 'cancelled', 'failed') FOR UPDATE`, tableID))
		if err != nil {
			return kernel.Conflict("No conversion of this table is running.")
		}
		if c.Phase == PhaseSwapped {
			return kernel.Conflict("The conversion has already swapped the tables and is only cleaning up. Convert the table back instead.")
		}
		id = c.ID
		if _, err := tx.Exec(ctx, `UPDATE deskdb.table_conversions SET cancel_requested = true, updated_at = now() WHERE id = $1`, c.ID); err != nil {
			return err
		}
		// The running heavy job stops at its next checkpoint.
		if _, err := tx.Exec(ctx, `UPDATE deskdb.heavy_jobs SET cancel_requested = true, updated_at = now()
			WHERE kind = $1 AND table_id = $2 AND state IN ('queued', 'running')`, heavyKind, tableID); err != nil {
			return err
		}
		return audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: audit.TableConversionCancelled,
			ObjectType: "table", ObjectID: t.ID.String(), IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
			Details: map[string]any{"conversionId": c.ID, "direction": c.Direction, "phase": c.Phase, "copied": c.Copied},
		})
	})
	if err != nil {
		return Conversion{}, err
	}
	// A conversion whose job waits in the queue (a full disk) is ended now.
	if !s.jobRunning(ctx, id) {
		if err := s.abort(context.WithoutCancel(ctx), id, PhaseCancelled, "Cancelled.", false); err != nil {
			return Conversion{}, err
		}
	}
	return s.load(ctx, s.o.Pool, id, false)
}

// jobRunning reports whether a worker runs the conversion's job now.
func (s *Service) jobRunning(ctx context.Context, id uuid.UUID) bool {
	var running bool
	_ = s.o.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.jobs
		WHERE kind = $1 AND payload->>'conversionId' = $2::text AND state = 'running')`, JobKind, id).Scan(&running)
	return running
}

// blockText words the refusal of a write to a table being converted.
func (s *Service) blockText(ctx context.Context, t tables.Table) string {
	if t.WriteBlock == nil || t.WriteBlock.Reason != tables.WriteBlockConvert {
		return ""
	}
	c, err := s.load(ctx, s.o.Pool, t.WriteBlock.JobID, false)
	kind := "a time series"
	if err == nil && c.Direction == ToStandard {
		kind = "a standard table"
	}
	pct := 0
	if err == nil {
		pct = c.Percent
	}
	return fmt.Sprintf("This table is being converted to %s (%d percent done). Its records can be read; changes are possible again when the job ends.", kind, pct)
}
