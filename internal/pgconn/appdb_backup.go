package pgconn

// PC05: the last backup before a drop, and the restore of one app database.
// Both can take hours. They are jobs of their own in maintain, so that the
// work on other logins (KindApply, one at a time, ten minutes) goes on.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/admin/adminroute"
	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
)

const (
	// KindFinalBackup backs up an app database that is being dropped.
	KindFinalBackup = "pgconn.final_backup"
	// KindRestore restores an app database from an archive.
	KindRestore = "pgconn.restore"
)

// errAwaitsBackup: the drop goes on when the last backup is stored.
var errAwaitsBackup = errors.New("pgconn: the last backup of the database is not stored yet")

type restoreArgs struct {
	ID     uuid.UUID `json:"id"`
	Backup uuid.UUID `json:"backup"`
}

// SetBackups sets what stores and reads archives. Until it is set, a drop
// makes no backup. Call it before the queue starts.
func (a *AppDatabases) SetBackups(b AppBackups) { a.backups = b }

// Apps is what the backup engine reaches the app databases through.
func (a *AppDatabases) Apps() *Apps { return a.apps }

func (a *AppDatabases) registerBackups(queue *jobs.Queue) {
	a.apps = &Apps{m: a.s.Manager}
	login := jobs.Register(queue, KindDumpLogin, jobs.KindOptions{
		MaxAttempts: 3, Timeout: 2 * time.Minute, Backoff: 5 * time.Second, Priority: 10,
		ReadOnly: jobs.ReadOnlyKeep, ScrubOnEnd: []string{"verifier"},
	}, a.apps.runDumpLogin)
	a.apps.login = &login
	// It writes one archive, as a backup does.
	a.final = jobs.Register(queue, KindFinalBackup, jobs.KindOptions{
		MaxAttempts: 8, Timeout: 12 * time.Hour, Backoff: time.Minute, MaxBackoff: 2 * time.Hour, MaxConcurrent: 1,
		ReadOnly: jobs.ReadOnlyBackup,
	}, a.runFinalBackup)
	// More than one attempt only for a process that stops in the middle.
	a.restored = jobs.Register(queue, KindRestore, jobs.KindOptions{
		MaxAttempts: 3, Timeout: 12 * time.Hour, MaxConcurrent: 1,
	}, a.runRestore)
}

// awaitBackup says whether a drop has to wait for the last backup, and queues
// its job when there is none.
func (a *AppDatabases) awaitBackup(ctx context.Context, l Login) (bool, error) {
	if a.backups == nil {
		return false, nil
	}
	pool := a.s.Manager.pool
	var need, queued bool
	err := pool.QueryRow(ctx, `
		SELECT final_backup_at IS NULL AND NOT no_final_backup,
		       EXISTS (SELECT 1 FROM deskdb.jobs WHERE kind = $2 AND state IN ('queued', 'running', 'failed') AND payload->>'loginId' = $1::text)
		FROM deskdb.app_databases WHERE login_id = $1::uuid`, l.ID, KindFinalBackup).Scan(&need, &queued)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil // a login without an app database of this package
	}
	if err != nil {
		return false, fmt.Errorf("pgconn: look for the last backup: %w", err)
	}
	if !need || queued {
		return need, nil
	}
	_, err = a.final.Enqueue(ctx, pool, applyArgs{LoginID: l.ID})
	return true, err
}

func (a *AppDatabases) runFinalBackup(ctx context.Context, job jobs.Job[applyArgs]) error {
	return a.BackUpBeforeDrop(ctx, job.Args.LoginID)
}

// BackUpBeforeDrop is the job KindFinalBackup: it stores the last backup of
// the database of a login that is being dropped, and lets the drop go on.
func (a *AppDatabases) BackUpBeforeDrop(ctx context.Context, login uuid.UUID) error {
	m := a.s.Manager
	if err := m.ready(ctx); err != nil {
		return err
	}
	l, err := readLogin(ctx, m.pool, login, "")
	if kernel.AsNotFound(err) {
		return jobs.Skip("the database is gone")
	}
	if err != nil {
		return err
	}
	if l.State != StateDropping || a.backups == nil {
		return jobs.Skip("the database is not being dropped")
	}
	if err := l.validate(); err != nil {
		return jobs.Permanent(err)
	}
	var need bool
	if err := m.pool.QueryRow(ctx, `SELECT final_backup_at IS NULL AND NOT no_final_backup FROM deskdb.app_databases WHERE login_id = $1`, l.ID).
		Scan(&need); err != nil {
		return fmt.Errorf("pgconn: look for the last backup: %w", err)
	}
	have, err := databaseOwner(ctx, m.pool, l.Database)
	if err != nil {
		return err
	}
	if need && have == l.Role {
		if err := a.backups.FinalBackup(ctx, l.Database); err != nil {
			if !errors.Is(ctx.Err(), context.Canceled) {
				_, _ = m.pool.Exec(context.WithoutCancel(ctx), `UPDATE deskdb.pg_logins SET last_error = $2 WHERE id = $1`,
					l.ID, safeText("the last backup failed: "+err.Error()))
			}
			return fmt.Errorf("pgconn: back up the database before dropping it: %w", err)
		}
	}
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE deskdb.app_databases SET final_backup_at = now() WHERE login_id = $1`, l.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.pg_logins SET last_error = '' WHERE id = $1`, l.ID); err != nil {
			return err
		}
		_, err := m.apply.Enqueue(ctx, tx, applyArgs{LoginID: l.ID})
		return err
	})
}

// skipFinalBackup lets a drop go on without the last backup.
func (a *AppDatabases) skipFinalBackup(ctx context.Context, tx pgx.Tx, r appRow) error {
	if _, err := tx.Exec(ctx, `UPDATE deskdb.app_databases SET no_final_backup = true WHERE id = $1`, r.ID); err != nil {
		return err
	}
	if r.State != "dropping" {
		return nil // drop queues the job
	}
	_, err := a.s.Manager.apply.Enqueue(ctx, tx, applyArgs{LoginID: r.LoginID})
	return err
}

func (a *AppDatabases) runRestore(ctx context.Context, job jobs.Job[restoreArgs]) error {
	return a.RestoreFrom(ctx, job.ID, job.Args.ID, job.Args.Backup)
}

// RestoreFrom is the job KindRestore: it replaces an app database with its
// copy in an archive and records how that ended. A job that runs again after
// its copy was put in place only finishes the rest: the database may have been
// written to since.
func (a *AppDatabases) RestoreFrom(ctx context.Context, job, id, archive uuid.UUID) error {
	m := a.s.Manager
	r, err := readApp(ctx, m.pool, id, "")
	if kernel.AsNotFound(err) {
		return jobs.Skip("the database is gone")
	}
	if err != nil {
		return err
	}
	note := func(state, text string) error {
		_, err := m.pool.Exec(context.WithoutCancel(ctx), `
			UPDATE deskdb.app_databases SET restore_state = $2, restore_error = $3, restore_at = now() WHERE id = $1`, r.ID, state, safeText(text))
		return err
	}
	swapped := func() (done bool, err error) {
		err = m.pool.QueryRow(context.WithoutCancel(ctx), `SELECT restored_job IS NOT DISTINCT FROM $2::uuid FROM deskdb.app_databases WHERE id = $1`, r.ID, job).Scan(&done)
		return done, err
	}
	done, err := swapped()
	if err != nil {
		return fmt.Errorf("pgconn: look for what the restore did: %w", err)
	}
	if !done && (a.backups == nil || r.State != "active") {
		// Said, so that it does not stay "queued" for ever.
		if err := note("failed", "the database could not be restored in its state"); err != nil {
			return err
		}
		return jobs.Skip("the database cannot be restored now")
	}
	if !done {
		if err := note("running", ""); err != nil {
			return err
		}
		if err := a.backups.RestoreApp(withRestoreJob(ctx, job), archive, "app_"+r.Slug); err != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				return err // a shutdown: the next process starts again
			}
			// The connection may have been lost after the swap.
			if done, serr := swapped(); serr != nil || !done {
				return jobs.Permanent(errors.Join(err, note("failed", err.Error())))
			}
		}
	}
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		// A login that was switched off because its database was missing.
		l, err := readLogin(ctx, tx, r.LoginID, "FOR UPDATE")
		if err != nil {
			return err
		}
		if !l.NeedsPassword && (l.State == StateFailed || l.State == StateDisabled && l.DisabledReason == ReasonCheck) {
			return a.s.Logins.Enable(ctx, tx, l.ID)
		}
		return nil
	})
	if err != nil {
		m.log.Warn("pgconn: the login of a restored app database was not switched on", "database", "app_"+r.Slug, "err", err)
	}
	if _, err := a.job.Enqueue(ctx, m.pool, struct{}{}); err != nil {
		m.log.Warn("pgconn: could not queue the check of the app databases", "err", err)
	}
	return note("done", "")
}

type listArchivesInput struct {
	Name string `query:"name" pattern:"^[a-z][a-z0-9_]{0,40}$" doc:"The app database's name, without app_. Required. It need not exist any more."`
}
type archivesOut struct{ Body api.AppDatabaseArchives }

type restoreBackupInput struct {
	ID   uuid.UUID `path:"databaseId"`
	Body api.AppDatabaseRestore
}

type startEmptyInput struct {
	ID   uuid.UUID `path:"databaseId"`
	Body api.AppDatabaseStartEmpty
}

func (a *AppDatabases) registerBackupRoutes(srv *httpx.Server, root, one string) {
	httpx.Register(srv, adminroute.Operation(http.MethodGet, root+"/backups", "listAppDatabaseBackups",
		"The stored archives that hold an app database, also one that was dropped"), adminroute.Guard(a.listArchives))
	httpx.Register(srv, adminroute.Operation(http.MethodPost, one+"/restore-backup", "restoreAppDatabaseBackup",
		"Replace the database with its copy in an archive; its name has to be typed"), adminroute.Guard(a.restoreBackup))
	httpx.Register(srv, adminroute.Operation(http.MethodPost, one+"/start-empty", "startAppDatabaseEmpty",
		"Give up the content of a database that is missing on the server; its name has to be typed"), adminroute.Guard(a.startEmpty))
}

func (a *AppDatabases) archives(ctx context.Context, database string) ([]api.AppDatabaseArchive, error) {
	if a.backups == nil {
		return []api.AppDatabaseArchive{}, nil
	}
	return a.backups.AppArchives(ctx, database)
}

func (a *AppDatabases) listArchives(ctx context.Context, in *listArchivesInput, _ auth.Actor) (*archivesOut, error) {
	// Checked here, so that others than admins learn nothing from a 422.
	database, err := DatabaseName(in.Name)
	if err != nil {
		return nil, httpx.Err(&kernel.InvalidError{Reason: err.Error(), Field: "name"})
	}
	all, err := a.archives(ctx, database)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &archivesOut{Body: api.AppDatabaseArchives{Archives: append([]api.AppDatabaseArchive{}, all...)}}, nil
}

func confirmed(typed, slug, why string) error {
	if typed == "app_"+slug {
		return nil
	}
	return &kernel.InvalidError{Reason: "Type the database's name, app_" + slug + ", " + why, Field: "confirmDatabase"}
}

func (a *AppDatabases) restoreBackup(ctx context.Context, in *restoreBackupInput, actor auth.Actor) (*appDatabaseOut, error) {
	if err := auth.RequireRecent(actor); err != nil {
		return nil, httpx.Err(err)
	}
	r, err := readApp(ctx, a.s.pool, in.ID, "")
	if err != nil {
		return nil, httpx.Err(err)
	}
	if err := confirmed(in.Body.ConfirmDatabase, r.Slug, "to replace it."); err != nil {
		return nil, httpx.Err(err)
	}
	all, err := a.archives(ctx, "app_"+r.Slug)
	if err != nil {
		return nil, httpx.Err(err)
	}
	at := slices.IndexFunc(all, func(x api.AppDatabaseArchive) bool { return x.ID == in.Body.BackupID })
	if at < 0 {
		return nil, httpx.Err(&kernel.InvalidError{Reason: "No stored backup with this id holds app_" + r.Slug + ".", Field: "backupId"})
	}
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		r, err := forAppChange(ctx, tx, in.ID)
		if err != nil {
			return err
		}
		if r.State == "disabled" {
			return kernel.Conflict("This database is to be deleted. Restore it first.")
		}
		if err := a.s.Logins.require(ctx, tx, true); err != nil {
			return err
		}
		if busy, err := a.restoring(ctx, tx, in.ID); err != nil {
			return err
		} else if busy {
			return kernel.Conflict("This database is being restored already.")
		}
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.app_databases SET restore_state = 'queued', restore_error = '', restore_at = now() WHERE id = $1`, in.ID); err != nil {
			return err
		}
		if _, err := a.restored.Enqueue(ctx, tx, restoreArgs{ID: in.ID, Backup: in.Body.BackupID}); err != nil {
			return err
		}
		return recordApp(ctx, tx, audit.AppDatabaseRestoreBackup, &actor.UserID, in.ID, r.Slug,
			map[string]any{"backupId": in.Body.BackupID.String(), "archive": all[at].Name})
	})
	if err != nil {
		return nil, err
	}
	return a.answer(ctx, in.ID)
}

func (a *AppDatabases) restoring(ctx context.Context, q db.Querier, id uuid.UUID) (bool, error) {
	var busy bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.jobs WHERE kind = $1 AND state IN ('queued', 'running', 'failed')
		AND payload->>'id' = $2::text)`, KindRestore, id.String()).Scan(&busy)
	return busy, err
}

func (a *AppDatabases) startEmpty(ctx context.Context, in *startEmptyInput, actor auth.Actor) (*appDatabaseOut, error) {
	if err := auth.RequireRecent(actor); err != nil {
		return nil, httpx.Err(err)
	}
	err := a.inTx(ctx, func(tx pgx.Tx) error {
		r, err := forAppChange(ctx, tx, in.ID)
		if err != nil {
			return err
		}
		if err := confirmed(in.Body.ConfirmDatabase, r.Slug, "to start with an empty one."); err != nil {
			return err
		}
		if !r.Missing {
			return kernel.Conflict("The database is on the server.")
		}
		if r.State == "disabled" {
			return kernel.Conflict("This database is to be deleted. Restore it first.")
		}
		if busy, err := a.restoring(ctx, tx, in.ID); err != nil {
			return err
		} else if busy {
			return kernel.Conflict("This database is being restored.")
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.app_databases SET provisioned_at = NULL, size_bytes = NULL, measured_at = NULL WHERE id = $1`, in.ID); err != nil {
			return err
		}
		if err := recordApp(ctx, tx, audit.AppDatabaseStartEmpty, &actor.UserID, in.ID, r.Slug, nil); err != nil {
			return err
		}
		l, err := a.s.Logins.Get(ctx, tx, r.LoginID)
		if err != nil || l.NeedsPassword {
			return err // the next new password makes it
		}
		if l.State == StateDisabled || l.State == StateFailed {
			return a.s.Logins.Enable(ctx, tx, r.LoginID)
		}
		return a.s.Logins.Refresh(ctx, tx, r.LoginID)
	})
	if err != nil {
		return nil, err
	}
	return a.answer(ctx, in.ID)
}
