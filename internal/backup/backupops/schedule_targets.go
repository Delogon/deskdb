package backupops

// Further backup targets (M5-S07): what the Backups section shows of the
// list in deskdb.backup_targets (destinations keeps the list), and how a run
// writes to every enabled target.
//
// The primary target stays in the backup settings (a directory, or one S3
// bucket; DESKDB_BACKUP_* can force it). A run streams to the primary target
// and to each enabled target of the list at once. The primary copy is what
// makes the run succeed; a failed further copy is recorded on the run
// (deskdb.backup_run_targets), shown in the history, and raises the
// "backup.offsite_failed" alert until a later run copies everywhere.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/kernel"
)

// BackupTarget is a further backup target as the admin panel shows it.
type BackupTarget struct {
	ID      uuid.UUID `json:"id"`
	Name    string    `json:"name"`
	Kind    string    `json:"kind" enum:"local,s3,sftp,webdav"`
	Enabled bool      `json:"enabled"`
	// Values holds the fields that are not secret.
	Values map[string]string `json:"values" nullable:"false"`
	// SecretsSet names the secret fields that have a value. The values are
	// never returned.
	SecretsSet []string  `json:"secretsSet" nullable:"false"`
	Location   string    `json:"location" doc:"Where archives go, for people. Never holds a secret."`
	CreatedAt  time.Time `json:"createdAt"`
	// The outcome of the latest run that tried this target.
	LastStatus    string     `json:"lastStatus,omitempty" enum:",succeeded,failed"`
	LastAt        *time.Time `json:"lastAt,omitempty"`
	LastError     string     `json:"lastError,omitempty"`
	LastSuccessAt *time.Time `json:"lastSuccessAt,omitempty"`
	Protection    string     `json:"protection,omitempty" enum:",unknown,none,versioning,object_lock,versioning_object_lock" doc:"S3: whether the bucket kept old versions or had Object Lock on at the latest successful copy."`
	// Problem is set when the stored credentials cannot be opened (the secret key changed).
	Problem string `json:"problem,omitempty"`
}

// Targets lists the further targets with the outcome of their latest copy.
func (s *Scheduler) Targets(ctx context.Context) ([]BackupTarget, error) {
	stored, err := s.dest.StoredTargets(ctx)
	if err != nil {
		return nil, err
	}
	out := []BackupTarget{}
	for _, t := range stored {
		bt := BackupTarget{
			ID: t.ID, Name: t.Name, Kind: t.Kind, Enabled: t.Enabled, Values: t.Values, SecretsSet: []string{}, CreatedAt: t.CreatedAt,
		}
		if bt.Values == nil {
			bt.Values = map[string]string{}
		}
		sec, err := s.dest.OpenSecrets(t)
		if err != nil {
			bt.Problem = err.Error()
		}
		for name := range sec {
			if sec[name] != "" {
				bt.SecretsSet = append(bt.SecretsSet, name)
			}
		}
		slices.Sort(bt.SecretsSet)
		if tg, err := s.dest.Build(ctx, t); err == nil {
			bt.Location = strings.TrimRight(tg.Location(""), "/")
		} else if bt.Problem == "" {
			bt.Problem = err.Error()
		}
		err = s.o.Pool.QueryRow(ctx, `
			SELECT status, finished_at, error, protection FROM deskdb.backup_run_targets
			WHERE target_id = $1 ORDER BY finished_at DESC, id DESC LIMIT 1`, t.ID).Scan(&bt.LastStatus, &bt.LastAt, &bt.LastError, &bt.Protection)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		err = s.o.Pool.QueryRow(ctx, `
			SELECT finished_at, protection FROM deskdb.backup_run_targets
			WHERE target_id = $1 AND status = 'succeeded' ORDER BY finished_at DESC, id DESC LIMIT 1`, t.ID).Scan(&bt.LastSuccessAt, &bt.Protection)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		out = append(out, bt)
	}
	return out, nil
}

// CreateTarget adds a target to the list.
func (s *Scheduler) CreateTarget(ctx context.Context, actor uuid.UUID, in destinations.BackupTargetInput) (BackupTarget, error) {
	id, err := s.dest.CreateTarget(ctx, actor, in)
	if err != nil {
		return BackupTarget{}, err
	}
	return s.targetByID(ctx, id)
}

// UpdateTarget changes a target. Secret fields the form leaves out keep their value.
func (s *Scheduler) UpdateTarget(ctx context.Context, actor, id uuid.UUID, in destinations.BackupTargetInput) (BackupTarget, error) {
	if err := s.dest.UpdateTarget(ctx, actor, id, in); err != nil {
		return BackupTarget{}, err
	}
	return s.targetByID(ctx, id)
}

// DeleteTarget removes a target from the list. Archives on it stay where they are.
func (s *Scheduler) DeleteTarget(ctx context.Context, actor, id uuid.UUID) error {
	if err := s.dest.DeleteTarget(ctx, actor, id); err != nil {
		return err
	}
	// A failure alert about a target that is gone has nothing left to say.
	s.settleOffsiteAlert(ctx)
	return nil
}

func (s *Scheduler) targetByID(ctx context.Context, id uuid.UUID) (BackupTarget, error) {
	all, err := s.Targets(ctx)
	if err != nil {
		return BackupTarget{}, err
	}
	for _, t := range all {
		if t.ID == id {
			return t, nil
		}
	}
	return BackupTarget{}, kernel.NotFound("backup target")
}

// ---- runs ----

// RunCopy is what a run did on one further target.
type RunCopy struct {
	TargetID   *uuid.UUID `json:"targetId,omitempty"`
	Label      string     `json:"label" doc:"The target's name when the run happened."`
	Kind       string     `json:"kind" enum:"local,s3,sftp,webdav"`
	Status     string     `json:"status" enum:"succeeded,failed"`
	Name       string     `json:"name,omitempty"`
	Location   string     `json:"location,omitempty"`
	SizeBytes  *int64     `json:"sizeBytes,omitempty"`
	SHA256     string     `json:"sha256,omitempty"`
	Error      string     `json:"error,omitempty"`
	Warning    string     `json:"warning,omitempty"`
	Protection string     `json:"protection,omitempty" enum:",unknown,none,versioning,object_lock,versioning_object_lock"`
	FinishedAt time.Time  `json:"finishedAt"`
	PrunedAt   *time.Time `json:"prunedAt,omitempty"`
	MissingAt  *time.Time `json:"missingAt,omitempty"`
	// Verify is what reading this copy back after the backup found (M5-S06).
	Verify *VerifyInfo `json:"verify,omitempty"`
}

// loadCopies fills Copies of the runs.
func (s *Scheduler) loadCopies(ctx context.Context, runs []BackupRun) error {
	if len(runs) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(runs))
	at := map[uuid.UUID]int{}
	for i := range runs {
		ids[i] = runs[i].ID
		at[runs[i].ID] = i
		runs[i].Copies = []RunCopy{}
	}
	rows, err := s.o.Pool.Query(ctx, `
		SELECT run_id, target_id, label, kind, status, name, location, size_bytes, sha256, error, warning, protection,
			finished_at, pruned_at, missing_at
		FROM deskdb.backup_run_targets WHERE run_id = ANY($1) ORDER BY finished_at, id`, ids)
	if err != nil {
		return fmt.Errorf("backup: list copies: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var run uuid.UUID
		var c RunCopy
		if err := rows.Scan(&run, &c.TargetID, &c.Label, &c.Kind, &c.Status, &c.Name, &c.Location, &c.SizeBytes, &c.SHA256,
			&c.Error, &c.Warning, &c.Protection, &c.FinishedAt, &c.PrunedAt, &c.MissingAt); err != nil {
			return fmt.Errorf("backup: read copy: %w", err)
		}
		runs[at[run]].Copies = append(runs[at[run]].Copies, c)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	return s.loadVerifications(ctx, runs) // M5-S06
}

// extra is a further target during one run.
type extra struct {
	row  destinations.Stored
	tg   targets.Target
	up   targets.Upload
	err  error // why the copy failed, nil while it is going well
	done bool  // committed or aborted
}

// openExtras starts an upload to every enabled further target. A target that
// cannot be reached is recorded as failed and left out of the run.
func (s *Scheduler) openExtras(ctx context.Context, name string) ([]*extra, error) {
	stored, err := s.dest.StoredTargets(ctx)
	if err != nil {
		return nil, err
	}
	var out []*extra
	for _, t := range stored {
		if !t.Enabled {
			continue
		}
		e := &extra{row: t}
		out = append(out, e)
		if e.tg, e.err = s.dest.Build(ctx, t); e.err != nil {
			e.done = true
			continue
		}
		if e.up, e.err = e.tg.Create(ctx, name); e.err != nil {
			e.done = true
		}
	}
	return out, nil
}

// fanout writes what the engine produces to the primary upload and to every
// further upload. A further upload that fails is dropped and aborted; the
// others go on. Only an error of the primary upload stops the stream.
type fanout struct {
	ctx     context.Context
	primary targets.Upload
	extras  []*extra
}

func (f *fanout) Write(p []byte) (int, error) {
	n, err := f.primary.Write(p)
	if err != nil {
		return n, err
	}
	for _, e := range f.extras {
		if e.done {
			continue
		}
		if _, werr := e.up.Write(p); werr != nil {
			e.err, e.done = werr, true
			e.up.Abort(f.ctx)
		}
	}
	return n, nil
}

func (f *fanout) abortExtras() {
	for _, e := range f.extras {
		if !e.done {
			e.done = true
			e.up.Abort(f.ctx)
		}
	}
}

// commitExtras finishes the further uploads and records what happened to
// each. It returns the failures, as "name: error" lines.
func (s *Scheduler) commitExtras(ctx context.Context, run BackupRun, name string, extras []*extra) []string {
	ctx = context.WithoutCancel(ctx)
	var failed []string
	for _, e := range extras {
		var rec targets.Receipt
		if !e.done {
			rec, e.err = e.up.Commit(ctx)
			e.done = true
		}
		location := ""
		if e.tg != nil {
			location = e.tg.Location(name)
		}
		if e.err != nil {
			msg := clip(e.err.Error(), 2000)
			failed = append(failed, e.row.Name+": "+msg)
			s.log.Warn("a further backup target failed", "run", run.ID, "target", e.row.Name, "err", e.err)
			if _, err := s.o.Pool.Exec(ctx, `
				INSERT INTO deskdb.backup_run_targets (run_id, target_id, label, kind, status, name, location, error)
				VALUES ($1, $2, $3, $4, 'failed', $5, $6, $7)`, run.ID, e.row.ID, e.row.Name, e.row.Kind, name, location, msg); err != nil {
				s.log.Error("could not record a failed copy", "run", run.ID, "err", err)
			}
			continue
		}
		if _, err := s.o.Pool.Exec(ctx, `
			INSERT INTO deskdb.backup_run_targets (run_id, target_id, label, kind, status, name, location, size_bytes, sha256, warning, protection)
			VALUES ($1, $2, $3, $4, 'succeeded', $5, $6, $7, $8, $9, $10)`,
			run.ID, e.row.ID, e.row.Name, e.row.Kind, name, location, rec.Size, rec.SHA256,
			warningFor(rec, backup.Trailer{}), destinations.ProtectionOf(ctx, e.tg)); err != nil {
			s.log.Error("could not record a copy", "run", run.ID, "err", err)
		}
	}
	return failed
}

// pruneExtras applies the retention to every further target that was usable
// in this run. Failures become the run's warning.
func (s *Scheduler) pruneExtras(ctx context.Context, extras []*extra, r destinations.Retention) []string {
	var warnings []string
	for _, e := range extras {
		if e.tg == nil {
			continue
		}
		if err := s.prune(ctx, e.tg, r, "deskdb.backup_run_targets",
			`COALESCE((SELECT v.status FROM deskdb.backup_copy_verifications v WHERE v.run_id = t.run_id AND v.target_id = t.target_id), '')`,
			"target_id = $1", e.row.ID); err != nil {
			s.log.Warn("pruning a further backup target failed", "target", e.row.Name, "err", err)
			warnings = append(warnings, "Pruning "+e.row.Name+" failed: "+err.Error())
		}
	}
	return warnings
}

func (s *Scheduler) raiseOffsite(ctx context.Context, failed []string) {
	if s.o.Alerts == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	if err := s.o.Alerts.Raise(ctx, KeyOffsiteFailed, alerts.SeverityWarning, map[string]any{
		"count": len(failed), "targets": strings.Join(failed, "\n"),
	}); err != nil {
		s.log.Error("could not alert admins about a failed off-site copy", "err", err)
	}
}

// settleOffsiteAlert clears the off-site alert when no target's latest copy failed.
func (s *Scheduler) settleOffsiteAlert(ctx context.Context) {
	if s.o.Alerts == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	var failing int
	err := s.o.Pool.QueryRow(ctx, `
		SELECT count(*) FROM deskdb.backup_targets t WHERE t.Enabled AND (
			SELECT status FROM deskdb.backup_run_targets r WHERE r.target_id = t.ID ORDER BY finished_at DESC, id DESC LIMIT 1) = 'failed'`).Scan(&failing)
	if err != nil || failing > 0 {
		return
	}
	if err := s.o.Alerts.Clear(ctx, KeyOffsiteFailed); err != nil {
		s.log.Error("could not clear the off-site backup alert", "err", err)
	}
}

// KeyOffsiteFailed is the alert raised while a further target's latest copy failed.
const KeyOffsiteFailed = "backup.offsite_failed"

func init() {
	alerts.Define(alerts.Def{
		Key: KeyOffsiteFailed, Path: "/admin/backups",
		EN: alerts.Text{
			Title: "An off-site backup copy failed",
			Body:  "The backup was stored on this server, but the copy to {count} other target(s) failed:\n{targets}\nUntil a backup reaches them again, a disk loss here loses the backups too.",
		},
		DE: alerts.Text{
			Title: "Eine Off-Site-Kopie des Backups ist fehlgeschlagen",
			Body:  "Das Backup wurde auf diesem Server gespeichert, aber die Kopie auf {count} weitere(s) Ziel(e) ist fehlgeschlagen:\n{targets}\nSolange kein Backup sie wieder erreicht, gehen bei einem Datenträgerausfall hier auch die Backups verloren.",
		},
	})
}
