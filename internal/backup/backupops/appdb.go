package backupops

// PC05: the archives of single app databases (docs/BACKUP.md "App
// databases"): the last backup before a drop, the list of archives that hold
// a database, and the restore of one. Scheduler implements pgconn.AppBackups.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/backup/targets"
)

// KeyAppFailed is raised while the latest backup has no good dump of an app
// database.
const KeyAppFailed = "backup.appdb_failed"

func init() {
	alerts.Define(alerts.Def{
		Key: KeyAppFailed, Path: "/admin/backups",
		EN: alerts.Text{
			Title: "An app database is not in the backup",
			Body:  "DeskDB's own data was backed up. {details}\nUntil this is solved, only older backups hold these databases (docs/BACKUP.md, \"App databases\").",
		},
		DE: alerts.Text{
			Title: "Eine App-Datenbank fehlt im Backup",
			Body:  "Die Daten von DeskDB selbst wurden gesichert. Nicht im Archiv: {databases}.\nEinzelheiten stehen beim Backup-Lauf. Bis das behoben ist, enthalten nur ältere Backups diese Datenbanken (docs/BACKUP.md, „App databases“).",
		},
	})
}

func (s *Scheduler) settleAppsAlert(ctx context.Context, tr backup.Trailer) {
	if s.o.Alerts == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	var failed []string
	for _, d := range tr.AppDatabases {
		if d.Error != "" {
			failed = append(failed, d.Database)
		}
	}
	var err error
	if len(failed) == 0 {
		err = s.o.Alerts.Clear(ctx, KeyAppFailed)
	} else {
		err = s.o.Alerts.Raise(ctx, KeyAppFailed, alerts.SeverityWarning, map[string]any{
			"databases": strings.Join(failed, ", "), "details": clip(tr.AppDatabasesWarning(), 1500),
		})
	}
	if err != nil {
		s.log.Error("could not settle the alert about app databases in the backup", "err", err)
	}
}

// FinalBackup writes an archive of one app database to the primary target and
// to every further one, as a backup of the instance does, and reads it back.
// It fails when the primary copy is not good.
func (s *Scheduler) FinalBackup(ctx context.Context, database string) error {
	cfg, err := s.dest.Config(ctx)
	if err != nil {
		return err
	}
	tg, err := s.dest.Target(ctx, cfg)
	if err != nil {
		return err
	}
	ks, err := s.dest.KeySource(ctx, cfg)
	if err != nil {
		return err
	}
	keyID := ""
	if len(ks.RecoveryKeys) > 0 {
		keyID = ks.RecoveryKeys[0].ID()
	}
	name := appArchiveName(database, s.o.Now(), uuid.New(), cfg.Encryption != crypt.EncryptionNone)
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
			return err
		}
		w = enc
	}
	if _, err := s.o.Engine.BackupApp(ctx, w, database); err != nil {
		return err
	}
	if enc != nil {
		if err := enc.Close(); err != nil {
			return err
		}
	}
	receipt, err := up.Commit(ctx)
	committed = true
	if err != nil {
		return err
	}

	// check reads a copy back and records it; a bad one is deleted, so that a
	// second attempt does not leave it behind.
	keys := s.dest.ReadKeys(ctx)
	rec := context.WithoutCancel(ctx)
	check := func(tg targets.Target, target *uuid.UUID, label, kind string, got targets.Receipt, cause error) error {
		if cause == nil && s.o.Check != nil {
			if _, cause = s.readBack(ctx, tg, name, keys); cause != nil {
				cause = fmt.Errorf("the archive does not verify: %w", cause)
				_ = tg.Delete(rec, name)
			}
		}
		status, text, location := "succeeded", "", ""
		if cause != nil {
			status, text = "failed", clip(cause.Error(), 2000)
		}
		if tg != nil {
			location = tg.Location(name)
		}
		if _, err := s.o.Pool.Exec(rec, `
			INSERT INTO deskdb.app_database_archives (database_name, target_id, label, kind, status, name, location, encryption,
				recovery_key_id, size_bytes, sha256, error, finished_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`, database, target, label, kind, status, name, location,
			cfg.Encryption, keyID, got.Size, got.SHA256, text, s.o.Now()); err != nil {
			return errors.Join(cause, fmt.Errorf("backup: record the archive of %s: %w", database, err))
		}
		return cause
	}
	if err := check(tg, nil, "", tg.Kind(), receipt, nil); err != nil {
		return err
	}
	for _, e := range extras {
		var got targets.Receipt
		if !e.done {
			got, e.err = e.up.Commit(rec)
			e.done = true
		}
		if err := check(e.tg, &e.row.ID, e.row.Name, e.row.Kind, got, e.err); err != nil {
			s.log.Warn("a copy of the last backup of an app database failed", "database", database, "target", e.row.Name, "err", err)
		}
	}
	s.log.Info("backed up an app database before its drop", "database", database, "archive", name)
	s.pruneApps(ctx, tg, extras, cfg.Retention)
	return nil
}

// appArchiveName names the archive of one app database.
func appArchiveName(database string, at time.Time, id uuid.UUID, encrypted bool) string {
	return strings.Replace(archiveName(at, id, encrypted), archivePrefix, archivePrefix+strings.ReplaceAll(database, "_", "-")+"-", 1)
}

// keepApp applies the retention to the archive of one app database. It is no
// member of the series of backups, so it stays as long as a backup of the
// same moment could: while fewer than Last backups are newer, or for the days,
// weeks and months that the rules cover.
func keepApp(r destinations.Retention, age time.Duration, newer int) bool {
	const day = 24 * time.Hour
	return r.Unlimited() || newer < r.Last || age < max(time.Duration(r.Daily)*day, time.Duration(r.Weekly)*7*day, time.Duration(r.Monthly)*31*day)
}

// pruneApps applies the retention to the archives of app databases in every
// target of a run.
func (s *Scheduler) pruneApps(ctx context.Context, primary targets.Target, extras []*extra, r destinations.Retention) []string {
	var warnings []string
	prune := func(tg targets.Target, id *uuid.UUID, label string) {
		if err := s.pruneAppTarget(ctx, tg, id, r); err != nil {
			s.log.Warn("pruning the archives of app databases failed", "target", label, "err", err)
			warnings = append(warnings, "Pruning the archives of app databases on "+label+" failed: "+err.Error())
		}
	}
	prune(primary, nil, "the primary target")
	for _, e := range extras {
		if e.tg != nil {
			prune(e.tg, &e.row.ID, e.row.Name)
		}
	}
	return warnings
}

func (s *Scheduler) pruneAppTarget(ctx context.Context, tg targets.Target, id *uuid.UUID, r destinations.Retention) error {
	type archive struct {
		ID             uuid.UUID
		Name, Location string
		Finished       time.Time
		Newer          int
	}
	rows, err := s.o.Pool.Query(ctx, `
		SELECT a.id, a.name, a.location, a.finished_at,
		       (SELECT count(*) FROM deskdb.backup_runs b WHERE b.status = 'succeeded' AND b.finished_at > a.finished_at)::int
		FROM deskdb.app_database_archives a
		WHERE a.status = 'succeeded' AND a.pruned_at IS NULL AND a.missing_at IS NULL AND a.target_id IS NOT DISTINCT FROM $1`, id)
	if err != nil {
		return err
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[archive])
	if err != nil || len(all) == 0 {
		return err
	}
	listing, err := tg.List(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, a := range all {
		if tg.Location(a.Name) != a.Location || !targets.OwnArchive(a.Name) {
			continue // in a directory or bucket used before
		}
		column := ""
		if !slices.ContainsFunc(listing, func(o targets.Object) bool { return o.Name == a.Name }) {
			column = "missing_at"
		} else if !keepApp(r, s.o.Now().Sub(a.Finished), a.Newer) {
			if err := tg.Delete(ctx, a.Name); err != nil {
				errs = append(errs, err)
				continue
			}
			column = "pruned_at"
		}
		if column != "" {
			_, err := s.o.Pool.Exec(ctx, `UPDATE deskdb.app_database_archives SET `+column+` = now() WHERE id = $1`, a.ID)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// AppArchives lists the stored archives that hold an app database, the newest
// first.
func (s *Scheduler) AppArchives(ctx context.Context, database string) ([]api.AppDatabaseArchive, error) {
	rows, err := s.o.Pool.Query(ctx, `
		SELECT * FROM (
			SELECT r.id, 'instance' AS kind, r.finished_at, r.name, COALESCE(r.size_bytes, 0) AS size
			FROM deskdb.backup_runs r
			WHERE r.status = 'succeeded' AND $1 = ANY (r.app_databases) AND (r.pruned_at IS NULL AND r.missing_at IS NULL
				OR EXISTS (SELECT 1 FROM deskdb.backup_run_targets c JOIN deskdb.backup_targets t ON t.id = c.target_id
				           WHERE c.run_id = r.id AND c.status = 'succeeded' AND c.pruned_at IS NULL AND c.missing_at IS NULL))
			UNION ALL
			SELECT * FROM (
				SELECT DISTINCT ON (name) id, 'final', finished_at, name, COALESCE(size_bytes, 0)
				FROM deskdb.app_database_archives
				WHERE database_name = $1 AND status = 'succeeded' AND pruned_at IS NULL AND missing_at IS NULL
				ORDER BY name, target_id NULLS FIRST) f
		) x ORDER BY finished_at DESC, id DESC LIMIT 200`, database)
	if err != nil {
		return nil, fmt.Errorf("backup: list the archives of %s: %w", database, err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[api.AppDatabaseArchive])
	if err != nil {
		return nil, fmt.Errorf("backup: list the archives of %s: %w", database, err)
	}
	return out, nil
}

// RestoreApp restores one app database from the archive with an id that
// AppArchives gave, from the first target that can hand it over.
func (s *Scheduler) RestoreApp(ctx context.Context, archive uuid.UUID, database string) error {
	if s.o.Check == nil || s.o.Check.Apps == nil {
		return backup.ErrAppsUnavailable
	}
	sources, err := s.appSources(ctx, archive, database)
	if err != nil {
		return err
	}
	if len(sources) == 0 {
		return errors.New("no backup target holds the archive any more")
	}
	var errs []error
	for _, src := range sources {
		rc, _, err := src.tg.Open(ctx, src.run.Name)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s cannot be read from %s: %w", src.run.Name, src.label, err))
			continue
		}
		_, err = s.o.Check.RestoreApp(ctx, rc, s.dest.ReadKeys(ctx), database, s.o.Check.Apps)
		_ = rc.Close()
		if err != nil {
			errs = append(errs, fmt.Errorf("%s on %s: %w", src.run.Name, src.label, err))
			if ctx.Err() != nil {
				break
			}
			continue // another copy may be sound
		}
		s.log.Info("restored an app database", "database", database, "archive", src.run.Name, "target", src.label)
		return nil
	}
	return errors.Join(errs...)
}

func (s *Scheduler) appSources(ctx context.Context, id uuid.UUID, database string) ([]archiveSource, error) {
	find, err := s.archiveFinder(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.o.Pool.Query(ctx, `
		SELECT a.name, a.location, a.label, COALESCE(a.target_id::text, '') FROM deskdb.app_database_archives a
		WHERE a.name = (SELECT name FROM deskdb.app_database_archives WHERE id = $1 AND database_name = $2)
		  AND a.status = 'succeeded' AND a.pruned_at IS NULL AND a.missing_at IS NULL ORDER BY a.target_id NULLS FIRST`, id, database)
	if err != nil {
		return nil, err
	}
	type copied struct{ Name, Location, Label, Target string }
	finals, err := pgx.CollectRows(rows, pgx.RowToStructByPos[copied])
	if err != nil {
		return nil, err
	}
	if len(finals) == 0 {
		run, err := s.RunByID(ctx, id)
		if err != nil {
			return nil, err
		}
		out, err := find.ofRun(ctx, run)
		if len(out) > 0 {
			return out, nil
		}
		return nil, err
	}
	var out []archiveSource
	var last error
	for _, c := range finals {
		src := archiveSource{run: BackupRun{Name: c.Name}, label: c.Label}
		if c.Target == "" {
			src.tg, src.label = find.primary(ctx, c.Name, c.Location), "the primary target"
		} else if src.tg, err = find.further(ctx, c.Target); err != nil {
			last = err
			continue
		}
		if src.tg != nil {
			out = append(out, src)
		}
	}
	if len(out) > 0 {
		return out, nil
	}
	return nil, last
}
