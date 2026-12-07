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

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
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
	ID            uuid.UUID  `json:"id"`
	Trigger       string     `json:"trigger" enum:"scheduled,manual"`
	Status        string     `json:"status" enum:"queued,running,retrying,succeeded,failed"`
	Target        string     `json:"target" enum:",local,s3" doc:"Where the archive went. Empty until the run started."`
	Name          string     `json:"name" doc:"The archive's file name."`
	Location      string     `json:"location" doc:"The path or S3 URL of the archive."`
	Encryption    string     `json:"encryption" enum:"recovery_key,passphrase,instance_key,none"`
	RecoveryKeyID string     `json:"recoveryKeyId,omitempty" doc:"For recovery_key archives: the id of the recovery key that wraps the archive key, as the kit shows it."`
	SizeBytes     *int64     `json:"sizeBytes,omitempty"`
	SHA256        string     `json:"sha256,omitempty"`
	Attempts      int        `json:"attempts"`
	Error         string     `json:"error,omitempty"`
	Warning       string     `json:"warning,omitempty" doc:"Something that went wrong after the archive was safe, such as pruning old ones."`
	CreatedBy     *uuid.UUID `json:"createdBy,omitempty" doc:"The admin who asked for a manual run."`
	CreatedAt     time.Time  `json:"createdAt"`
	StartedAt     *time.Time `json:"startedAt,omitempty"`
	FinishedAt    *time.Time `json:"finishedAt,omitempty"`
	PrunedAt      *time.Time `json:"prunedAt,omitempty" doc:"Retention removed the archive."`
	MissingAt     *time.Time `json:"missingAt,omitempty" doc:"The archive was no longer in the target when last checked."`
	// Downloadable is true for a local archive that is still there.
	Downloadable bool `json:"downloadable"`
	// Protection is S3 only: whether the bucket kept old versions or had Object Lock on.
	Protection string `json:"protection,omitempty" enum:",unknown,none,versioning,object_lock,versioning_object_lock"`
	// Copies is what the run did on each further target (M5-S07). The fields
	// above describe the primary copy.
	Copies []RunCopy `json:"copies" nullable:"false"`
	// Verify is what reading the primary copy back after the backup found
	// (M5-S06): the archive's checksums, every encrypted chunk and the dump's
	// table of contents. Empty until the run was verified.
	Verify *VerifyInfo `json:"verify,omitempty"`
}

const runColumns = `id, trigger, status, target, name, location, encryption, recovery_key_id, size_bytes, sha256, attempts, error, warning,
	created_by, created_at, started_at, finished_at, pruned_at, missing_at, protection,
	verify_status, verified_at, verify_error, verify_entries`

func scanRun(row pgx.Row) (BackupRun, error) {
	var r BackupRun
	var vStatus, vError string
	var vAt *time.Time
	var vEntries *int
	err := row.Scan(&r.ID, &r.Trigger, &r.Status, &r.Target, &r.Name, &r.Location, &r.Encryption, &r.RecoveryKeyID, &r.SizeBytes, &r.SHA256,
		&r.Attempts, &r.Error, &r.Warning, &r.CreatedBy, &r.CreatedAt, &r.StartedAt, &r.FinishedAt, &r.PrunedAt, &r.MissingAt, &r.Protection,
		&vStatus, &vAt, &vError, &vEntries)
	if vStatus != "" && vAt != nil {
		r.Verify = &VerifyInfo{Status: vStatus, At: *vAt, Error: vError, DumpEntries: vEntries}
	}
	r.Copies = []RunCopy{}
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
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	return out, s.loadCopies(ctx, out)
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
	runs := []BackupRun{r}
	if err := s.loadCopies(ctx, runs); err != nil {
		return BackupRun{}, err
	}
	return runs[0], nil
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
	cfg, err := s.dest.Config(ctx)
	if err != nil {
		return BackupRun{}, err
	}
	if _, err := s.dest.Target(ctx, cfg); err != nil {
		return BackupRun{}, err
	}
	if _, err := s.dest.KeySource(ctx, cfg); err != nil {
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
func (s *Scheduler) NextRun(ctx context.Context, cfg destinations.Config) (*time.Time, error) {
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
	cfg, err := s.dest.Config(ctx)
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
	cfg, err := s.dest.Config(ctx)
	if err != nil {
		return err
	}
	tg, err := s.dest.Target(ctx, cfg)
	if err != nil {
		return configError{err}
	}
	ks, err := s.dest.KeySource(ctx, cfg)
	if err != nil {
		return configError{err}
	}
	started := s.o.Now()
	name := archiveName(started, run.ID, cfg.Encryption != crypt.EncryptionNone)
	keyID := ""
	if len(ks.RecoveryKeys) > 0 {
		keyID = ks.RecoveryKeys[0].ID()
	}
	// A retried attempt starts clean: copies recorded by an earlier attempt
	// of this run belong to an archive that was never recorded as the run's.
	// The record and the clearing are one step, so a crash between them cannot
	// leave a running attempt with the earlier copies still attached.
	err = pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.backup_runs SET status = 'running', attempts = $2, target = $3, name = $4, location = $5,
				encryption = $6, recovery_key_id = $8, started_at = $7, error = '',
				verify_status = '', verified_at = NULL, verify_error = '', verify_entries = NULL WHERE id = $1`,
			run.ID, n, tg.Kind(), name, tg.Location(name), cfg.Encryption, started, keyID); err != nil {
			return fmt.Errorf("record the attempt: %w", err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.backup_run_targets WHERE run_id = $1`, run.ID); err != nil {
			return fmt.Errorf("clear earlier copies: %w", err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.backup_copy_verifications WHERE run_id = $1`, run.ID); err != nil {
			return fmt.Errorf("clear earlier verifications: %w", err)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	up, err := tg.Create(ctx, name)
	if err != nil {
		return err
	}
	extras, err := s.openExtras(ctx, name)
	if err != nil {
		up.Abort(ctx)
		return err
	}
	fan := &fanout{ctx: ctx, primary: up, extras: extras}
	committed := false
	defer func() {
		if !committed {
			up.Abort(ctx)
		}
		fan.abortExtras()
	}()
	var w io.Writer = fan
	var enc *crypt.EncryptWriter
	if cfg.Encryption != crypt.EncryptionNone {
		if enc, err = crypt.NewEncryptWriter(fan, ks); err != nil {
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
	// The primary copy is safe. The further copies are finished and recorded;
	// a failed one does not fail the run.
	failedCopies := s.commitExtras(ctx, run, name, extras)
	// The alert is settled before the run shows as succeeded, so that anybody
	// who sees the run also sees the alert.
	if len(failedCopies) > 0 {
		s.raiseOffsite(ctx, failedCopies)
	} else {
		s.settleOffsiteAlert(ctx)
	}

	// M5-S06: read every copy back before the run counts as done, so that
	// whoever sees it succeeded also sees whether it verified.
	primaryReadable, err := s.verifyCopies(ctx, run, name, tg, extras)
	if err != nil {
		return err
	}

	// A failed further copy is part of the run's warning from the moment the
	// run shows as succeeded; pruning, which needs the run to count, can only
	// add its own warnings afterwards.
	warning := warningFor(rec, res.Trailer)
	if len(failedCopies) > 0 {
		warning = strings.TrimSpace(warning + " " + fmt.Sprintf("The copy to %d further target(s) failed; see the run's copies.", len(failedCopies)))
	}
	finished := s.o.Now()
	if _, err := s.o.Pool.Exec(context.WithoutCancel(ctx), `
		UPDATE deskdb.backup_runs SET status = 'succeeded', size_bytes = $2, sha256 = $3, finished_at = $4, error = '',
			warning = $5, protection = $6 WHERE id = $1`,
		run.ID, rec.Size, rec.SHA256, finished, clip(warning, 2000), destinations.ProtectionOf(ctx, tg)); err != nil {
		return fmt.Errorf("backup: record the result: %w", err)
	}
	// A primary copy that does not read back is no good backup: the failure
	// alert stays and the dead-man heartbeat is not pinged (verifyCopies has
	// raised its own alert).
	if primaryReadable {
		if s.o.Metrics != nil {
			s.o.Metrics.RecordBackupSuccess(finished, rec.Size)
		}
		s.succeeded(ctx)
	}
	var warnings []string
	if err := s.Prune(ctx, tg, cfg.Retention); err != nil {
		s.log.Warn("pruning old backups failed", "err", err)
		warnings = append(warnings, "Pruning old archives failed: "+err.Error())
	}
	warnings = append(warnings, s.pruneExtras(ctx, extras, cfg.Retention)...)
	if len(warnings) > 0 {
		_, _ = s.o.Pool.Exec(context.WithoutCancel(ctx), `UPDATE deskdb.backup_runs SET warning = trim(both ' ' from warning || ' ' || $2) WHERE id = $1`,
			run.ID, clip(strings.Join(warnings, " "), 2000))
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

// alert raises the "backup.failed" alert (M5-S05): admins see it as a banner
// and in the admin panel, and each channel, e-mail included, is told at most
// once a day. A successful backup clears it.
func (s *Scheduler) alert(ctx context.Context, run BackupRun, started time.Time, attempts int, msg string) error {
	if s.o.Alerts == nil {
		return nil
	}
	cfg, _ := s.dest.Config(ctx)
	where := cfg.Target
	if tg, err := s.dest.Target(ctx, cfg); err == nil {
		where = tg.Location("")
	}
	return s.o.Alerts.Raise(ctx, alerts.KeyBackupFailed, alerts.SeverityCritical, map[string]any{
		"trigger": run.Trigger, "started": started.UTC().Format("2006-01-02 15:04 UTC"),
		"attempts": attempts, "target": where, "error": msg,
	})
}

// succeeded clears the failure alert and pings the heartbeat URL.
func (s *Scheduler) succeeded(ctx context.Context) {
	if s.o.Alerts == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	if err := s.o.Alerts.Clear(ctx, alerts.KeyBackupFailed); err != nil {
		s.log.Error("could not clear the backup alert", "err", err)
	}
	s.o.Alerts.Heartbeat(ctx)
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return kernel.ClipBytes(s, n) + "…"
}

// Prune applies the retention rules to the runs whose archives are in tg,
// deleting what no rule keeps. It first marks runs whose archive has gone
// missing, so that they do not count as kept backups.
func (s *Scheduler) Prune(ctx context.Context, tg targets.Target, r destinations.Retention) error {
	return s.prune(ctx, tg, r, "deskdb.backup_runs", "verify_status", "target = $1", tg.Kind())
}

// prune is Prune for the rows of one table of copies: backup_runs for the
// primary target, backup_run_targets for a further one. filter selects the
// target's rows with the one argument. Only archives DeskDB wrote and
// recorded are ever deleted; anything else in the folder is left alone.
//
// An archive whose read-back failed does not count toward the retention (it
// could not be restored, and it must not push out archives that can), and the
// newest archive that verified is never deleted. A failed one is deleted once
// a newer archive has verified, and kept until then. verifyExpr is the SQL
// expression of the read-back status of a row of table (alias t).
func (s *Scheduler) prune(ctx context.Context, tg targets.Target, r destinations.Retention, table, verifyExpr, filter string, arg any) error {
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
		SELECT t.ID, t.Name, t.location, t.finished_at, `+verifyExpr+` = 'failed', `+verifyExpr+` = 'ok' FROM `+table+` t
		WHERE status = 'succeeded' AND pruned_at IS NULL AND missing_at IS NULL AND `+filter+`
		ORDER BY finished_at DESC, id DESC`, arg)
	if err != nil {
		return err
	}
	type candidate struct {
		id       uuid.UUID
		name     string
		finished time.Time
		failed   bool // the read-back failed
		verified bool // the read-back succeeded
	}
	var kept []candidate
	var missing []uuid.UUID
	for rows.Next() {
		var c candidate
		var location string
		if err := rows.Scan(&c.id, &c.name, &location, &c.finished, &c.failed, &c.verified); err != nil {
			rows.Close()
			return err
		}
		if strings.TrimSuffix(strings.TrimSuffix(location, c.name), "/") != home || !targets.OwnArchive(c.name) {
			continue // an archive of another directory or bucket, or not ours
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
		if _, err := s.o.Pool.Exec(ctx, `UPDATE `+table+` SET missing_at = now() WHERE id = ANY($1)`, missing); err != nil {
			return err
		}
	}
	// Only archives whose read-back did not fail count; of the failed ones,
	// those older than the newest verified archive are not worth keeping.
	var counted []int
	newestVerified := -1
	for i, c := range kept {
		if c.verified && newestVerified < 0 {
			newestVerified = i
		}
		if !c.failed {
			counted = append(counted, i)
		}
	}
	times := make([]time.Time, len(counted))
	for j, i := range counted {
		times[j] = kept[i].finished
	}
	keepCounted := r.Keep(times)
	keep := make([]bool, len(kept))
	for j, i := range counted {
		keep[i] = keepCounted[j]
	}
	for i, c := range kept {
		if c.failed {
			keep[i] = r.Unlimited() || newestVerified < 0 || i < newestVerified
		}
	}
	if newestVerified >= 0 {
		keep[newestVerified] = true
	}
	var errs []error
	for i, c := range kept {
		if keep[i] {
			continue
		}
		if err := tg.Delete(ctx, c.name); err != nil {
			errs = append(errs, err)
			continue
		}
		if _, err := s.o.Pool.Exec(ctx, `UPDATE `+table+` SET pruned_at = now() WHERE id = $1`, c.id); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
