package snapshots

import (
	"context"
	"fmt"
	"os"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
)

// The fork restores the snapshot's archive as a new base (backup.ForkOptions):
// every id is new, the base's tables, fields, formulas, links, views, forms
// and automations (switched off) and its records and attachment files are
// copied; members, permissions, share links, comments, history and webhooks
// are not. The new base has no explicit members: the workspace roles apply, so
// its owner is whoever owns the workspace. See docs/SNAPSHOTS.md for why this
// is not the template export.
func (s *Service) runFork(ctx context.Context, runID uuid.UUID) (err error) {
	run, ws, author, err := s.loadRun(ctx, runID)
	if err != nil {
		return jobs.Permanent(err)
	}
	if run.State == "done" || run.State == "failed" || run.SnapshotID == nil {
		return nil
	}
	defer func() {
		if err != nil {
			s.failRun(runID, err)
			err = jobs.Permanent(err)
		}
	}()
	var target uuid.UUID
	var name string
	if err := s.pool.QueryRow(ctx, `SELECT target_workspace_id, new_name FROM deskdb.snapshot_runs WHERE id = $1`, runID).Scan(&target, &name); err != nil {
		return err
	}
	sn, _, err := s.loadSnapshot(ctx, s.pool, *run.SnapshotID)
	if err != nil {
		return err
	}
	s.progress(ctx, runID, "Reading the snapshot", 3)
	f, err := s.download(ctx, storageKey(ws, sn.ID))
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()); _ = f.Close() }()

	var schema string
	for range 5 {
		suffix, err := kernel.NewShortID(10)
		if err != nil {
			return err
		}
		var taken bool
		if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.bases WHERE schema_name = $1) OR EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)`, "b_"+suffix).Scan(&taken); err != nil {
			return err
		}
		if !taken {
			schema = "b_" + suffix
			break
		}
	}
	if schema == "" {
		return fmt.Errorf("could not find a free schema name for the new base")
	}

	e := s.engine
	opts := backup.RestoreOptions{Fork: &backup.ForkOptions{Workspace: target}, TargetSchema: schema, Actor: author}
	plan, err := e.Preflight(ctx, f, opts)
	if err != nil {
		return err
	}
	if s.limits != nil && plan.AttachmentBytes > 0 {
		if err := s.limits.CheckAttachment(ctx, target, plan.AttachmentBytes); err != nil {
			return err
		}
	}
	opts.Plan = plan
	opts.Progress = s.throttled(ctx, runID, "Creating the new base", 10, 95)
	var newBase uuid.UUID
	opts.PostLoad = func(ctx context.Context, tx pgx.Tx, info backup.LoadInfo) error {
		newBase = info.BaseID
		if s.limits != nil {
			if err := s.limits.CheckNewBase(ctx, tx, target); err != nil {
				return err
			}
		}
		// The copy is a new base: its name, its age, no restore marker, the
		// personal views and draft pages of other people left behind and
		// automations off.
		if _, err := tx.Exec(ctx, `UPDATE deskdb.bases SET name = $2, created_at = now(), updated_at = now(),
			restore_started_at = NULL, deleted_at = NULL, deleted_by = NULL WHERE id = $1`, info.BaseID, name); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.views WHERE owner_user_id IS NOT NULL
			AND owner_user_id IS DISTINCT FROM $2 AND table_id IN (SELECT id FROM deskdb.tables WHERE base_id = $1)`, info.BaseID, author); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.pages WHERE base_id = $1 AND access = 'draft'
			AND created_by IS DISTINCT FROM $2`, info.BaseID, author); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.automations SET enabled = false WHERE base_id = $1`, info.BaseID); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &target, ActorID: author, Action: audit.SnapshotFork, ObjectType: "base", ObjectID: info.BaseID.String(),
			Details: map[string]any{"snapshotId": sn.ID, "sourceBaseId": run.BaseID, "name": name},
		}); err != nil {
			return err
		}
		return outbox.Add(ctx, tx, outbox.Event{WorkspaceID: target, Topic: outbox.TopicWorkspace, Key: target, Name: outbox.EventWorkspaceChanged})
	}
	res, err := e.Restore(ctx, f, opts)
	if err != nil {
		return err
	}
	// On S3 the archive names the objects without holding them: the new base
	// gets copies of its own.
	for _, c := range res.CopyFiles {
		if err := s.files.CopyBlob(ctx, c.From, c.To, "application/octet-stream"); err != nil {
			s.log.Warn("snapshots: copy attachment object for a fork", "from", c.From, "err", err)
		}
	}
	if _, err := s.pool.Exec(ctx, `UPDATE deskdb.snapshot_runs SET result_base_id = $2 WHERE id = $1`, runID, newBase); err != nil {
		return err
	}
	s.finishRun(ctx, runID)
	return nil
}
