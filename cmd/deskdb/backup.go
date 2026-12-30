package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/embeddings"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/pgconn"
	"github.com/Delogon/deskdb/internal/pqsign"
	"github.com/Delogon/deskdb/internal/recovery"
	"github.com/Delogon/deskdb/internal/secrets"
)

// engine builds the backup engine for the configured database.
//
// It connects as the owner role (DESKDB_OWNER_DATABASE_URL, M5-S09): backups
// and restores read and replace the whole database.
func engine(ctx context.Context, cfg *kernel.Config) (*backup.Engine, func(), error) {
	pool, err := db.Open(ctx, cfg.AdminDatabaseURL(), 6)
	if err != nil {
		return nil, nil, err
	}
	e := engineOn(pool, cfg)
	e.Apps = pgconn.NewApps(pool, slog.Default()) // PC05
	return e, pool.Close, nil
}

// engineOn builds the backup engine on an open pool.
func engineOn(pool *pgxpool.Pool, cfg *kernel.Config) *backup.Engine {
	e := backup.NewEngine(pool, cfg, version, pgTools(cfg))
	// M7-D12: a restore without pgvector pauses the embedding fields.
	e.OnSideTablesSkipped = embeddings.PauseSkipped
	return e
}

// pgTools is how the commands run pg_dump and pg_restore.
func pgTools(cfg *kernel.Config) *pgtools.Tools {
	return &pgtools.Tools{PgDump: cfg.PgDump, PgRestore: cfg.PgRestore, DatabaseURL: cfg.AdminDatabaseURL()}
}

// checkTools stops a backup or restore early, with a message that says what
// to install, when pg_dump or pg_restore cannot be used.
func checkTools(ctx context.Context, cfg *kernel.Config) error {
	_, err := pgTools(cfg).Check(ctx)
	return err
}

// parseFlags parses flags that may come before or after the positional
// arguments, and returns the positional ones.
func parseFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return positional, nil
		}
		positional = append(positional, args[0])
		args = args[1:]
	}
}

// backupCommand writes an archive of the database to a file or to stdout.
func backupCommand(ctx context.Context, args []string, environ []string, stdout, stderr io.Writer) error {
	if len(args) > 0 && args[0] == "verify" { // M5-S06
		return backupVerifyCommand(ctx, args[1:], environ, os.Stdin, stdout, stderr)
	}
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	output := fs.String("output", "", `file to write, or "-" for standard output (default deskdb-backup-<time>.tar.gz)`)
	fs.StringVar(output, "o", "", "short for --output")
	baseID := fs.String("base", "", "back up only the base with this id")
	plain := fs.Bool("plain", false, "write an unencrypted archive (by default it is encrypted with the recovery key)")
	rest, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return fmt.Errorf("backup takes no arguments, got %q", rest[0])
	}
	scope := backup.Instance()
	if *baseID != "" {
		id, err := uuid.Parse(*baseID)
		if err != nil {
			return fmt.Errorf("--base must be a base id: %w", err)
		}
		scope = backup.OneBase(id)
	}

	cfg, log, err := load(environ)
	if err != nil {
		return err
	}
	if err := checkTools(ctx, cfg); err != nil {
		return err
	}
	eng, closeDB, err := engine(ctx, cfg)
	if err != nil {
		return err
	}
	defer closeDB()
	eng.Log = log
	eng.Signer = cliSigner(ctx, cfg, eng.Pool, log) // M5-S15

	// Archives are encrypted unless --plain says otherwise (M5-S04).
	var ks crypt.KeySource
	how := "unencrypted (--plain)"
	if !*plain {
		keyring, err := secrets.LoadDefault(cfg.SecretKey, cfg.SecretKeyFile, cfg.DataDir)
		if err != nil {
			return err
		}
		if ks, how, err = archiveKeys(ctx, cfg, eng.Pool, keyring, false); err != nil {
			return fmt.Errorf("%w\n(use --plain to write an unencrypted archive on purpose)", err)
		}
	}
	encrypted := ks.Enabled()

	name := *output
	if name == "" {
		name = "deskdb-backup-" + time.Now().UTC().Format("20060102T150405Z") + ".tar.gz"
		if encrypted {
			name += ".enc"
		}
	}
	if name == "-" {
		if !encrypted {
			_, err := eng.Backup(ctx, stdout, scope)
			return err
		}
		_, err := eng.BackupEncrypted(ctx, stdout, scope, ks)
		return err
	}

	var res *backup.Result
	if encrypted {
		res, err = eng.BackupToFileEncrypted(ctx, name, scope, ks)
	} else {
		res, err = eng.BackupToFile(ctx, name, scope)
	}
	if err != nil {
		return err
	}
	var rows int64
	for _, t := range res.Trailer.Tables {
		rows += t.Rows
	}
	_, _ = fmt.Fprintf(stderr, "Wrote %s: %d tables, %d rows, %d files, migration %d, PostgreSQL %d; %s\n",
		name, len(res.Trailer.Tables), rows, countFiles(res), res.Manifest.MigrationVersion, res.Manifest.ServerVersionNum/10000, how)
	if w := res.Trailer.MissingFilesWarning(); w != "" {
		_, _ = fmt.Fprintln(stderr, "Warning: "+w)
	}
	if good := res.Trailer.GoodAppDatabases(); len(good) > 0 { // PC05
		_, _ = fmt.Fprintf(stderr, "With %d app database(s): %s\n", len(good), strings.Join(good, ", "))
	}
	if w := res.Trailer.AppDatabasesWarning(); w != "" {
		_, _ = fmt.Fprintln(stderr, "Warning: "+w)
	}
	return nil
}

// archiveKeys decides how `deskdb backup` and the backup before an upgrade
// encrypt: the recovery key by default, or what DESKDB_BACKUP_ENCRYPTION and
// DESKDB_BACKUP_PASSPHRASE name. how says which, for the report. A database
// that is older than the recovery key (the upgrade from M4 has not yet run
// migration 41) has no key to wrap with, so its archive is encrypted with the
// instance's secret key. The keyring is nil without a secret key.
func archiveKeys(ctx context.Context, cfg *kernel.Config, pool *pgxpool.Pool, keyring *secrets.Keyring, upgrading bool) (crypt.KeySource, string, error) {
	switch cfg.Backup["DESKDB_BACKUP_ENCRYPTION"] {
	case crypt.EncryptionNone:
		return crypt.KeySource{}, "unencrypted (DESKDB_BACKUP_ENCRYPTION=none)", nil
	case crypt.EncryptionPassphrase:
		if cfg.Backup["DESKDB_BACKUP_PASSPHRASE"] == "" {
			return crypt.KeySource{}, "", errors.New("DESKDB_BACKUP_ENCRYPTION=passphrase needs DESKDB_BACKUP_PASSPHRASE")
		}
		return crypt.KeySource{Passphrase: cfg.Backup["DESKDB_BACKUP_PASSPHRASE"]}, "encrypted with the passphrase", nil
	case crypt.EncryptionInstanceKey:
		if keyring == nil || keyring.Version() == 0 {
			return crypt.KeySource{}, "", errors.New("DESKDB_BACKUP_ENCRYPTION=instance_key needs the instance's secret key (DESKDB_SECRET_KEY or secret.key in DESKDB_DATA_DIR)")
		}
		return crypt.KeySource{Keyring: keyring}, "encrypted with the instance's secret key", nil
	}
	if keyring == nil || keyring.Version() == 0 {
		return crypt.KeySource{}, "", errors.New("the recovery key is sealed with the instance's secret key, which is not available: set DESKDB_SECRET_KEY or DESKDB_SECRET_KEY_FILE, or put secret.key in DESKDB_DATA_DIR")
	}
	var present bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('deskdb.recovery_keys') IS NOT NULL`).Scan(&present); err != nil {
		return crypt.KeySource{}, "", fmt.Errorf("inspect the database: %w", err)
	}
	if !present {
		if !upgrading {
			return crypt.KeySource{}, "", errors.New("the database has no recovery key yet: run `deskdb migrate` first")
		}
		return crypt.KeySource{Keyring: keyring}, "encrypted with the instance's secret key (the recovery key does not exist before this upgrade)", nil
	}
	rk, err := recovery.Ensure(ctx, pool, keyring)
	if err != nil {
		return crypt.KeySource{}, "", fmt.Errorf("the recovery key: %w", err)
	}
	return crypt.KeySource{RecoveryKeys: []*recovery.Key{rk}}, "encrypted with recovery key " + rk.ID(), nil
}

// upgradeKeys is how the backup before an upgrade is encrypted: as
// `deskdb backup` does. The server creates the secret key on its first start,
// so the upgrade may create it too, to have one to encrypt with.
func upgradeKeys(cfg *kernel.Config, pool *pgxpool.Pool) func(ctx context.Context) (crypt.KeySource, string, error) {
	return func(ctx context.Context) (crypt.KeySource, string, error) {
		keyring, _, err := secrets.LoadOrCreate(cfg.SecretKey, cfg.SecretKeyFile, cfg.DataDir)
		if err != nil {
			return crypt.KeySource{}, "", err
		}
		return archiveKeys(ctx, cfg, pool, keyring, true)
	}
}

// instanceRecoveryKeys returns a function that reads the recovery keys of the
// instance a restore runs against, for a recovery_key archive that came
// without a kit. It finds nothing, silently, when there is no secret key or
// the database has no keys: the caller then asks for the kit.
func instanceRecoveryKeys(ctx context.Context, cfg *kernel.Config, keyring *secrets.Keyring, log *slog.Logger) func() []*recovery.Key {
	return func() []*recovery.Key {
		if keyring == nil {
			return nil
		}
		pool, err := db.Open(ctx, cfg.AdminDatabaseURL(), 1)
		if err != nil {
			return nil
		}
		defer pool.Close()
		keys, err := recovery.All(ctx, pool, keyring)
		if err != nil {
			log.Debug("no recovery keys in the target database", "err", err)
			return nil
		}
		return keys
	}
}

func countFiles(res *backup.Result) int {
	n := 0
	for _, e := range res.Trailer.Entries {
		if strings.HasPrefix(e.Name, "attachments/") {
			n++
		}
	}
	return n
}

// restoreCommand loads an archive into an empty database.
func restoreCommand(ctx context.Context, args []string, environ []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if isPITRRestore(args) { // M5-S12: restore --to, restore --list-points
		return restorePITR(ctx, args, environ, stdin, stdout, stderr)
	}
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	fs.SetOutput(stderr)
	yes := fs.Bool("yes", false, "do not ask for confirmation")
	force := fs.Bool("force-replace", false, "replace the contents of a database that is not empty")
	skipFiles := fs.Bool("skip-attachments", false, "do not restore attachment files")
	schema := fs.String("target-schema", "", "base archives: the schema to create (default: the base's own)")
	metadata := fs.Bool("with-metadata", false, "base archives: also restore the base's rows of the deskdb schema")
	passFile := fs.String("passphrase-file", "", "encrypted archives: a file holding the passphrase (default: DESKDB_BACKUP_PASSPHRASE, else ask)")
	kitFile := fs.String("kit", "", "recovery_key archives: the recovery kit file of the instance that wrote it")
	keyFile := fs.String("recovery-key-file", "", "recovery_key archives: a file holding the recovery key (deskdb-rk1-...)")
	requireSig := fs.Bool("require-signature", false, "refuse an archive that is not signed (archives from before signing existed are accepted otherwise, with a warning)")
	appName := fs.String("app-database", "", "restore only the app database with this name (without app_), also while DeskDB runs")
	skipApps := fs.Bool("skip-app-databases", false, "do not restore the app databases in the archive")
	rest, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return errors.New("usage: deskdb restore [--yes] [--force-replace] [--skip-attachments] [--skip-app-databases | --app-database <name>] [--passphrase-file <file> | --kit <file> | --recovery-key-file <file>] <archive>")
	}
	if rest[0] == "-" {
		return errors.New("restore reads the archive twice (checks first, then loads), so it needs a file, not standard input")
	}
	cfg, log, err := load(withOwnerURL(environ))
	if err != nil {
		return err
	}
	if err := checkTools(ctx, cfg); err != nil {
		return err
	}
	if *appName != "" { // PC05
		return restoreAppCommand(ctx, cfg, log, appRestoreOptions{Name: *appName, Archive: rest[0], Yes: *yes,
			PassphraseFile: *passFile, KitFile: *kitFile, KeyFile: *keyFile, RequireSignature: *requireSig}, stdin, stdout)
	}
	// Before anything is decrypted or written: can this connection restore at all?
	if err := checkRestoreRole(ctx, cfg); err != nil {
		return err
	}
	keyring, err := secrets.LoadDefault(cfg.SecretKey, cfg.SecretKeyFile, cfg.DataDir) // M5-S03
	if err != nil {
		return err
	}
	// An encrypted archive (#83) is decrypted to a temporary file first,
	// because restore reads the archive twice.
	f, cleanup, err := openForRestore(rest[0], decryptOptions{
		PassphraseFile: *passFile, EnvPassphrase: cfg.Backup["DESKDB_BACKUP_PASSPHRASE"], Keyring: keyring,
		KitFile: *kitFile, RecoveryKeyFile: *keyFile, InstanceKeys: instanceRecoveryKeys(ctx, cfg, keyring, log),
		Stdin: stdin, Stdout: stdout, TempDir: cfg.DataDir,
	})
	if err != nil {
		return err
	}
	defer cleanup()
	eng, closeDB, err := engine(ctx, cfg)
	if err != nil {
		return err
	}
	defer closeDB()
	eng.Log = log

	opts := backup.RestoreOptions{ForceReplace: *force, SkipAttachments: *skipFiles, TargetSchema: *schema, Metadata: *metadata, RequireSignature: *requireSig, SkipAppDatabases: *skipApps}
	// M5-S15: the signing key in the kit (else the target database's) is the key the archive must be signed by.
	if opts.TrustedSigningKeys, err = kitSigningKeyIDs(*kitFile); err != nil {
		return err
	}
	kitSigned := len(opts.TrustedSigningKeys) > 0
	if !kitSigned {
		opts.TrustedSigningKeys = pqsign.KeyIDs(ctx, eng.Pool)
	}
	plan, err := eng.Preflight(ctx, f, opts)
	if err != nil {
		return err
	}
	opts.Plan = plan
	// D3: an instance restored with the kit needs the kit's secret key.
	var keyPlan secretKeyPlan
	if *kitFile != "" && plan.Manifest.Scope.Kind != "base" {
		kitKey, err := kitSecretKey([]string{*kitFile})
		if err != nil {
			return err
		}
		inUse := func() (bool, error) { return plan.TargetState == "in use", nil }
		if keyPlan, err = planSecretKey(cfg, keyring, kitKey, inUse); err != nil {
			return err
		}
	}
	printPlan(stdout, rest[0], plan, opts, cfg.DataDir, kitSigned)
	if keyPlan.Install {
		_, _ = fmt.Fprintf(stdout, "\nAfter the restore it will %s.\n", keyPlan.describe())
	}
	if !*yes {
		_, _ = fmt.Fprint(stdout, "\nContinue? Type yes: ")
		answer, _ := bufio.NewReader(stdin).ReadString('\n')
		if strings.TrimSpace(strings.ToLower(answer)) != "yes" {
			return errors.New("cancelled, nothing was changed")
		}
	}
	res, err := eng.Restore(ctx, f, opts)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "\nRestored %d rows and %d attachment files.\n", res.Rows, res.Files)
	for _, note := range res.Notes { // M7-D06
		_, _ = fmt.Fprintf(stdout, "Note: %s\n", note)
	}
	if len(res.AppliedMigrations) > 0 {
		_, _ = fmt.Fprintf(stdout, "Applied newer migrations: %v\n", res.AppliedMigrations)
	}
	failed := printAppRestores(stdout, res.AppDatabases) // PC05
	return errors.Join(installSecretKey(keyPlan, func(s string) { _, _ = fmt.Fprintln(stdout, s) }), failed)
}

func printPlan(w io.Writer, file string, p *backup.Plan, opts backup.RestoreOptions, dataDir string, signingKeyFromKit bool) {
	m := p.Manifest
	_, _ = fmt.Fprintf(w, "Archive %s\n", file)
	_, _ = fmt.Fprintf(w, "  written by DeskDB %s on %s, migration %d, PostgreSQL %d\n",
		m.DeskDBVersion, m.CreatedAt.Format(time.RFC3339), m.MigrationVersion, m.ServerVersionNum/10000)
	_, _ = fmt.Fprintf(w, "  checksums verified: %d rows, %d attachment files (%d bytes)\n", p.Rows, p.AttachmentFiles, p.AttachmentBytes)
	printSignature(w, p.Signature, opts.TrustedSigningKeys, signingKeyFromKit)
	_, _ = fmt.Fprintln(w, "\nThis will:")
	if m.Scope.Kind == "base" {
		target := m.Scope.SchemaName
		if opts.TargetSchema != "" {
			target = opts.TargetSchema
		}
		_, _ = fmt.Fprintf(w, "  - create schema %s with the tables of base %s\n", target, m.Scope.BaseID)
		if opts.Metadata {
			_, _ = fmt.Fprintln(w, "  - insert the base's rows of the deskdb schema")
		}
	} else {
		switch p.TargetState {
		case "in use":
			_, _ = fmt.Fprintln(w, "  - DROP all existing DeskDB data in the target database (--force-replace)")
		case "unused":
			_, _ = fmt.Fprintln(w, "  - replace the empty DeskDB schema of the target database")
		}
		_, _ = fmt.Fprintf(w, "  - create the schema up to migration %d and load %d base schema(s)\n", m.MigrationVersion, len(m.Schemas))
		if good := p.Trailer.GoodAppDatabases(); len(good) > 0 && !opts.SkipAppDatabases {
			_, _ = fmt.Fprintf(w, "  - restore %d app database(s), replacing those of the same name: %s\n", len(good), strings.Join(good, ", "))
		}
		if len(p.PendingMigrations) > 0 {
			_, _ = fmt.Fprintf(w, "  - then apply %d newer migration(s)\n", len(p.PendingMigrations))
		}
	}
	if p.AttachmentFiles > 0 && !opts.SkipAttachments {
		_, _ = fmt.Fprintf(w, "  - write %d attachment file(s) to %s\n", p.AttachmentFiles, filepath.Join(dataDir, "attachments"))
	}
	for _, warn := range p.Warnings {
		_, _ = fmt.Fprintf(w, "\nWarning: %s\n", warn)
	}
}
