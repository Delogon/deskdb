package manage

// M7-D14: retention of a time series table. "Keep records for n days" drops
// the partitions that lie entirely before the cutoff, for good, through
// partition.DropBefore. The audit event is written in the transaction that
// drops, before the drop, so a drop without its event cannot happen.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/partition"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
)

// Retention job names.
const (
	KindRetention     = "retention.run"
	HeavyRetention    = "retention.drop"
	retentionSchedule = "27 4 * * *"
	MaxRetentionDays  = 36500
)

// Retention sets and runs the retention of time series tables.
type Retention struct {
	o Options
}

// NewRetention returns the service.
func NewRetention(o Options) *Retention { return &Retention{o: o} }

func (r *Retention) now() time.Time {
	if r.o.Now != nil {
		return r.o.Now()
	}
	return time.Now()
}

// Preview is what a retention of Days would remove at the next run.
type Preview struct {
	Days             int        `json:"days"`
	Cutoff           time.Time  `json:"cutoff"`
	Partitions       int        `json:"partitions" doc:"Whole partitions that lie before the cutoff."`
	EstimatedRecords int64      `json:"estimatedRecords"`
	EstimatedBytes   int64      `json:"estimatedBytes"`
	From             *time.Time `json:"from,omitempty"`
	To               *time.Time `json:"to,omitempty"`
	PartitionWidth   string     `json:"partitionWidth" enum:"day,week,month,year" doc:"Records go when their whole partition has aged out: in whole days, weeks, months or years."`
}

func (r *Retention) preview(ctx context.Context, t tables.Table, days int) (Preview, error) {
	cutoff := r.now().UTC().Add(-time.Duration(days) * 24 * time.Hour)
	out := Preview{Days: days, Cutoff: cutoff, PartitionWidth: t.Storage.PartitionWidth}
	parts, err := r.o.Engine.List(ctx, SpecOf(t))
	if err != nil {
		return out, err
	}
	for _, p := range droppable(parts, cutoff) {
		out.Partitions++
		out.EstimatedRecords += p.Rows
		out.EstimatedBytes += p.Bytes
		from, to := p.From, p.To
		if out.From == nil || from.Before(*out.From) {
			out.From = &from
		}
		if out.To == nil || to.After(*out.To) {
			out.To = &to
		}
	}
	return out, nil
}

// droppable are the partitions that lie entirely before cutoff and have a
// closed start (an open start is never dropped).
func droppable(parts []partition.Partition, cutoff time.Time) []partition.Partition {
	var out []partition.Partition
	for _, p := range parts {
		if !p.From.IsZero() && !p.To.After(cutoff) {
			out = append(out, p)
		}
	}
	return out
}

// authorize checks the rights retention needs: it removes records for good
// and changes the table, so schema, delete and the base admin role (the
// level of the permanent deletion, as the purge of the trash), all of them,
// for a person's role and a token's capabilities; and, as a structural
// change, it is refused while rules or the personal data handling narrow the
// member.
func (r *Retention) authorize(ctx context.Context, actor auth.Actor, tableID uuid.UUID, write bool) (tables.Table, error) {
	t, err := r.o.Tables.Get(ctx, actor, tableID, authz.ActionRead)
	if err != nil {
		return t, err
	}
	if write {
		if t, err = r.o.Tables.GetForRewrite(ctx, actor, tableID,
			authz.ActionSchemaEdit, authz.ActionRecordDelete, authz.ActionSchemaDelete, authz.ActionTrashPurge); err != nil {
			return t, err
		}
	}
	if !t.IsTimeSeries() {
		return t, kernel.Invalid("Retention is a setting of time series tables.")
	}
	return t, nil
}

// Get returns the current setting and what the next run removes.
func (r *Retention) Get(ctx context.Context, actor auth.Actor, tableID uuid.UUID) (days *int, next *Preview, t tables.Table, err error) {
	if t, err = r.authorize(ctx, actor, tableID, false); err != nil {
		return
	}
	days = t.Storage.RetentionDays
	if days != nil {
		var p Preview
		if p, err = r.preview(ctx, t, *days); err == nil {
			next = &p
		}
	}
	return
}

// PreviewDays shows what a retention of days would remove.
func (r *Retention) PreviewDays(ctx context.Context, actor auth.Actor, tableID uuid.UUID, days int) (Preview, error) {
	t, err := r.authorize(ctx, actor, tableID, false)
	if err != nil {
		return Preview{}, err
	}
	if days < 1 || days > MaxRetentionDays {
		return Preview{}, kernel.Invalid(fmt.Sprintf("Keep records for between 1 and %d days.", MaxRetentionDays))
	}
	return r.preview(ctx, t, days)
}

// Set changes the retention. A number needs the table's name typed as the
// confirmation; nil (keep forever) needs none, since it removes nothing.
func (r *Retention) Set(ctx context.Context, actor auth.Actor, tableID uuid.UUID, days *int, confirm string) (tables.Table, error) {
	t, err := r.authorize(ctx, actor, tableID, true)
	if err != nil {
		return t, err
	}
	var est Preview
	if days != nil {
		if *days < 1 || *days > MaxRetentionDays {
			return t, kernel.Invalid(fmt.Sprintf("Keep records for between 1 and %d days.", MaxRetentionDays))
		}
		if strings.TrimSpace(confirm) != t.Name {
			return t, kernel.Invalid("Type the name of the table to confirm. Records that age out are removed for good: not into the trash, not undoable, and they stay in backups and snapshots only until those expire.")
		}
		if est, err = r.preview(ctx, t, *days); err != nil {
			return t, err
		}
	}
	err = pgx.BeginFunc(ctx, r.o.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE deskdb.tables SET retention_days = $2 WHERE id = $1`, tableID, days); err != nil {
			return fmt.Errorf("retention: set: %w", err)
		}
		d := map[string]any{"baseId": t.BaseID, "days": days, "previousDays": t.Storage.RetentionDays}
		if days != nil {
			d["estimatedRecords"], d["from"], d["to"] = est.EstimatedRecords, est.From, est.To
		}
		if err := audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: audit.TableRetentionSet,
			ObjectType: "table", ObjectID: tableID.String(), Details: d,
		}); err != nil {
			return err
		}
		return outbox.Add(ctx, tx, outbox.Event{WorkspaceID: t.WorkspaceID, Topic: outbox.TopicBase, Key: t.BaseID, Name: outbox.EventBaseChanged})
	})
	if err != nil {
		return t, err
	}
	return r.o.Tables.Load(ctx, tableID)
}

// RegisterJobs adds the daily job. Call it while the app is built.
func (r *Retention) RegisterJobs(q *jobs.Queue) error {
	k := jobs.Register(q, KindRetention, jobs.KindOptions{MaxAttempts: 3, Timeout: 6 * time.Hour, MaxConcurrent: 1},
		func(ctx context.Context, _ jobs.Job[struct{}]) error { return r.Run(ctx) })
	// The finding on skipped runs goes with the job that records them.
	tablehealth.Register(r.SkippedSource())
	return k.Every("retention-daily", retentionSchedule, struct{}{})
}

// Skip is why a table was left alone in a run.
type Skip struct {
	TableID uuid.UUID
	Reason  string
}

// Run applies the retention of every time series that has one.
func (r *Retention) Run(ctx context.Context) error {
	_, err := r.RunAll(ctx)
	return err
}

// RunAll is Run, also reporting the tables it skipped.
func (r *Retention) RunAll(ctx context.Context) ([]Skip, error) {
	rows, err := r.o.Pool.Query(ctx, `
		SELECT t.id FROM deskdb.tables t JOIN deskdb.bases b ON b.id = t.base_id
		WHERE t.storage_kind = '`+string(tables.StorageTimeSeries)+`' AND t.retention_days IS NOT NULL AND t.deleted_at IS NULL AND b.deleted_at IS NULL
		ORDER BY t.id`)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, err
	}
	var skips []Skip
	var first error
	for _, id := range ids {
		t, err := r.o.Tables.Load(ctx, id)
		if err != nil {
			continue
		}
		t = t.Unrestricted()
		run := func(ctx context.Context, p jobs.Progress) error {
			reason, err := r.runTable(ctx, t, p)
			if reason != "" {
				skips = append(skips, Skip{TableID: id, Reason: reason})
				noteSkip(p, reason)
			}
			return err
		}
		if r.o.Heavy != nil {
			base, tid := t.BaseID, t.ID
			err = r.o.Heavy.Heavy(ctx, jobs.HeavyJob{Kind: HeavyRetention, BaseID: &base, TableID: &tid, Run: run})
		} else {
			err = run(ctx, nil)
		}
		if err != nil && first == nil {
			first = err
		}
	}
	return skips, first
}

// runTable drops what a table's retention has outlived, or says why it did
// not.
func (r *Retention) runTable(ctx context.Context, t tables.Table, p jobs.Progress) (string, error) {
	t, err := r.o.Tables.Load(ctx, t.ID) // the setting as it is now
	if err != nil || t.Storage.RetentionDays == nil {
		return "", nil
	}
	t = t.Unrestricted()
	if t.WriteBlock != nil {
		return "the table is being converted", nil
	}
	var busy bool
	if err := r.o.Pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM deskdb.heavy_jobs WHERE table_id = $1 AND state IN ('queued', 'running')
			AND kind IN ('table.convert', 'embedding.backfill', 'index.build'))`, t.ID).Scan(&busy); err != nil {
		return "", err
	}
	if busy {
		return "the table is being converted or backfilled", nil
	}
	cutoff := r.now().UTC().Add(-time.Duration(*t.Storage.RetentionDays) * 24 * time.Hour)
	spec := SpecOf(t)
	parts, err := r.o.Engine.List(ctx, spec)
	if err != nil {
		return "", err
	}
	drop := droppable(parts, cutoff)
	if len(drop) == 0 {
		return "", nil
	}
	var upTo time.Time
	for _, d := range drop {
		upTo = maxTime(upTo, d.To)
	}
	var pending bool
	if err := r.o.Pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM deskdb.summary_dirty d JOIN deskdb.summaries s ON s.table_id = d.summary_id
			JOIN deskdb.tables st ON st.id = s.table_id
			WHERE s.source_id = $1 AND st.deleted_at IS NULL AND d.from_ts < $2)`, t.ID, upTo).Scan(&pending); err != nil {
		return "", err
	}
	if pending {
		return "a summary still has to be computed for the range", nil
	}
	if p != nil {
		if err := p.Checkpoint(ctx); err != nil {
			return "", err
		}
		p.Set(0, int64(len(drop)), "dropping")
	}
	err = pgx.BeginFunc(ctx, r.o.Pool, func(tx pgx.Tx) error {
		// Lock and count what goes, then write the event, then drop. The lock
		// of the base comes first, as for every change of its tables. The locks
		// of the partitions keep writers out and let readers go on: a reader
		// has the parent first, which only the drop takes, before it takes a
		// partition for itself.
		if err := db.LockBaseSchema(ctx, tx, t.BaseID); err != nil {
			return err
		}
		if err := db.SetBasesRole(ctx, tx); err != nil {
			return err
		}
		var records int64
		names := make([]string, 0, len(drop))
		if err := r.o.Tables.WhenFree(ctx, tx, t.BaseID, func(tx pgx.Tx) error {
			for _, d := range drop {
				if _, err := tx.Exec(ctx, "LOCK TABLE "+sqlbuilder.Ident(t.SchemaName, d.Name)+" IN EXCLUSIVE MODE"); err != nil {
					return fmt.Errorf("retention: lock %s: %w", d.Name, err)
				}
			}
			return nil
		}); err != nil {
			return err
		}
		for _, d := range drop {
			qn := sqlbuilder.Ident(t.SchemaName, d.Name)
			var n int64
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+qn).Scan(&n); err != nil {
				return fmt.Errorf("retention: count %s: %w", d.Name, err)
			}
			records += n
			names = append(names, d.Name)
		}
		if err := db.ResetRole(ctx, tx); err != nil {
			return err
		}
		from := drop[0].From
		gone, err := dropSideRows(ctx, tx, t.ID, drop)
		if err != nil {
			return err
		}
		if err := audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &t.WorkspaceID, Action: audit.TableRetentionDropped,
			ObjectType: "table", ObjectID: t.ID.String(),
			Details: map[string]any{
				"baseId": t.BaseID, "days": *t.Storage.RetentionDays, "cutoff": cutoff, "records": records,
				"from": from, "to": upTo, "partitions": names,
				"comments": gone.comments, "history": gone.history, "notifications": gone.notifications, "trash": gone.trash,
			},
		}); err != nil {
			return err
		}
		var dropped []partition.Partition
		if err := r.o.Tables.WhenFree(ctx, tx, t.BaseID, func(tx pgx.Tx) error {
			var err error
			dropped, err = r.o.Engine.DropBeforeTx(ctx, tx, spec, cutoff)
			return err
		}); err != nil {
			return err
		}
		if len(dropped) != len(drop) {
			return fmt.Errorf("retention: the partitions changed while the event was written (%d, expected %d); trying again later", len(dropped), len(drop))
		}
		// Summaries keep what they have for the dropped range.
		rows, err := tx.Query(ctx, `SELECT table_id, bucket FROM deskdb.summaries WHERE source_id = $1`, t.ID)
		if err != nil {
			return err
		}
		type sb struct {
			id     uuid.UUID
			bucket string
		}
		list, err := pgx.CollectRows(rows, func(rw pgx.CollectableRow) (sb, error) {
			var x sb
			return x, rw.Scan(&x.id, &x.bucket)
		})
		if err != nil {
			return err
		}
		for _, x := range list {
			frozen := ceilBucket(x.bucket, upTo)
			if _, err := tx.Exec(ctx, `UPDATE deskdb.summaries SET frozen_before = greatest(frozen_before, $2) WHERE table_id = $1`, x.id, frozen); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM deskdb.summary_dirty WHERE summary_id = $1 AND to_ts <= $2`, x.id, frozen); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE deskdb.summary_dirty SET from_ts = $2 WHERE summary_id = $1 AND from_ts < $2`, x.id, frozen); err != nil {
				return err
			}
		}
		if err := outbox.Add(ctx, tx, outbox.Event{WorkspaceID: t.WorkspaceID, Topic: outbox.TopicBase, Key: t.BaseID, Name: outbox.EventBaseChanged}); err != nil {
			return err
		}
		return outbox.InvalidateTableData(ctx, tx, t.WorkspaceID, t.BaseID, t.ID)
	})
	if err != nil {
		return "", err
	}
	if r.o.Log != nil {
		r.o.Log.Info("retention removed partitions", "table", t.ID, "partitions", len(drop))
	}
	return "", nil
}

// sideRows counts what retention took along with the readings it dropped.
type sideRows struct{ comments, history, notifications, trash int64 }

// dropSideRows deletes, in the drop's transaction, what hangs on the dropped
// readings by id and would otherwise outlive them: their comments, their
// per-record history, the notifications that point at them and their trash
// entries. A reading's id starts with its time, so the dropped partitions'
// time ranges name the ids. (Files of comments stay in the storage, as they
// do when a record is purged from the trash.)
func dropSideRows(ctx context.Context, tx pgx.Tx, tableID uuid.UUID, drop []partition.Partition) (sideRows, error) {
	froms := make([]time.Time, len(drop))
	tos := make([]time.Time, len(drop))
	for i, d := range drop {
		froms[i], tos[i] = d.From, d.To
	}
	const ranges = ` AND EXISTS (SELECT 1 FROM unnest($2::timestamptz[], $3::timestamptz[]) AS r(f, t)
		WHERE %s >= deskdb.uuidv7_floor(r.f) AND %s < deskdb.uuidv7_floor(r.t))`
	var out sideRows
	for _, q := range []struct {
		into *int64
		sql  string
		col  string
	}{
		{&out.comments, `DELETE FROM deskdb.record_comments WHERE table_id = $1`, "record_id"},
		{&out.history, `DELETE FROM deskdb.record_history WHERE table_id = $1`, "record_id"},
		{&out.notifications, `DELETE FROM deskdb.notifications WHERE table_id = $1 AND record_id IS NOT NULL`, "record_id"},
		{&out.trash, `DELETE FROM deskdb.trash WHERE kind = 'record' AND parent_id = $1`, "object_id"},
	} {
		tag, err := tx.Exec(ctx, q.sql+fmt.Sprintf(ranges, q.col, q.col), tableID, froms, tos)
		if err != nil {
			return out, fmt.Errorf("retention: remove what hangs on dropped readings: %w", err)
		}
		*q.into = tag.RowsAffected()
	}
	return out, nil
}

// SetClock replaces the clock (tests).
func (r *Retention) SetClock(now func() time.Time) { r.o.Now = now }

// SetClock replaces the clock (tests).
func (s *Summaries) SetClock(now func() time.Time) { s.o.Now = now }
