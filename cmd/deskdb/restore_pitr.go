package main

// M5-S12: `deskdb restore --to '<time>'` and `deskdb restore --list-points`
// (docs/PITR.md). They extend `deskdb restore`: restoreCommand hands over
// when one of the two flags is given, so main.go needs nothing.
//
// The restore plans from a target's listing alone, because after a disk loss
// the catalogue is gone with the database. It fetches, decrypts and checks
// the base backup and the WAL into a staging directory; applying it is a
// step of PostgreSQL's side (deploy/postgres-scripts/restore-apply.sh, run by
// the all-in-one entrypoint itself), because the app may not write
// PostgreSQL's data directory.

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/pitr"
	"github.com/Delogon/deskdb/internal/recovery"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/settings"
)

// isPITRRestore reports whether the arguments ask for a point-in-time
// restore.
func isPITRRestore(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		name, _, _ := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if strings.HasPrefix(a, "-") && (name == "to" || name == "list-points") {
			return true
		}
	}
	return false
}

// pitrSource is one target that may hold the archive.
type pitrSource struct {
	label   string
	target  targets.Target
	archive *pitr.Archive
	err     error
}

func restorePITR(ctx context.Context, args []string, environ []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	fs.SetOutput(stderr)
	to := fs.String("to", "", "restore the database to this moment: 2026-03-04 09:12:00 (UTC), or RFC 3339 with an offset")
	list := fs.Bool("list-points", false, "list the moments the archive can restore to, and exit")
	from := fs.String("from", "", "read the archive from this directory instead of the configured targets")
	target := fs.String("target", "", "read the archive from the configured target with this name (default: the one that reaches furthest)")
	sysid := fs.String("system-id", "", "the cluster to restore, when the target holds more than one (default: the newest)")
	stage := fs.String("stage", "", "where to stage the restore (default: DESKDB_PITR_SPOOL/restore)")
	var kitFiles, keyFiles fileList
	fs.Var(&kitFiles, "kit", "the recovery kit file of the instance that wrote the archive; repeat it for a kit from before a key rotation")
	fs.Var(&keyFiles, "recovery-key-file", "a file holding a recovery key (deskdb-rk1-...); may be repeated")
	yes := fs.Bool("yes", false, "do not ask for confirmation")
	rest, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 0 || (*to == "") == !*list {
		return errors.New("usage: deskdb restore --list-points [--from <dir> | --target <name>] [--system-id <id>]\n" +
			"       deskdb restore --to '<time>' [--kit <file>]... [--recovery-key-file <file>]... [--from <dir> | --target <name>] [--system-id <id>] [--stage <dir>] [--yes]")
	}
	cfg, log, err := load(environ)
	if err != nil {
		return err
	}
	keyring, err := secrets.LoadDefault(cfg.SecretKey, cfg.SecretKeyFile, cfg.DataDir)
	if err != nil {
		return err
	}
	sources, err := pitrSources(ctx, cfg, keyring, stdout, *from, *target)
	if err != nil {
		return err
	}
	for i := range sources {
		s := &sources[i]
		if s.err != nil {
			continue
		}
		objs, err := s.target.List(ctx)
		if err != nil {
			s.err = err
			continue
		}
		s.archive, s.err = pitr.ReadArchive(objs, *sysid)
	}
	if *list {
		return listPoints(stdout, sources)
	}

	at, err := parseRestoreTime(*to)
	if err != nil {
		return err
	}
	src, plan, err := pickSource(sources, at)
	if err != nil {
		return err
	}
	dir := *stage
	if dir == "" {
		if cfg.PITR.Spool == "" {
			return errors.New("DESKDB_PITR_SPOOL is not set: name the staging directory with --stage <dir> (PostgreSQL's side must be able to read it)")
		}
		dir = filepath.Join(cfg.PITR.Spool, pitr.RestoreDir)
	}
	// D3: the restored cluster's secrets are sealed with the kit's secret key.
	kitKey, err := kitSecretKey(kitFiles)
	if err != nil {
		return err
	}
	keyPlan, err := planSecretKey(cfg, keyring, kitKey, func() (bool, error) { return databaseInUse(ctx, cfg) })
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "Restore to %s from %s (cluster %s)\n", at.UTC().Format(time.RFC3339), src.label, src.archive.SysID)
	_, _ = fmt.Fprintf(stdout, "  base backup: %s (ends %s)\n", strings.TrimSuffix(plan.Chain.Base.Prefix, "-"), plan.Chain.From.UTC().Format(time.RFC3339))
	_, _ = fmt.Fprintf(stdout, "  WAL files:   %d, up to %s\n", len(plan.Segments), plan.Chain.To.UTC().Format(time.RFC3339))
	_, _ = fmt.Fprintf(stdout, "  staged in:   %s\n", dir)
	if keyPlan.Install {
		_, _ = fmt.Fprintf(stdout, "  secret key:  %s\n", keyPlan.describe())
	}
	_, _ = fmt.Fprintln(stdout, "\nThe database will be replaced by its state at that moment. Every change after it is lost (the daily backups keep theirs).")
	if !*yes {
		_, _ = fmt.Fprint(stdout, "Continue? Type yes: ")
		answer, _ := bufio.NewReader(stdin).ReadString('\n')
		if strings.TrimSpace(strings.ToLower(answer)) != "yes" {
			return errors.New("restore cancelled")
		}
	}

	keys := crypt.KeySource{}
	if planEncrypted(plan) {
		rk, err := pitrRecoveryKeys(kitFiles, keyFiles)
		if err != nil {
			return err
		}
		rk = append(rk, instanceRecoveryKeys(ctx, cfg, keyring, log)()...)
		if len(rk) == 0 {
			return errors.New("the archive is encrypted with the recovery key: give the recovery kit with --kit <file>, or the key with --recovery-key-file <file>")
		}
		keys.RecoveryKeys = rk
	}
	tools := &pgtools.Tools{PgDump: cfg.PgDump}
	opts := pitr.StageOptions{Source: src.target, Keys: keys, Dir: dir, Progress: stdout}
	if info, err := tools.CheckPhysical(ctx); err == nil {
		opts.VerifyBackup = tools.VerifyBackup
		opts.WALDump = info.WALDump
	} else {
		_, _ = fmt.Fprintf(stdout, "pg_verifybackup and pg_waldump are not available (%v): the base backup is not verified again, and the restore stops at the moment.\n", err)
	}
	res, err := pitr.Stage(ctx, plan, opts)
	if err != nil {
		if errors.Is(err, crypt.ErrNoRecoveryKey) {
			return fmt.Errorf("%w\nGive the recovery kit that was current when that part was written: after a key rotation, a restore to a moment before the next base backup needs the old kit and the new one (repeat --kit)", err)
		}
		return err
	}
	_, _ = fmt.Fprintf(stdout, "\nStaged in %s (%d WAL files).\n", res.Dir, res.Segments)
	if err := installSecretKey(keyPlan, func(s string) { _, _ = fmt.Fprintln(stdout, s) }); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(stdout, "Next, with the app stopped, let PostgreSQL apply it:")
	_, _ = fmt.Fprintln(stdout, "  compose:     docker compose -f deploy/compose.yml stop postgres")
	_, _ = fmt.Fprintln(stdout, "               docker compose -f deploy/compose.yml run --rm --entrypoint /deskdb/restore-apply.sh postgres")
	_, _ = fmt.Fprintln(stdout, "               docker compose -f deploy/compose.yml up -d")
	_, _ = fmt.Fprintln(stdout, "  all-in-one:  restart the container without AIO_MODE=maintenance; it applies the stage before PostgreSQL starts.")
	_, _ = fmt.Fprintln(stdout, "The old data directory is kept beside the new one until you remove it (docs/PITR.md).")
	return nil
}

// fileList is a flag that may be given more than once.
type fileList []string

func (l *fileList) String() string { return strings.Join(*l, ",") }

func (l *fileList) Set(s string) error {
	*l = append(*l, s)
	return nil
}

// pitrRecoveryKeys reads the recovery keys of every --kit and
// --recovery-key-file. A restore to a moment after a key rotation and before
// the next base backup needs the old key for the base backup and the new one
// for the WAL after the rotation.
func pitrRecoveryKeys(kits, keyFiles []string) ([]*recovery.Key, error) {
	var out []*recovery.Key
	for _, k := range kits {
		keys, err := decryptOptions{KitFile: k}.recoveryKeys()
		if err != nil {
			return nil, err
		}
		out = append(out, keys...)
	}
	for _, k := range keyFiles {
		keys, err := decryptOptions{RecoveryKeyFile: k}.recoveryKeys()
		if err != nil {
			return nil, err
		}
		out = append(out, keys...)
	}
	return out, nil
}

// pitrSources are the places to read the archive from: --from, else the
// configured targets (when the database still has them), else the primary
// target as the environment sets it.
func pitrSources(ctx context.Context, cfg *kernel.Config, keyring *secrets.Keyring, stdout io.Writer, from, name string) ([]pitrSource, error) {
	if from != "" {
		if !filepath.IsAbs(from) {
			abs, err := filepath.Abs(from)
			if err != nil {
				return nil, err
			}
			from = abs
		}
		return []pitrSource{{label: from, target: &targets.Local{Dir: from}}}, nil
	}
	var out []pitrSource
	setup, err := configuredPITRTargets(ctx, cfg, keyring)
	if err != nil {
		t, eerr := destinations.EnvPITRTarget(ctx, cfg.Backup, cfg.DataDir)
		if eerr != nil {
			return nil, fmt.Errorf("the configured targets cannot be read (%v), and the environment names none: %w", err, eerr)
		}
		// The off-site targets and their credentials are in the database:
		// say so, or a restore that finds nothing here looks like a lost
		// archive.
		_, _ = fmt.Fprintf(stdout, "The configured targets cannot be read, because their settings are in the database: %v\n"+
			"Only %s is searched (from the environment). If the archive is on an off-site target, start PostgreSQL first\n"+
			"(compose: docker compose -f deploy/compose.yml up -d postgres) and run this again, or copy the objects to a directory and use --from <dir>.\n\n",
			err, t.Label)
		setup.Targets = []destinations.PITRTarget{t}
	}
	for _, t := range setup.Targets {
		if name != "" && t.Label != name && t.Key != name {
			continue
		}
		out = append(out, pitrSource{label: t.Label, target: t.Target, err: t.Err})
	}
	if len(out) == 0 {
		var labels []string
		for _, t := range setup.Targets {
			labels = append(labels, t.Label)
		}
		return nil, fmt.Errorf("no target is named %q (there are: %s)", name, strings.Join(labels, ", "))
	}
	return out, nil
}

// databaseInUse reports whether the database a restore replaces holds
// DeskDB data.
func databaseInUse(ctx context.Context, cfg *kernel.Config) (bool, error) {
	pool, err := db.Open(ctx, cfg.AdminDatabaseURL(), 1)
	if err != nil {
		return false, err
	}
	defer pool.Close()
	return (&backup.Engine{Pool: pool}).TargetInUse(ctx)
}

func configuredPITRTargets(ctx context.Context, cfg *kernel.Config, keyring *secrets.Keyring) (destinations.PITRSetup, error) {
	pool, err := db.Open(ctx, cfg.AdminDatabaseURL(), 2)
	if err != nil {
		return destinations.PITRSetup{}, err
	}
	defer pool.Close()
	locks := settings.LocksFromConfig(cfg)
	backupLocks, err := destinations.Locks(cfg.Backup)
	if err != nil {
		return destinations.PITRSetup{}, err
	}
	maps.Copy(locks, backupLocks)
	st := settings.New(pool, locks)
	destinations.DefineSettings(st)
	return destinations.New(destinations.Options{
		Pool: pool, Settings: st, Secrets: keyring, Env: cfg.Backup, DataDir: cfg.DataDir,
	}).PITRTargets(ctx)
}

func listPoints(w io.Writer, sources []pitrSource) error {
	found := false
	for _, s := range sources {
		_, _ = fmt.Fprintf(w, "%s:\n", s.label)
		if s.err != nil {
			_, _ = fmt.Fprintf(w, "  not readable: %v\n", s.err)
			continue
		}
		a := s.archive
		if len(a.Clusters) > 1 {
			_, _ = fmt.Fprintf(w, "  clusters: %s (showing %s; choose with --system-id)\n", strings.Join(a.Clusters, ", "), a.SysID)
		}
		if len(a.Ranges) == 0 {
			_, _ = fmt.Fprintf(w, "  cluster %s: no verified base backup yet, nothing to restore to\n", a.SysID)
			continue
		}
		found = true
		_, _ = fmt.Fprintf(w, "  cluster %s, %d base backups, %d WAL files\n", a.SysID, len(a.Bases), len(a.Segments))
		for i, r := range a.Ranges {
			latest := ""
			if i == len(a.Ranges)-1 {
				latest = "  (latest)"
			}
			_, _ = fmt.Fprintf(w, "  %s -> %s%s\n", r.From.UTC().Format("2006-01-02 15:04:05"), r.To.UTC().Format("2006-01-02 15:04:05"), latest)
		}
	}
	if !found {
		return errors.New("no target holds a point to restore to")
	}
	_, _ = fmt.Fprintln(w, "Times are UTC. Restore with: deskdb restore --to '<time>'")
	return nil
}

// pickSource takes the readable target that reaches t; of several, the one
// whose chain reaches furthest.
func pickSource(sources []pitrSource, t time.Time) (pitrSource, pitr.Plan, error) {
	var best pitrSource
	var bestPlan pitr.Plan
	var errs []string
	for _, s := range sources {
		if s.err != nil {
			errs = append(errs, s.label+": "+s.err.Error())
			continue
		}
		p, err := s.archive.PlanFor(t)
		if err != nil {
			errs = append(errs, s.label+": "+err.Error())
			continue
		}
		if best.archive == nil || p.Chain.To.After(bestPlan.Chain.To) {
			best, bestPlan = s, p
		}
	}
	if best.archive == nil {
		slices.Sort(errs)
		return best, bestPlan, errors.New("no target can restore to that moment:\n  " + strings.Join(errs, "\n  "))
	}
	return best, bestPlan, nil
}

func planEncrypted(p pitr.Plan) bool {
	for _, o := range p.BaseObjects {
		if o.Encrypted {
			return true
		}
	}
	for _, o := range p.Segments {
		if o.Encrypted {
			return true
		}
	}
	return false
}

// parseRestoreTime reads the moment: RFC 3339 with an offset, or a date and
// time without one, which is UTC.
func parseRestoreTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05Z07:00", "2006-01-02 15:04:05.999999999Z07:00"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	for _, layout := range []string{"2006-01-02 15:04:05.999999999", "2006-01-02T15:04:05.999999999", "2006-01-02 15:04", "2006-01-02T15:04"} {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			return t, nil
		}
	}
	if s == "" || strings.Contains(s, "<") {
		return time.Time{}, errors.New("give the moment to restore to, such as --to '2026-03-04 09:12:00' (UTC); deskdb restore --list-points shows the moments there are")
	}
	return time.Time{}, fmt.Errorf("%q is not a time: use 2026-03-04 09:12:00 (UTC) or 2026-03-04T09:12:00+01:00", s)
}
