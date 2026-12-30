package backupops

// Verification in the scheduler (M5-S06): the read-back of every copy after a
// backup, the weekly restore drill and their alerts. The checks themselves
// are in verify_check.go.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/settings"
)

// Verification outcomes of a copy.
const (
	VerifyOK     = "ok"
	VerifyFailed = "failed"
)

// KeyVerifyRestore is the setting that switches the weekly restore drill on
// (the default) or off.
const KeyVerifyRestore = "verify.restore_drill"

// The alerts of verification.
const (
	// KeyVerifyFailed is raised while the latest backup's read-back found a copy damaged.
	KeyVerifyFailed = "backup.verify_failed"
	// KeyDrillFailed is raised while the latest restore drill found the archive does not restore.
	KeyDrillFailed = "backup.restore_drill_failed"
)

const (
	// KindDrill is the weekly restore drill. Creating the scratch database
	// needs the owner role, so in the role split `deskdb maintain` runs it
	// (M5 review S1).
	KindDrill = "backups.verify_restore"
	// drillSchedule is Sunday 04:30 UTC, after the nightly backup.
	drillSchedule = "30 4 * * 0"
)

// VerifyInfo is the outcome of reading one copy of an archive back.
type VerifyInfo struct {
	Status string    `json:"status" enum:"ok,failed"`
	At     time.Time `json:"at"`
	// Error says what is wrong with a failed copy.
	Error string `json:"error,omitempty"`
	// DumpEntries is the number of entries of the dump's table of contents
	// that pg_restore --list read.
	DumpEntries *int `json:"dumpEntries,omitempty"`
}

// VerifyRecorder is told when a restore drill succeeded; internal/metrics
// implements it. The Recorder given to the scheduler is asked for it.
type VerifyRecorder interface {
	RecordVerifiedRestore(at time.Time)
}

// readBack reads an archive from a target and checks it.
func (s *Scheduler) readBack(ctx context.Context, tg targets.Target, name string, keys crypt.KeySource) (*backup.ArchiveReport, error) {
	rc, _, err := tg.Open(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("the archive cannot be read back from %s: %w", tg.Location(""), err)
	}
	defer func() { _ = rc.Close() }()
	return s.o.Check.CheckArchive(ctx, rc, keys)
}

func infoOf(rep *backup.ArchiveReport, err error, at time.Time) VerifyInfo {
	v := VerifyInfo{Status: VerifyOK, At: at}
	if rep != nil && rep.DumpEntries > 0 {
		n := rep.DumpEntries
		v.DumpEntries = &n
	}
	if err != nil {
		v.Status, v.Error = VerifyFailed, clip(err.Error(), 2000)
	}
	return v
}

// verifyCopies reads the archive back from the primary target and from every
// further target that got a copy, records each outcome and settles the alert.
// It returns an error only when the context ended, and whether the primary
// copy is fine (true when nothing checks it).
func (s *Scheduler) verifyCopies(ctx context.Context, run BackupRun, name string, primary targets.Target, extras []*extra) (bool, error) {
	if s.o.Check == nil {
		return true, nil
	}
	keys := s.dest.ReadKeys(ctx)
	rec := context.WithoutCancel(ctx)
	var failed []string

	rep, err := s.readBack(ctx, primary, name, keys)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	v := infoOf(rep, err, s.o.Now())
	if _, uerr := s.o.Pool.Exec(rec, `
		UPDATE deskdb.backup_runs SET verify_status = $2, verified_at = $3, verify_error = $4, verify_entries = $5 WHERE id = $1`,
		run.ID, v.Status, v.At, v.Error, v.DumpEntries); uerr != nil {
		s.log.Error("could not record the verification of a backup", "run", run.ID, "err", uerr)
	}
	primaryOK := err == nil
	if err != nil {
		failed = append(failed, tgLabel("this server / primary target", primary)+": "+v.Error)
		s.log.Error("a backup does not verify", "run", run.ID, "err", err)
	}

	for _, e := range extras {
		if e.err != nil || e.tg == nil {
			continue
		}
		rep, err := s.readBack(ctx, e.tg, name, keys)
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		v := infoOf(rep, err, s.o.Now())
		if _, uerr := s.o.Pool.Exec(rec, `
			INSERT INTO deskdb.backup_copy_verifications (run_id, target_id, label, status, verified_at, error, entries)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (run_id, target_id) DO UPDATE SET label = $3, status = $4, verified_at = $5, error = $6, entries = $7`,
			run.ID, e.row.ID, e.row.Name, v.Status, v.At, v.Error, v.DumpEntries); uerr != nil {
			s.log.Error("could not record the verification of a copy", "run", run.ID, "err", uerr)
		}
		if err != nil {
			failed = append(failed, e.row.Name+": "+v.Error)
			s.log.Error("a backup copy does not verify", "run", run.ID, "target", e.row.Name, "err", err)
		}
	}
	s.settleVerifyAlert(rec, failed)
	return primaryOK, nil
}

func tgLabel(fallback string, tg targets.Target) string {
	if l := strings.TrimRight(tg.Location(""), "/"); l != "" {
		return l
	}
	return fallback
}

func (s *Scheduler) settleVerifyAlert(ctx context.Context, failed []string) {
	if s.o.Alerts == nil {
		return
	}
	if len(failed) == 0 {
		if err := s.o.Alerts.Clear(ctx, KeyVerifyFailed); err != nil {
			s.log.Error("could not clear the backup verification alert", "err", err)
		}
		return
	}
	if err := s.o.Alerts.Raise(ctx, KeyVerifyFailed, alerts.SeverityCritical, map[string]any{
		"count": len(failed), "copies": clip(strings.Join(failed, "\n"), 1500),
	}); err != nil {
		s.log.Error("could not alert admins about a backup that does not verify", "err", err)
	}
}

// loadVerifications fills the Verify fields of the copies of runs (the
// primary copy's are read with the run).
func (s *Scheduler) loadVerifications(ctx context.Context, runs []BackupRun) error {
	if len(runs) == 0 {
		return nil
	}
	ids := make([]string, len(runs))
	at := map[string]int{}
	for i := range runs {
		ids[i] = runs[i].ID.String()
		at[ids[i]] = i
	}
	rows, err := s.o.Pool.Query(ctx, `
		SELECT run_id::text, target_id, status, verified_at, error, entries
		FROM deskdb.backup_copy_verifications WHERE run_id::text = ANY($1)`, ids)
	if err != nil {
		return fmt.Errorf("backup: list verifications: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var run, target string
		var v VerifyInfo
		if err := rows.Scan(&run, &target, &v.Status, &v.At, &v.Error, &v.DumpEntries); err != nil {
			return fmt.Errorf("backup: read verification: %w", err)
		}
		r := &runs[at[run]]
		for i := range r.Copies {
			if r.Copies[i].TargetID != nil && r.Copies[i].TargetID.String() == target {
				vv := v
				r.Copies[i].Verify = &vv
			}
		}
	}
	return rows.Err()
}

// ------------------------------------------------------------ the drill

// registerVerify declares the setting, the weekly drill job and the alerts'
// state. It runs from NewScheduler when a Checker is given.
func (s *Scheduler) registerVerify() error {
	s.o.Settings.Define(settings.Def{
		Key: KeyVerifyRestore, Kind: settings.KindBool, Default: true,
		Description: "Restore the newest backup into a scratch database every week and check it (needs the right to create databases).",
	})
	s.drill = jobs.Register(s.o.Queue, KindDrill, jobs.KindOptions{
		MaxAttempts: 1, Timeout: 6 * time.Hour, Priority: -10, MaxConcurrent: 1, PausesHeavy: true,
	}, func(ctx context.Context, _ jobs.Job[struct{}]) error {
		on, err := s.o.Settings.Bool(ctx, KeyVerifyRestore)
		if err != nil {
			return err
		}
		if !on {
			return jobs.Skip("restore drills are switched off")
		}
		_, err = s.RunDrill(ctx)
		return err
	})
	return s.drill.Every("backups-verify-restore", drillSchedule, struct{}{})
}

// Drill statuses.
const (
	DrillRunning   = "running"
	DrillSucceeded = "succeeded"
	DrillFailed    = "failed"
	DrillSkipped   = "skipped"
)

// Drill is the record of one restore drill.
type Drill struct {
	ID            string
	StartedAt     time.Time
	FinishedAt    *time.Time
	Status        string
	Reason        string
	Archive       string
	Scratch       string
	TablesChecked *int
	RowsChecked   *int64
	AmcheckStatus string
	AmcheckDetail string
	Error         string
}

// Checker returns the checker the scheduler verifies with, or nil.
func (s *Scheduler) Checker() *backup.Checker { return s.o.Check }

// CleanupScratch drops the scratch databases that a drill left behind. The
// server calls it at start.
func (s *Scheduler) CleanupScratch(ctx context.Context) error {
	if s.o.Check == nil {
		return nil
	}
	_, err := s.o.Check.CleanupLeftovers(ctx)
	return err
}

// archiveSource is a stored copy of the newest archive.
type archiveSource struct {
	run   BackupRun
	tg    targets.Target
	label string
}

// newestArchive finds the newest archive that some target still holds,
// trying the primary copy first and then the further ones.
func (s *Scheduler) newestArchive(ctx context.Context) (*archiveSource, error) {
	runs, err := s.Runs(ctx, 25)
	if err != nil {
		return nil, err
	}
	find, err := s.archiveFinder(ctx)
	if err != nil {
		return nil, err
	}
	var lastErr error
	for _, r := range runs {
		found, err := find.ofRun(ctx, r)
		if len(found) > 0 {
			return &found[0], nil
		}
		if err != nil {
			lastErr = err
		}
	}
	return nil, lastErr
}

// archiveFinder opens the targets that hold stored archives.
type archiveFinder struct {
	s    *Scheduler
	cfg  destinations.Config
	byID map[string]destinations.Stored
}

func (s *Scheduler) archiveFinder(ctx context.Context) (*archiveFinder, error) {
	cfg, err := s.dest.Config(ctx)
	if err != nil {
		return nil, err
	}
	stored, err := s.dest.StoredTargets(ctx)
	if err != nil {
		return nil, err
	}
	f := &archiveFinder{s: s, cfg: cfg, byID: map[string]destinations.Stored{}}
	for _, t := range stored {
		f.byID[t.ID.String()] = t
	}
	return f, nil
}

// primary returns the primary target when it still is where location says.
func (f *archiveFinder) primary(ctx context.Context, name, location string) targets.Target {
	if tg, err := f.s.dest.Target(ctx, f.cfg); err == nil && tg.Location(name) == location {
		return tg
	}
	return nil
}

// further returns a further target, or nil when it is not in the list any
// more.
func (f *archiveFinder) further(ctx context.Context, id string) (targets.Target, error) {
	t, ok := f.byID[id]
	if !ok {
		return nil, nil
	}
	return f.s.dest.Build(ctx, t)
}

// ofRun lists the stored copies of a run's archive, the primary one first.
// The error is why a copy was left out.
func (f *archiveFinder) ofRun(ctx context.Context, r BackupRun) (out []archiveSource, lastErr error) {
	if r.Status != StatusSucceeded || r.Name == "" {
		return nil, nil
	}
	if r.PrunedAt == nil && r.MissingAt == nil {
		if tg := f.primary(ctx, r.Name, r.Location); tg != nil {
			out = append(out, archiveSource{run: r, tg: tg, label: "the primary target"})
		}
	}
	for _, c := range r.Copies {
		if c.Status != "succeeded" || c.TargetID == nil || c.PrunedAt != nil || c.MissingAt != nil {
			continue
		}
		tg, err := f.further(ctx, c.TargetID.String())
		if err != nil {
			lastErr = err
		} else if tg != nil {
			out = append(out, archiveSource{run: r, tg: tg, label: c.Label})
		}
	}
	return out, lastErr
}

// RunDrill restores the newest archive into a scratch database and checks
// it (see Checker.Drill), records the outcome in deskdb.restore_drills,
// raises or clears the alert and returns the record. A drill that cannot run
// is recorded as skipped, with the reason, and is not an error.
func (s *Scheduler) RunDrill(ctx context.Context) (Drill, error) {
	if s.o.Check == nil {
		return Drill{}, errors.New("backup: restore verification is not set up")
	}
	rec := context.WithoutCancel(ctx)
	// A drill whose process died.
	_, _ = s.o.Pool.Exec(rec, `
		UPDATE deskdb.restore_drills SET status = 'failed', finished_at = now(), error = 'The drill was interrupted.'
		WHERE status = 'running' AND started_at < now() - interval '1 day'`)

	var id string
	if err := s.o.Pool.QueryRow(rec, `INSERT INTO deskdb.restore_drills (started_at) VALUES ($1) RETURNING id::text`, s.o.Now()).Scan(&id); err != nil {
		return Drill{}, fmt.Errorf("backup: record a restore drill: %w", err)
	}
	finish := func(status, reason, errText string, archive string, runID *string, rep *backup.DrillReport) Drill {
		var scratch, amStatus, amDetail string
		var tables *int
		var rows *int64
		if rep != nil {
			scratch, amStatus, amDetail = rep.Scratch, rep.AmcheckStatus, rep.AmcheckDetail
			if status == DrillSucceeded || rep.Tables > 0 {
				t, r := rep.Tables, rep.Rows
				tables, rows = &t, &r
			}
		}
		now := s.o.Now()
		if _, err := s.o.Pool.Exec(rec, `
			UPDATE deskdb.restore_drills SET status = $2, reason = $3, error = $4, archive = $5, run_id = $6::uuid, finished_at = $7,
				scratch_db = $8, amcheck_status = $9, amcheck_detail = $10, tables_checked = $11, rows_checked = $12 WHERE id = $1::uuid`,
			id, status, clip(reason, 2000), clip(errText, 2000), archive, runID, now, scratch, amStatus, clip(amDetail, 2000), tables, rows); err != nil {
			s.log.Error("could not record a restore drill", "err", err)
		}
		return Drill{ID: id, StartedAt: now, FinishedAt: &now, Status: status, Reason: reason, Archive: archive, Scratch: scratch,
			TablesChecked: tables, RowsChecked: rows, AmcheckStatus: amStatus, AmcheckDetail: amDetail, Error: errText}
	}

	src, err := s.newestArchive(ctx)
	switch {
	case err != nil:
		d := finish(DrillFailed, "", "The newest archive cannot be found or opened: "+err.Error(), "", nil, nil)
		s.raiseDrill(rec, d.Error)
		return d, nil
	case src == nil:
		return finish(DrillSkipped, "No backup is stored yet, so there is nothing to restore.", "", "", nil, nil), nil
	}
	runID := src.run.ID.String()
	rc, _, err := src.tg.Open(ctx, src.run.Name)
	if err != nil {
		d := finish(DrillFailed, "", fmt.Sprintf("The newest archive %s cannot be read from %s: %v", src.run.Name, src.label, err), src.run.Name, &runID, nil)
		s.raiseDrill(rec, d.Error)
		return d, nil
	}
	defer func() { _ = rc.Close() }()

	rep, err := s.o.Check.Drill(ctx, rc, s.dest.ReadKeys(ctx))
	if ctx.Err() != nil {
		return Drill{}, ctx.Err()
	}
	var skip *backup.SkipError
	switch {
	case errors.As(err, &skip):
		return finish(DrillSkipped, skip.Reason, "", src.run.Name, &runID, nil), nil
	case err != nil:
		d := finish(DrillFailed, "", err.Error(), src.run.Name, &runID, rep)
		s.raiseDrill(rec, fmt.Sprintf("%s (archive %s on %s)", d.Error, src.run.Name, src.label))
		return d, nil
	}
	// M7-D06: side tables left out are named in the reason of the success.
	note := ""
	if rep != nil && len(rep.VectorsNotVerified) > 0 {
		note = fmt.Sprintf("Vectors not verified: pgvector cannot be created in the scratch database, so %d vector side table(s) were left out (%s).",
			len(rep.VectorsNotVerified), strings.Join(rep.VectorsNotVerified, ", "))
	}
	if rep != nil { // PC05
		if rep.AppDatabase != "" {
			note = strings.TrimSpace(note + " The app database " + rep.AppDatabase + " was restored too.")
		} else if rep.AppSkipped != "" {
			note = strings.TrimSpace(note + " No app database was restored: " + rep.AppSkipped + ".")
		}
	}
	d := finish(DrillSucceeded, note, "", src.run.Name, &runID, rep)
	if s.o.Alerts != nil {
		if err := s.o.Alerts.Clear(rec, KeyDrillFailed); err != nil {
			s.log.Error("could not clear the restore drill alert", "err", err)
		}
	}
	if vr, ok := s.o.Metrics.(VerifyRecorder); ok && vr != nil {
		vr.RecordVerifiedRestore(*d.FinishedAt)
	}
	return d, nil
}

func (s *Scheduler) raiseDrill(ctx context.Context, msg string) {
	s.log.Error("the restore drill failed", "error", msg)
	if s.o.Alerts == nil {
		return
	}
	if err := s.o.Alerts.Raise(ctx, KeyDrillFailed, alerts.SeverityCritical, map[string]any{"error": clip(msg, 1500)}); err != nil {
		s.log.Error("could not alert admins about a failed restore drill", "err", err)
	}
}

// DrillState is what the scorecard needs to know about restore drills.
type DrillState struct {
	// Enabled is the setting.
	Enabled bool
	// LastVerified is when the latest successful drill finished.
	LastVerified *time.Time
	// AmcheckStatus and AmcheckDetail are of that drill.
	AmcheckStatus, AmcheckDetail string
	// Latest is the latest drill that ended, whatever its outcome.
	Latest *Drill
	// FirstBackup is when the oldest backup on record finished: how long
	// there has been something to verify.
	FirstBackup *time.Time
}

// ReadDrillState reads the state from the database.
func ReadDrillState(ctx context.Context, pool *pgxpool.Pool, st *settings.Store) (DrillState, error) {
	var s DrillState
	on, err := st.Bool(ctx, KeyVerifyRestore)
	if err != nil {
		// The setting is declared when the scheduler is built; without it the drill is on.
		on = true
	}
	s.Enabled = on
	err = pool.QueryRow(ctx, `
		SELECT finished_at, amcheck_status, amcheck_detail FROM deskdb.restore_drills
		WHERE status = 'succeeded' ORDER BY finished_at DESC LIMIT 1`).Scan(&s.LastVerified, &s.AmcheckStatus, &s.AmcheckDetail)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return s, err
	}
	var d Drill
	err = pool.QueryRow(ctx, `
		SELECT id::text, started_at, finished_at, status, reason, archive, error FROM deskdb.restore_drills
		WHERE finished_at IS NOT NULL ORDER BY finished_at DESC LIMIT 1`).Scan(&d.ID, &d.StartedAt, &d.FinishedAt, &d.Status, &d.Reason, &d.Archive, &d.Error)
	switch {
	case err == nil:
		s.Latest = &d
	case !errors.Is(err, pgx.ErrNoRows):
		return s, err
	}
	err = pool.QueryRow(ctx, `SELECT min(finished_at) FROM deskdb.backup_runs WHERE status = 'succeeded'`).Scan(&s.FirstBackup)
	return s, err
}

func init() {
	alerts.Define(alerts.Def{
		Key: KeyVerifyFailed, Path: "/admin/backups",
		EN: alerts.Text{
			Title: "A backup does not verify",
			Body:  "The backup was written, but reading it back found a problem with {count} copy(ies):\n{copies}\nA damaged archive cannot be restored. Run a new backup and look at the copies in the Backups section.",
		},
		DE: alerts.Text{
			Title: "Ein Backup besteht die Prüfung nicht",
			Body:  "Das Backup wurde geschrieben, aber beim Zurücklesen wurde ein Problem bei {count} Kopie(n) gefunden:\n{copies}\nEin beschädigtes Archiv lässt sich nicht wiederherstellen. Starten Sie ein neues Backup und sehen Sie sich die Kopien im Bereich Backups an.",
		},
	})
	alerts.Define(alerts.Def{
		Key: KeyDrillFailed, Path: "/admin/scorecard",
		EN: alerts.Text{
			Title: "The restore drill failed",
			Body:  "The newest backup was restored into a scratch database and did not come back sound:\n{error}\nUntil a drill succeeds, treat the backups as unproven.",
		},
		DE: alerts.Text{
			Title: "Die Wiederherstellungsprobe ist fehlgeschlagen",
			Body:  "Das neueste Backup wurde in eine Probedatenbank eingespielt und kam nicht einwandfrei zurück:\n{error}\nSolange keine Probe gelingt, gelten die Backups als unbewiesen.",
		},
	})
}

// StartVerify is what the server does once at start (M5-S06): drop the
// scratch databases of drills that did not end (only with cleanup: that needs
// the role that made them, the owner, so in the role split `deskdb maintain`
// does it; M5 review S1), and tell the metrics when the last drill succeeded.
func (s *Scheduler) StartVerify(ctx context.Context, cleanup bool) {
	if s.o.Check == nil {
		return
	}
	if cleanup {
		if err := s.CleanupScratch(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("could not drop the scratch databases of earlier restore drills", "err", err)
		}
	}
	vr, ok := s.o.Metrics.(VerifyRecorder)
	if !ok || vr == nil {
		return
	}
	var at *time.Time
	if err := s.o.Pool.QueryRow(ctx, `SELECT max(finished_at) FROM deskdb.restore_drills WHERE status = 'succeeded'`).Scan(&at); err == nil && at != nil {
		vr.RecordVerifiedRestore(*at)
	}
}
