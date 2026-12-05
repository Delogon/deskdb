package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/mail"
)

// Run states.
const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusRetrying  = "retrying"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
)

// BackupRun is one backup, scheduled or asked for.
type BackupRun struct {
	ID         uuid.UUID  `json:"id"`
	Trigger    string     `json:"trigger" enum:"scheduled,manual"`
	Status     string     `json:"status" enum:"queued,running,retrying,succeeded,failed"`
	Target     string     `json:"target" enum:",local,s3" doc:"Where the archive went. Empty until the run started."`
	Name       string     `json:"name" doc:"The archive's file name."`
	Location   string     `json:"location" doc:"The path or S3 URL of the archive."`
	Encryption string     `json:"encryption" enum:"none,passphrase,instance_key"`
	SizeBytes  *int64     `json:"sizeBytes,omitempty"`
	SHA256     string     `json:"sha256,omitempty"`
	Attempts   int        `json:"attempts"`
	Error      string     `json:"error,omitempty"`
	Warning    string     `json:"warning,omitempty" doc:"Something that went wrong after the archive was safe, such as pruning old ones."`
	CreatedBy  *uuid.UUID `json:"createdBy,omitempty" doc:"The admin who asked for a manual run."`
	CreatedAt  time.Time  `json:"createdAt"`
	StartedAt  *time.Time `json:"startedAt,omitempty"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	PrunedAt   *time.Time `json:"prunedAt,omitempty" doc:"Retention removed the archive."`
	MissingAt  *time.Time `json:"missingAt,omitempty" doc:"The archive was no longer in the target when last checked."`
	// Downloadable is true for a local archive that is still there.
	Downloadable bool `json:"downloadable"`
}

const runColumns = `id, trigger, status, target, name, location, encryption, size_bytes, sha256, attempts, error, warning,
	created_by, created_at, started_at, finished_at, pruned_at, missing_at`

func scanRun(row pgx.Row) (BackupRun, error) {
	var r BackupRun
	err := row.Scan(&r.ID, &r.Trigger, &r.Status, &r.Target, &r.Name, &r.Location, &r.Encryption, &r.SizeBytes, &r.SHA256,
		&r.Attempts, &r.Error, &r.Warning, &r.CreatedBy, &r.CreatedAt, &r.StartedAt, &r.FinishedAt, &r.PrunedAt, &r.MissingAt)
	r.Downloadable = r.Target == targets.KindLocal && r.Status == StatusSucceeded && r.PrunedAt == nil && r.MissingAt == nil
	return r, err
}

// Runs lists the latest runs, newest first.
func (s *Scheduler) Runs(ctx context.Context, limit int) ([]BackupRun, error) {
	rows, err := s.o.Pool.Query(ctx, `SELECT `+runColumns+` FROM deskdb.backup_runs ORDER BY created_at DESC, id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("backup: list runs: %w", err)
	}
	defer rows.Close()
	out := []BackupRun{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, fmt.Errorf("backup: read run: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RunByID returns one run, or a not-found error.
func (s *Scheduler) RunByID(ctx context.Context, id uuid.UUID) (BackupRun, error) {
	r, err := scanRun(s.o.Pool.QueryRow(ctx, `SELECT `+runColumns+` FROM deskdb.backup_runs WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return BackupRun{}, kernel.NotFound("backup")
	}
	if err != nil {
		return BackupRun{}, fmt.Errorf("backup: read run: %w", err)
	}
	return r, nil
}

// active reports whether a run is queued, running or waiting to retry.
func active(ctx context.Context, tx interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}) (bool, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM deskdb.backup_runs WHERE status IN ('queued', 'running', 'retrying')`).Scan(&n)
	return n > 0, err
}

// start records a run and queues its job, in tx.
func (s *Scheduler) start(ctx context.Context, tx pgx.Tx, trigger string, by *uuid.UUID) (uuid.UUID, error) {
	var id uuid.UUID
	if err := tx.QueryRow(ctx, `INSERT INTO deskdb.backup_runs (trigger, created_by) VALUES ($1, $2) RETURNING id`, trigger, by).Scan(&id); err != nil {
		return uuid.Nil, fmt.Errorf("backup: record run: %w", err)
	}
	if _, err := s.run.Enqueue(ctx, tx, runArgs{RunID: id}); err != nil {
		return uuid.Nil, err
	}
	return id, nil
}

// RunNow starts a backup for an admin. It refuses when the settings cannot
// work, or when a run is already under way.
func (s *Scheduler) RunNow(ctx context.Context, actor uuid.UUID) (BackupRun, error) {
	cfg, err := s.Config(ctx)
	if err != nil {
		return BackupRun{}, err
	}
	if _, err := s.target(ctx, cfg); err != nil {
		return BackupRun{}, err
	}
	if _, err := s.keySource(ctx, cfg); err != nil {
		return BackupRun{}, err
	}
	var id uuid.UUID
	err = pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
		// One run at a time: the lock makes two clicks start one.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('deskdb.backup_runs'))`); err != nil {
			return err
		}
		if busy, err := active(ctx, tx); err != nil {
			return err
		} else if busy {
			return kernel.Conflict("A backup is already running.")
		}
		if id, err = s.start(ctx, tx, "manual", &actor); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			ActorID: &actor, Action: audit.AdminBackupRun, ObjectType: "backup", ObjectID: id.String(),
			Details: map[string]any{"runId": id.String()},
		})
	})
	if err != nil {
		return BackupRun{}, err
	}
	return s.RunByID(ctx, id)
}

// NextRun is when the schedule starts the next run, or nil without one.
func (s *Scheduler) NextRun(ctx context.Context, cfg Config) (*time.Time, error) {
	if cfg.Schedule == "" {
		return nil, nil
	}
	sched, err := jobs.ParseSchedule(cfg.Schedule)
	if err != nil {
		return nil, nil
	}
	var from time.Time
	err = s.o.Pool.QueryRow(ctx, `SELECT scheduled_from FROM deskdb.backup_state`).Scan(&from)
	if errors.Is(err, pgx.ErrNoRows) {
		from = s.o.Now()
	} else if err != nil {
		return nil, err
	}
	next := sched.Next(from)
	return &next, nil
}

// ResetSchedule makes the schedule count from now, so that changing it
// neither runs at once nor makes up missed times.
func (s *Scheduler) ResetSchedule(ctx context.Context) error {
	_, err := s.o.Pool.Exec(ctx, `
		INSERT INTO deskdb.backup_state (singleton, scheduled_from) VALUES (true, $1)
		ON CONFLICT (singleton) DO UPDATE SET scheduled_from = $1`, s.o.Now())
	return err
}

// Tick starts a scheduled run when one is due. The job queue calls it every
// minute; it is safe in any number of processes.
func (s *Scheduler) Tick(ctx context.Context) error {
	now := s.o.Now()
	// A run that has not ended in a day lost its job (a crash that used up
	// the attempts); say so instead of showing it as running forever.
	if _, err := s.o.Pool.Exec(ctx, `
		UPDATE deskdb.backup_runs SET status = 'failed', finished_at = now(), error = 'The run was interrupted.'
		WHERE status IN ('queued', 'running', 'retrying') AND created_at < now() - interval '24 hours'`); err != nil {
		return fmt.Errorf("backup: close stale runs: %w", err)
	}
	cfg, err := s.Config(ctx)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO deskdb.backup_state (singleton, scheduled_from) VALUES (true, $1) ON CONFLICT DO NOTHING`, now); err != nil {
			return err
		}
		var from time.Time
		if err := tx.QueryRow(ctx, `SELECT scheduled_from FROM deskdb.backup_state FOR UPDATE`).Scan(&from); err != nil {
			return err
		}
		if cfg.Schedule == "" {
			_, err := tx.Exec(ctx, `UPDATE deskdb.backup_state SET scheduled_from = $1`, now)
			return err
		}
		sched, err := jobs.ParseSchedule(cfg.Schedule)
		if err != nil {
			return nil // validated when set; nothing to do for a bad value
		}
		if sched.Next(from).After(now) {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.backup_state SET scheduled_from = $1`, now); err != nil {
			return err
		}
		if busy, err := active(ctx, tx); err != nil {
			return err
		} else if busy {
			s.log.Warn("a scheduled backup is due, but the previous one has not finished; skipping this one")
			return nil
		}
		_, err = s.start(ctx, tx, "scheduled", nil)
		return err
	})
}

// configError marks a failure a retry cannot fix: the settings are wrong.
type configError struct{ error }

func (e configError) Unwrap() error { return e.error }

func (s *Scheduler) runJob(ctx context.Context, job jobs.Job[runArgs]) error {
	run, err := s.RunByID(ctx, job.Args.RunID)
	var nf *kernel.NotFoundError
	if errors.As(err, &nf) {
		return jobs.Skip("the run no longer exists")
	}
	if err != nil {
		return err
	}
	if run.Status == StatusSucceeded || run.Status == StatusFailed {
		return jobs.Skip("the run already ended")
	}

	err = s.attempt(ctx, run, job.Attempt)
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return err // the server is stopping or the lease was lost: the queue hands the job back
	}
	var cfgErr configError
	final := job.Attempt >= job.MaxAttempts || errors.As(err, &cfgErr)
	if final {
		s.fail(ctx, run, job.Attempt, err)
		return jobs.Permanent(err)
	}
	_, _ = s.o.Pool.Exec(context.WithoutCancel(ctx), `
		UPDATE deskdb.backup_runs SET status = 'retrying', error = $2, attempts = $3 WHERE id = $1`,
		run.ID, clip(err.Error(), 2000), job.Attempt)
	s.log.Warn("backup attempt failed; it will be retried", "run", run.ID, "attempt", job.Attempt, "err", err)
	return err
}

// attempt makes one try: stream, verify, record, prune.
func (s *Scheduler) attempt(ctx context.Context, run BackupRun, n int) (err error) {
	// The client programs are missing or too old: a retry cannot fix that,
	// so the run fails with the message.
	if t := s.o.Engine.Tools; t != nil {
		if _, err := t.Check(ctx); err != nil {
			if errors.Is(err, pgtools.ErrNotFound) || errors.Is(err, pgtools.ErrTooOld) {
				return configError{err}
			}
			return err
		}
	}
	cfg, err := s.Config(ctx)
	if err != nil {
		return err
	}
	tg, err := s.target(ctx, cfg)
	if err != nil {
		return configError{err}
	}
	ks, err := s.keySource(ctx, cfg)
	if err != nil {
		return configError{err}
	}
	started := s.o.Now()
	name := archiveName(started, run.ID, cfg.Encryption != EncryptionNone)
	if _, err := s.o.Pool.Exec(ctx, `
		UPDATE deskdb.backup_runs SET status = 'running', attempts = $2, target = $3, name = $4, location = $5,
			encryption = $6, started_at = $7, error = '' WHERE id = $1`,
		run.ID, n, tg.Kind(), name, tg.Location(name), cfg.Encryption, started); err != nil {
		return fmt.Errorf("backup: record the attempt: %w", err)
	}

	up, err := tg.Create(ctx, name)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			up.Abort(ctx)
		}
	}()
	var w io.Writer = up
	var enc *EncryptWriter
	if cfg.Encryption != EncryptionNone {
		if enc, err = NewEncryptWriter(up, ks); err != nil {
			return configError{err}
		}
		w = enc
	}
	res, err := s.o.Engine.Backup(ctx, w, Instance())
	if err != nil {
		return err
	}
	if enc != nil {
		if err := enc.Close(); err != nil {
			return err
		}
	}
	rec, err := up.Commit(ctx)
	committed = true
	if err != nil {
		return err
	}

	finished := s.o.Now()
	if _, err := s.o.Pool.Exec(context.WithoutCancel(ctx), `
		UPDATE deskdb.backup_runs SET status = 'succeeded', size_bytes = $2, sha256 = $3, finished_at = $4, error = '',
			warning = $5 WHERE id = $1`,
		run.ID, rec.Size, rec.SHA256, finished, warningFor(rec, res.Trailer)); err != nil {
		return fmt.Errorf("backup: record the result: %w", err)
	}
	if s.o.Metrics != nil {
		s.o.Metrics.RecordBackupSuccess(finished, rec.Size)
	}
	if err := s.Prune(ctx, tg, cfg.Retention); err != nil {
		s.log.Warn("pruning old backups failed", "err", err)
		_, _ = s.o.Pool.Exec(context.WithoutCancel(ctx), `UPDATE deskdb.backup_runs SET warning = $2 WHERE id = $1`,
			run.ID, clip("Pruning old archives failed: "+err.Error(), 2000))
	}
	return nil
}

func warningFor(rec targets.Receipt, tr Trailer) string {
	var out []string
	if w := MissingFilesWarning(tr); w != "" {
		out = append(out, w)
	}
	if !rec.ChecksumVerified {
		out = append(out, "The storage service gave no checksum for the object, so only its size was verified.")
	}
	return strings.Join(out, " ")
}

// MissingFilesWarning describes the attachment files that rows referred to
// but that were not in storage when the archive was written, or "".
func MissingFilesWarning(tr Trailer) string {
	n := len(tr.MissingFiles)
	if n == 0 {
		return ""
	}
	const show = 5
	list := tr.MissingFiles[:min(n, show)]
	more := ""
	if n > show {
		more = fmt.Sprintf(" and %d more", n-show)
	}
	return fmt.Sprintf("%d attachment file(s) that records refer to were missing from storage and are not in the archive: %s%s.",
		n, strings.Join(list, ", "), more)
}

// fail ends a run for good: record it, count it and tell the admins.
func (s *Scheduler) fail(ctx context.Context, run BackupRun, attempts int, cause error) {
	ctx = context.WithoutCancel(ctx)
	msg := clip(cause.Error(), 2000)
	var started *time.Time
	err := s.o.Pool.QueryRow(ctx, `
		UPDATE deskdb.backup_runs SET status = 'failed', error = $2, attempts = $3, finished_at = now()
		WHERE id = $1 RETURNING started_at`, run.ID, msg, attempts).Scan(&started)
	if err != nil {
		s.log.Error("could not record a failed backup", "run", run.ID, "err", err)
	}
	if s.o.Metrics != nil {
		s.o.Metrics.RecordBackupFailure()
	}
	s.log.Error("backup failed", "run", run.ID, "attempts", attempts, "err", cause)
	if started == nil {
		started = &run.CreatedAt
	}
	if err := s.alert(ctx, run, *started, attempts, msg); err != nil {
		s.log.Error("could not alert admins about a failed backup", "run", run.ID, "err", err)
	}
}

// alert e-mails every active instance admin. (The inbox of the notification
// centre is per workspace; an instance-wide alert has no workspace to live in.
// The admin panel marks the failed run, and the metric for failed backups
// can drive an external alert.)
func (s *Scheduler) alert(ctx context.Context, run BackupRun, started time.Time, attempts int, msg string) error {
	cfg, _ := s.Config(ctx)
	where := cfg.Target
	if tg, err := s.target(ctx, cfg); err == nil {
		where = tg.Location("")
	}
	return pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT email, name, locale FROM deskdb.users WHERE is_admin AND disabled_at IS NULL ORDER BY created_at`)
		if err != nil {
			return err
		}
		type admin struct{ email, name, locale string }
		var admins []admin
		for rows.Next() {
			var a admin
			if err := rows.Scan(&a.email, &a.name, &a.locale); err != nil {
				rows.Close()
				return err
			}
			admins = append(admins, a)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, a := range admins {
			if _, err := s.o.Mail.Send(ctx, tx, mail.Message{
				To: a.email, Template: "backup_failed", Lang: mail.Lang(a.locale),
				Data: map[string]any{
					"Name": a.name, "Trigger": run.Trigger, "Started": started.UTC().Format("2006-01-02 15:04 UTC"),
					"Attempts": attempts, "Target": where, "Error": msg, "Path": "/admin/backups",
				},
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// Prune applies the retention rules to the runs whose archives are in tg,
// deleting what no rule keeps. It first marks runs whose archive has gone
// missing, so that they do not count as kept backups.
func (s *Scheduler) Prune(ctx context.Context, tg targets.Target, r Retention) error {
	listing, err := tg.List(ctx)
	if err != nil {
		return err
	}
	present := map[string]bool{}
	for _, o := range listing {
		present[o.Name] = true
	}
	home := strings.TrimSuffix(tg.Location(""), "/")
	rows, err := s.o.Pool.Query(ctx, `
		SELECT id, name, location, finished_at FROM deskdb.backup_runs
		WHERE status = 'succeeded' AND pruned_at IS NULL AND missing_at IS NULL AND target = $1
		ORDER BY finished_at DESC, id DESC`, tg.Kind())
	if err != nil {
		return err
	}
	type candidate struct {
		id       uuid.UUID
		name     string
		finished time.Time
	}
	var kept []candidate
	var missing []uuid.UUID
	for rows.Next() {
		var c candidate
		var location string
		if err := rows.Scan(&c.id, &c.name, &location, &c.finished); err != nil {
			rows.Close()
			return err
		}
		if strings.TrimSuffix(strings.TrimSuffix(location, c.name), "/") != home {
			continue // an archive of another directory or bucket
		}
		if !present[c.name] {
			missing = append(missing, c.id)
			continue
		}
		kept = append(kept, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(missing) > 0 {
		if _, err := s.o.Pool.Exec(ctx, `UPDATE deskdb.backup_runs SET missing_at = now() WHERE id = ANY($1)`, missing); err != nil {
			return err
		}
	}
	times := make([]time.Time, len(kept))
	for i, c := range kept {
		times[i] = c.finished
	}
	keep := r.Keep(times)
	var errs []error
	for i, c := range kept {
		if keep[i] {
			continue
		}
		if err := tg.Delete(ctx, c.name); err != nil {
			errs = append(errs, err)
			continue
		}
		if _, err := s.o.Pool.Exec(ctx, `UPDATE deskdb.backup_runs SET pruned_at = now() WHERE id = $1`, c.id); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
