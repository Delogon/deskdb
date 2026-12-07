// Package upgrade runs the safe upgrade of a database: list the pending
// migrations, run the pre-flight checks, offer a backup, apply the migrations
// and bring the data layout up to date. `deskdb migrate` and the server's
// automatic migration at start-up (DESKDB_AUTO_MIGRATE) both use it.
package upgrade

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/db"
)

// keepBackups is how many automatic pre-upgrade backups stay in the default
// backup directory. Older ones are removed after a new one succeeded.
const keepBackups = 5

// backupPrefix names the archives that Run writes to the default directory.
const backupPrefix = "deskdb-pre-upgrade-"

// Options controls one run.
type Options struct {
	Pool *pgxpool.Pool
	// Engine writes the backup. Without it no backup can be taken, and Run
	// refuses to upgrade an existing database unless NoBackup is set.
	Engine *backup.Engine
	// DataDir is DESKDB_DATA_DIR. Automatic backups go to its backups
	// directory.
	DataDir string
	Log     *slog.Logger
	// Out receives the progress report. Nil discards it.
	Out io.Writer

	// BackupPath writes the backup there instead of the default directory.
	BackupPath string
	// KeySource, when set, returns how the backup is encrypted (M5-S04). It
	// is called before anything is changed; an error stops the upgrade like
	// any other failed pre-flight check. Without it the backup is written
	// unencrypted.
	KeySource func(ctx context.Context) (backup.KeySource, string, error)
	// NoBackup skips the backup.
	NoBackup bool
	// Yes answers every question with its default: apply, and take a backup
	// to the default directory unless BackupPath or NoBackup say otherwise.
	Yes bool
	// DryRun applies the migrations in a transaction and rolls it back.
	DryRun bool
	// Confirm asks a yes/no question and returns the answer. It is nil when
	// there is nobody to ask; Run then needs Yes.
	Confirm func(question string, defaultYes bool) (bool, error)
}

// Result reports what a run did.
type Result struct {
	// Pending are the migrations that were pending when the run started.
	Pending []db.Migration
	// Applied are the versions applied (empty for a dry run).
	Applied []int64
	// BackupPath is the archive written before the upgrade, if any.
	BackupPath string
	// LayoutFrom and LayoutTo are the data layout before and after.
	LayoutFrom, LayoutTo int
}

// Run upgrades the database. It returns an error, and changes nothing, when a
// pre-flight check fails or the person declines.
func Run(ctx context.Context, o Options) (*Result, error) {
	out := o.Out
	if out == nil {
		out = io.Discard
	}
	m, err := db.LoadMigrations()
	if err != nil {
		return nil, err
	}
	pending, checks, err := m.Preflight(ctx, o.Pool)
	if err != nil {
		return nil, err
	}
	res := &Result{Pending: pending}

	existing, err := hasData(ctx, o.Pool)
	if err != nil {
		return nil, err
	}
	backingUp := !o.NoBackup && !o.DryRun && existing && len(pending) > 0

	if len(pending) == 0 {
		failed := failures(checks)
		if failed != nil {
			printChecks(out, checks)
			return nil, failed
		}
		from, to, err := db.UpgradeLayout(ctx, o.Pool)
		if err != nil {
			return nil, err
		}
		res.LayoutFrom, res.LayoutTo = from, to
		if from != to {
			_, _ = fmt.Fprintf(out, "Data layout upgraded from %d to %d\n", from, to)
		} else {
			_, _ = fmt.Fprintln(out, "Database is up to date")
		}
		return res, nil
	}

	_, _ = fmt.Fprintf(out, "%d pending migration(s):\n", len(pending))
	for _, p := range pending {
		_, _ = fmt.Fprintf(out, "  %s\n", p.Name)
	}

	backupDir := ""
	backupFile := o.BackupPath
	var keys backup.KeySource
	if backingUp {
		if backupFile == "" {
			backupDir = filepath.Join(o.DataDir, "backups")
			backupFile = filepath.Join(backupDir, backupPrefix+time.Now().UTC().Format("20060102T150405Z")+".tar.gz")
		}
		checks = append(checks, o.toolsCheck(ctx), o.diskCheck(ctx, filepath.Dir(backupFile)))
		if o.KeySource != nil {
			c := db.Check{Name: "backup encryption", OK: true}
			if keys, c.Detail, err = o.KeySource(ctx); err != nil {
				c.OK, c.Detail = false, err.Error()+" (or upgrade without a backup: --no-backup)"
			}
			checks = append(checks, c)
		}
		if keys.Enabled() && o.BackupPath == "" {
			backupFile += ".enc"
		}
	}
	printChecks(out, checks)
	if failed := failures(checks); failed != nil {
		return nil, failed
	}

	if o.DryRun {
		applied, err := m.DryRun(ctx, o.Pool)
		if err != nil {
			return nil, fmt.Errorf("dry run failed, nothing was changed: %w", err)
		}
		_, _ = fmt.Fprintf(out, "Dry run: %d migration(s) apply cleanly; the transaction was rolled back and nothing was changed\n", len(applied))
		return res, nil
	}

	if !o.Yes {
		ok, err := o.ask(fmt.Sprintf("Apply %d migration(s)?", len(pending)), false)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errors.New("cancelled, nothing was changed")
		}
		if backingUp && o.BackupPath == "" {
			ok, err := o.ask("Take a backup first?", true)
			if err != nil {
				return nil, err
			}
			if !ok {
				backingUp = false
			}
		}
	}

	if backingUp {
		if o.Engine == nil {
			return nil, errors.New("no backup engine is configured; pass --no-backup to upgrade without a backup")
		}
		if err := os.MkdirAll(filepath.Dir(backupFile), 0o700); err != nil {
			return nil, fmt.Errorf("create the backup directory: %w", err)
		}
		_, _ = fmt.Fprintf(out, "Backing up to %s ...\n", backupFile)
		var err error
		if keys.Enabled() {
			_, err = o.Engine.BackupToFileEncrypted(ctx, backupFile, backup.Instance(), keys)
		} else {
			_, err = o.Engine.BackupToFile(ctx, backupFile, backup.Instance())
		}
		if err != nil {
			return nil, fmt.Errorf("backup failed, nothing was changed (use --no-backup to skip it): %w", err)
		}
		res.BackupPath = backupFile
		_, _ = fmt.Fprintf(out, "Backup written: %s\n", backupFile)
		if backupDir != "" {
			prune(backupDir, o.Log)
		}
	}

	applied, err := m.Apply(ctx, o.Pool)
	res.Applied = applied
	if err != nil {
		hint := ""
		if res.BackupPath != "" {
			hint = fmt.Sprintf("\nThe backup taken before the upgrade is %s; restore it with `deskdb restore --force-replace`", res.BackupPath)
		}
		return res, fmt.Errorf("%w%s", err, hint)
	}
	for _, mig := range pending {
		for _, v := range applied {
			if mig.Version == v {
				_, _ = fmt.Fprintf(out, "Applied %d (%s)\n", mig.Version, mig.Name)
			}
		}
	}
	from, to, err := db.UpgradeLayout(ctx, o.Pool)
	res.LayoutFrom, res.LayoutTo = from, to
	if err != nil {
		return res, err
	}
	if from != to {
		_, _ = fmt.Fprintf(out, "Data layout upgraded from %d to %d\n", from, to)
	}
	if o.Log != nil {
		o.Log.Info("migrations applied", "count", len(applied))
	}
	return res, nil
}

func (o Options) ask(question string, defaultYes bool) (bool, error) {
	if o.Confirm == nil {
		return false, errors.New("there is nobody to ask: pass --yes to apply without asking (and --backup=PATH or --no-backup to choose about the backup)")
	}
	return o.Confirm(question, defaultYes)
}

// toolsCheck verifies that pg_dump and pg_restore can be used, so that the
// problem shows before the backup offer and not after the questions.
func (o Options) toolsCheck(ctx context.Context) db.Check {
	c := db.Check{Name: "backup tools", OK: true, Detail: "pg_dump and pg_restore found"}
	if o.Engine == nil || o.Engine.Tools == nil {
		return c
	}
	info, err := o.Engine.Tools.Check(ctx)
	if err != nil {
		c.OK = false
		c.Detail = err.Error() + " (or upgrade without a backup: --no-backup)"
		return c
	}
	c.Detail = fmt.Sprintf("pg_dump %d for PostgreSQL %d", info.ClientMajor, info.ServerMajor)
	return c
}

// diskCheck verifies that the filesystem of the backup has room for the
// archive: about the size of the database, plus, with local attachment
// storage, every file of the attachment directory (attachments and the stored
// snapshot archives, which a whole-instance backup includes as they are), plus
// a margin. The database part of the archive is smaller than the database's
// files on disk, so this errs on the safe side.
func (o Options) diskCheck(ctx context.Context, dir string) db.Check {
	c := db.Check{Name: "free disk", OK: true, Detail: "enough space for the backup"}
	var dbSize int64
	if err := o.Pool.QueryRow(ctx, `SELECT pg_database_size(current_database())`).Scan(&dbSize); err != nil {
		c.Detail = "the database size is unknown; free space not checked"
		return c
	}
	var files int64
	if o.Engine == nil || o.Engine.Attachments.Backend != "s3" {
		var err error
		if files, err = backup.LocalFileBytes(o.DataDir); err != nil {
			c.Detail = "the size of the attachment directory is unknown (" + err.Error() + "); free space not checked"
			return c
		}
	}
	size := backupEstimate(dbSize, files)
	// The directory may not exist yet: measure its nearest existing parent.
	probe := dir
	for {
		if _, err := os.Stat(probe); err == nil || filepath.Dir(probe) == probe {
			break
		}
		probe = filepath.Dir(probe)
	}
	free := backup.FreeBytes(probe)
	if free < 0 {
		c.Detail = "free space is not checked on this platform"
		return c
	}
	what := fmt.Sprintf("the database is %d MB and the attachment files %d MB", dbSize>>20, files>>20)
	if free < size {
		c.OK = false
		c.Detail = fmt.Sprintf("%s has %d MB free, the backup needs about %d MB (%s): free some space, or write the backup elsewhere with --backup=PATH, or skip it with --no-backup",
			probe, free>>20, size>>20, what)
		return c
	}
	c.Detail = fmt.Sprintf("%d MB free for a backup of about %d MB (%s)", free>>20, size>>20, what)
	return c
}

// backupEstimate is the room a whole-instance backup needs: the database and
// the local files, with a margin of a tenth and at least 64 MB for the
// archive's own overhead and whatever is written meanwhile.
func backupEstimate(dbBytes, fileBytes int64) int64 {
	sum := dbBytes + fileBytes
	return sum + max(sum/10, 64<<20)
}

// hasData reports whether the database already holds a DeskDB schema with
// applied migrations, which is what a backup would protect.
func hasData(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
	var present bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('deskdb.schema_migrations') IS NOT NULL`).Scan(&present); err != nil {
		return false, fmt.Errorf("inspect the database: %w", err)
	}
	if !present {
		return false, nil
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.schema_migrations`).Scan(&n); err != nil {
		return false, fmt.Errorf("inspect the database: %w", err)
	}
	return n > 0, nil
}

func failures(checks []db.Check) error {
	var msgs []string
	for _, c := range checks {
		if !c.OK {
			msgs = append(msgs, fmt.Sprintf("%s: %s", c.Name, c.Detail))
		}
	}
	if len(msgs) == 0 {
		return nil
	}
	return fmt.Errorf("pre-flight checks failed, nothing was changed:\n  %s", strings.Join(msgs, "\n  "))
}

func printChecks(out io.Writer, checks []db.Check) {
	_, _ = fmt.Fprintln(out, "Pre-flight checks:")
	for _, c := range checks {
		mark := "ok  "
		if !c.OK {
			mark = "FAIL"
		}
		_, _ = fmt.Fprintf(out, "  [%s] %s: %s\n", mark, c.Name, c.Detail)
	}
}

// prune removes all but the newest keepBackups automatic archives of dir.
func prune(dir string, log *slog.Logger) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), backupPrefix) && (strings.HasSuffix(e.Name(), ".tar.gz") || strings.HasSuffix(e.Name(), ".tar.gz.enc")) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names) // the timestamp sorts chronologically
	for len(names) > keepBackups {
		if err := os.Remove(filepath.Join(dir, names[0])); err != nil && log != nil {
			log.Warn("could not remove an old pre-upgrade backup", "file", names[0], "err", err)
		}
		names = names[1:]
	}
}
