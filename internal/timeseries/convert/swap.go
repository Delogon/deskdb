package convert

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/advisor"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/timeseries/manage"
)

// IndexAsk is a managed index the swap asks for again on the new table.
type IndexAsk struct {
	FieldIDs   []uuid.UUID `json:"fieldIds"`
	Directions []string    `json:"directions,omitempty"`
	WithID     bool        `json:"withId,omitempty"`
	By         *uuid.UUID  `json:"by,omitempty"`
	Reason     string      `json:"reason,omitempty"`
}

// swapResult is what the swap stores in the conversion's result.
type swapResult struct {
	ConversionResult
	Ask []IndexAsk `json:"ask,omitempty"`
}

// Rekeyed lists what refers to a record id and is re-keyed by the swap of a
// conversion to a time series, as "table.column". The schema scan of the
// integration tests checks every such column of the deskdb schema against
// this list and Ignored.
var Rekeyed = []string{
	"record_comments.record_id", "notifications.record_id", "record_history.record_id", "trash.object_id",
}

// Ignored lists the columns that name a record and are not re-keyed, with
// the reason.
var Ignored = map[string]string{
	"links.source_record_id":           "a link field of the table is a blocker",
	"links.target_record_id":           "a link field pointing at the table is a blocker",
	"field_conversion_dirty.record_id": "a running field conversion of the table is a blocker",
}

// swapWithRetry runs the swap; a failure changes nothing, so it is tried
// once more before the conversion is cancelled.
func (s *Service) swapWithRetry(ctx context.Context, c Conversion) error {
	err := s.swap(ctx, c)
	var perm permanentError
	if err == nil || errors.As(err, &perm) || errors.Is(err, jobs.ErrCancelled) || ctx.Err() != nil {
		return err
	}
	s.o.Log.Warn("convert: the swap failed; trying once more", "conversion", c.ID, "err", err)
	if err := s.swap(ctx, c); err != nil {
		if errors.As(err, &perm) || errors.Is(err, jobs.ErrCancelled) || ctx.Err() != nil {
			return err
		}
		s.o.Log.Error("convert: the swap failed again", "conversion", c.ID, "err", err)
		return permanent("The tables could not be swapped: %s. Nothing was converted.", errorText(err))
	}
	return nil
}

// swap exchanges the physical tables in one transaction: the re-keying first,
// then the metadata. It locks the conversion's row, so that a cancel either
// comes first and stops it, or comes after and finds it done.
func (s *Service) swap(ctx context.Context, c Conversion) error {
	return pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL statement_timeout = 0; SET LOCAL lock_timeout = '60s'`); err != nil {
			return err
		}
		cur, err := s.load(ctx, tx, c.ID, true)
		if err != nil {
			return err
		}
		if cur.CancelRequested {
			return jobs.ErrCancelled
		}
		if cur.Phase != PhaseVerify {
			return nil
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "base:"+c.baseID.String()); err != nil {
			return err
		}
		t, err := s.o.Tables.LoadWithSchemaLock(ctx, tx, c.TableID)
		if err != nil {
			return permanent("The table is gone or in the trash.")
		}
		if t.WriteBlock == nil || t.WriteBlock.JobID != c.ID || t.PhysicalName != c.oldPhysical {
			// A restore lifted the block, or replaced the table: what was
			// copied may be stale.
			return permanent("The table was changed by something else during the conversion (a restore?). Nothing was converted.")
		}
		// Nothing may have reached the old table since the block: a record
		// written there now would be dropped with it by the cleanup.
		old := pgx.Identifier{t.SchemaName, t.PhysicalName}.Sanitize()
		if _, err := tx.Exec(ctx, `LOCK TABLE `+old+` IN SHARE MODE`); err != nil {
			return err
		}
		var now int64
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+old).Scan(&now); err != nil {
			return err
		}
		if now != c.Total {
			return permanent("The table was changed during the conversion (%d records against %d). Nothing was converted.", now, c.Total)
		}
		if err := s.o.Tables.BeforeStorageChange(ctx, tx, t.BaseID); err != nil {
			return err
		}
		res := swapResult{}
		details := map[string]any{"conversionId": c.ID, "direction": c.Direction, "records": c.Total,
			"oldPhysical": c.oldPhysical, "newPhysical": c.newPhysical}
		if c.Direction == ToTimeSeries {
			counts, err := rekey(ctx, tx, t, mapName(c.newPhysical))
			if err != nil {
				return err
			}
			details["rekeyed"] = counts
			details["timeFieldId"] = c.TimeFieldID
			details["width"] = c.Width
			if _, err := tx.Exec(ctx, `
				UPDATE deskdb.tables SET physical_name = $2, storage_kind = 'time_series', time_field_id = $3,
					series_field_ids = $4, partition_width = $5, history_per_record = $6, dedupe = false, write_block = NULL
				WHERE id = $1`, t.ID, c.newPhysical, c.TimeFieldID, nonNil(c.series), c.Width, c.historyPerRecord); err != nil {
				return fmt.Errorf("convert: store the storage: %w", err)
			}
			if _, err := tx.Exec(ctx, `UPDATE deskdb.fields SET is_required = true WHERE id = $1`, *c.TimeFieldID); err != nil {
				return err
			}
			if res.Views, err = viewNotes(ctx, tx, t.ID, c.series); err != nil {
				return err
			}
		} else {
			if _, err := tx.Exec(ctx, `
				UPDATE deskdb.tables SET physical_name = $2, storage_kind = 'standard', time_field_id = NULL,
					series_field_ids = '{}', partition_width = NULL, history_per_record = true, dedupe = false,
					retention_days = NULL, write_block = NULL
				WHERE id = $1`, t.ID, c.newPhysical); err != nil {
				return fmt.Errorf("convert: store the storage: %w", err)
			}
		}
		nw := pgx.Identifier{t.SchemaName, c.newPhysical}.Sanitize()
		if err := db.ExecAsBases(ctx, tx,
			`CREATE TRIGGER touch_updated BEFORE UPDATE ON `+nw+` FOR EACH ROW EXECUTE FUNCTION deskdb.touch_updated()`,
			`COMMENT ON TABLE `+nw+` IS NULL`); err != nil {
			return fmt.Errorf("convert: add the trigger: %w", err)
		}
		// The managed indexes went with the old table; they are asked for again.
		if res.Ask, err = indexAsks(ctx, tx, t); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.managed_indexes WHERE table_id = $1`, t.ID); err != nil {
			return err
		}
		if c.Direction == ToTimeSeries {
			for _, id := range c.series {
				res.Ask = append(res.Ask, IndexAsk{FieldIDs: []uuid.UUID{id}, WithID: true, Reason: manage.IndexReason})
			}
		}
		res.Indexes = len(res.Ask)
		raw, err := json.Marshal(res)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.table_conversions SET phase = 'swapped', result = $2, updated_at = now() WHERE id = $1`,
			c.ID, raw); err != nil {
			return err
		}
		if err := audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &c.workspaceID, ActorID: c.StartedBy, Action: audit.TableConverted,
			ObjectType: "table", ObjectID: t.ID.String(), Details: details,
		}); err != nil {
			return err
		}
		return s.announce(ctx, tx, c)
	})
}

func nonNil(ids []uuid.UUID) []uuid.UUID {
	if ids == nil {
		return []uuid.UUID{}
	}
	return ids
}

// rekey gives everything that names a record of the table by its id the new
// id, through the mapping: comments, notifications, the record history (and
// through it the change sets and undo) and the record trash. It returns the
// counts.
func rekey(ctx context.Context, tx pgx.Tx, t tables.Table, mapping string) (map[string]int64, error) {
	m := pgx.Identifier{t.SchemaName, mapping}.Sanitize()
	stmts := []struct{ name, sql string }{
		{"comments", `UPDATE deskdb.record_comments x SET record_id = m.new FROM ` + m + ` m WHERE x.table_id = $1 AND x.record_id = m.old`},
		{"notifications", `UPDATE deskdb.notifications x SET record_id = m.new FROM ` + m + ` m WHERE x.table_id = $1 AND x.record_id = m.old`},
		{"history", `UPDATE deskdb.record_history x SET record_id = m.new FROM ` + m + ` m WHERE x.table_id = $1 AND x.record_id = m.old`},
		{"trash", `UPDATE deskdb.trash x SET object_id = m.new FROM ` + m + ` m WHERE x.kind = 'record' AND x.parent_id = $1 AND x.object_id = m.old`},
	}
	out := map[string]int64{}
	for _, st := range stmts {
		tag, err := tx.Exec(ctx, st.sql, t.ID)
		if err != nil {
			return nil, fmt.Errorf("convert: re-key the %s: %w", st.name, err)
		}
		out[st.name] = tag.RowsAffected()
	}
	return out, nil
}

// viewNotes lists the views a time series cannot show as before: a kanban
// is only possible on a series field.
func viewNotes(ctx context.Context, tx pgx.Tx, tableID uuid.UUID, series []uuid.UUID) ([]ConversionViewNote, error) {
	rows, err := tx.Query(ctx, `SELECT id, name, kind, coalesce(config->>'stackFieldId', '') FROM deskdb.views
		WHERE table_id = $1 AND deleted_at IS NULL AND kind IN ('kanban', 'tree', 'network') ORDER BY name`, tableID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ConversionViewNote
	for rows.Next() {
		var v ConversionViewNote
		var stack string
		if err := rows.Scan(&v.ID, &v.Name, &v.Kind, &stack); err != nil {
			return nil, err
		}
		if v.Kind == "kanban" {
			ok := false
			for _, id := range series {
				ok = ok || id.String() == stack
			}
			if ok {
				continue
			}
			v.Reason = "A kanban of a time series groups by a series field only."
		} else {
			v.Reason = "A time series has no links to draw."
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

var indexColumn = regexp.MustCompile(`("(?:[^"]|"")+"|[a-z_][a-z0-9_]*) (ASC|DESC)`)

// indexAsks reads the B-tree indexes the advisor manages on the table, to
// ask for them again on the new table. Full-text indexes are asked for again
// by search's own job.
func indexAsks(ctx context.Context, tx pgx.Tx, t tables.Table) ([]IndexAsk, error) {
	rows, err := tx.Query(ctx, `SELECT field_ids, definition, created_by, reason FROM deskdb.managed_indexes
		WHERE table_id = $1 AND kind = 'btree' AND state IN ('ready', 'building') ORDER BY created_at`, t.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := t.Unrestricted()
	var out []IndexAsk
	for rows.Next() {
		var a IndexAsk
		var def string
		if err := rows.Scan(&a.FieldIDs, &def, &a.By, &a.Reason); err != nil {
			return nil, err
		}
		dirs := map[string]string{}
		if i := strings.LastIndex(def, "("); i >= 0 {
			for _, m := range indexColumn.FindAllStringSubmatch(def[i:], -1) {
				dirs[strings.Trim(m[1], `"`)] = strings.ToLower(m[2])
			}
		}
		for _, id := range a.FieldIDs {
			dir := "asc"
			if f, ok := all.Field(id); ok && dirs[f.PhysicalName] != "" {
				dir = dirs[f.PhysicalName]
			}
			a.Directions = append(a.Directions, dir)
		}
		_, a.WithID = dirs["id"]
		out = append(out, a)
	}
	return out, rows.Err()
}

// announce tells open clients that the table's structure and views changed.
func (s *Service) announce(ctx context.Context, tx pgx.Tx, c Conversion) error {
	for _, name := range []string{outbox.EventSchemaChanged, outbox.EventViewsChanged} {
		if err := outbox.Add(ctx, tx, outbox.Event{WorkspaceID: c.workspaceID, Topic: outbox.TopicTable, Key: c.TableID, Name: name}); err != nil {
			return err
		}
	}
	return outbox.Add(ctx, tx, outbox.Event{WorkspaceID: c.workspaceID, Topic: outbox.TopicBase, Key: c.baseID, Name: outbox.EventBaseChanged})
}

func (s *Service) auditCancelled(ctx context.Context, tx pgx.Tx, c Conversion, why string) error {
	return audit.Add(ctx, tx, audit.Entry{
		WorkspaceID: &c.workspaceID, Action: audit.TableConversionCancelled,
		ObjectType: "table", ObjectID: c.TableID.String(),
		Details: map[string]any{"conversionId": c.ID, "direction": c.Direction, "phase": c.Phase, "copied": c.Copied, "reason": why},
	})
}

// cleanup ends a swapped conversion: the old physical table and the mapping
// are dropped, the partitions around now made, the managed indexes asked for
// again and the starter told. Every step may run again after a crash.
func (s *Service) cleanup(ctx context.Context, c Conversion) error {
	schema := s.schemaOf(ctx, c)
	if schema == "" {
		return errors.New("convert: the base is gone")
	}
	// The old table may still be read by a request that loaded the table
	// before the swap; the drop waits for it, a while. A table that a table
	// of DeskDB names again (an in-place restore of a snapshot taken before
	// the swap) is kept.
	for attempt := 0; ; attempt++ {
		err := pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '10s'`); err != nil {
				return err
			}
			stmts := []string{`DROP TABLE IF EXISTS ` + pgx.Identifier{schema, mapName(c.newPhysical)}.Sanitize()}
			var used bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.tables WHERE base_id = $1 AND physical_name = $2)`,
				c.baseID, c.oldPhysical).Scan(&used); err != nil {
				return err
			}
			if used {
				s.o.Log.Warn("convert: the old table is in use again; it is kept", "conversion", c.ID, "table", c.TableID)
			} else {
				stmts = append(stmts, `DROP TABLE IF EXISTS `+pgx.Identifier{schema, c.oldPhysical}.Sanitize())
			}
			return db.ExecAsBases(ctx, tx, stmts...)
		})
		if err == nil {
			break
		}
		if attempt >= 5 || ctx.Err() != nil {
			return fmt.Errorf("convert: drop the old table: %w", err)
		}
		time.Sleep(time.Second)
	}
	t, err := s.o.Tables.Load(ctx, c.TableID)
	if err == nil {
		if s.o.Series != nil {
			s.o.Series.Forget(t.ID)
			if t.IsTimeSeries() {
				if err := s.o.Series.EnsureAround(ctx, t); err != nil {
					s.o.Log.Warn("convert: make the partitions around now", "table", t.ID, "err", err)
				}
			}
		}
		var raw []byte
		var res swapResult
		if err := s.o.Pool.QueryRow(ctx, `SELECT result FROM deskdb.table_conversions WHERE id = $1`, c.ID).Scan(&raw); err == nil {
			_ = json.Unmarshal(raw, &res)
		}
		if s.o.Advisor != nil {
			all := t.Unrestricted()
			for _, a := range res.Ask {
				reason := a.Reason
				if reason == "" {
					reason = "asked again after the table was converted"
				}
				spec := advisor.IndexSpec{Table: all, Kind: advisor.KindBTree, FieldIDs: a.FieldIDs, Directions: a.Directions,
					WithID: a.WithID, By: a.By, Reason: reason}
				if _, err := s.o.Advisor.Ensure(ctx, spec); err != nil {
					s.o.Log.Warn("convert: ask for an index again", "table", t.ID, "err", err)
				}
			}
		}
	}
	return pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
		cur, err := s.load(ctx, tx, c.ID, true)
		if err != nil || cur.Phase != PhaseSwapped {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.table_conversions SET phase = 'done', finished_at = now(), updated_at = now() WHERE id = $1`, c.ID); err != nil {
			return err
		}
		if cur.StartedBy == nil {
			return nil
		}
		kind := "a time series"
		if cur.Direction == ToStandard {
			kind = "a standard table"
		}
		excerpt := fmt.Sprintf("%d records were converted. The table can be edited again.", cur.Total)
		if len(cur.Result.Views) > 0 {
			names := make([]string, len(cur.Result.Views))
			for i, v := range cur.Result.Views {
				names[i] = v.Name
			}
			excerpt += " These views need a look: " + strings.Join(names, ", ") + "."
		}
		return s.notify(ctx, tx, Notice{Recipient: *cur.StartedBy, WorkspaceID: cur.workspaceID, TableID: cur.TableID,
			Title: s.tableName(ctx, tx, cur.TableID) + " is now " + kind, Excerpt: excerpt})
	})
}

// sweepMargin is how long a conversion may go without its job before the
// sweep ends it.
const sweepMargin = 5 * time.Minute

// Sweep ends the conversions whose queue job is gone (dead, or removed) and
// lifts the write blocks that no live conversion holds: after a crash, the
// conversion is resumed by its job when the job is still there, and cancelled
// cleanly (or, after the swap, finished) otherwise. The app runs it at start
// and every ten minutes.
func (s *Service) Sweep(ctx context.Context) error { return s.SweepOlderThan(ctx, sweepMargin) }

// SweepOlderThan is Sweep for the conversions unchanged for margin.
func (s *Service) SweepOlderThan(ctx context.Context, margin time.Duration) error {
	rows, err := s.o.Pool.Query(ctx, `SELECT `+conversionColumns+` FROM deskdb.table_conversions c
		WHERE phase NOT IN ('done', 'cancelled', 'failed') AND updated_at < now() - $1::interval
		  AND NOT EXISTS (SELECT 1 FROM deskdb.jobs j WHERE j.kind = $2 AND j.payload->>'conversionId' = c.id::text
		                  AND j.state IN ('queued', 'running', 'failed'))
		  AND NOT EXISTS (SELECT 1 FROM deskdb.heavy_jobs h WHERE h.kind = $3 AND h.table_id = c.table_id
		                  AND h.state IN ('queued', 'running'))`,
		fmt.Sprintf("%d seconds", int64(margin.Seconds())), JobKind, heavyKind)
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Conversion, error) { return scanConversion(r) })
	if err != nil {
		return err
	}
	var first error
	for _, c := range list {
		if c.Phase == PhaseSwapped {
			err = s.cleanup(ctx, c)
		} else {
			err = s.abort(ctx, c.ID, PhaseCancelled,
				"The conversion was interrupted and its job is gone, so it was cancelled. The table is unchanged.", true)
		}
		if err != nil && first == nil {
			first = err
		}
	}
	// A block whose conversion is not here (a restore from another instance)
	// or has ended.
	if _, err := s.o.Pool.Exec(ctx, `UPDATE deskdb.tables t SET write_block = NULL
		WHERE t.write_block->>'reason' = 'convert'
		  AND NOT EXISTS (SELECT 1 FROM deskdb.table_conversions c
		                  WHERE c.id::text = t.write_block->>'jobId' AND c.phase NOT IN ('done', 'cancelled', 'failed'))`); err != nil && first == nil {
		first = err
	}
	return first
}
