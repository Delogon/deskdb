package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/secrets"
)

// engine builds the backup engine for the configured database.
func engine(ctx context.Context, cfg *kernel.Config) (*backup.Engine, func(), error) {
	pool, err := db.Open(ctx, cfg.DatabaseURL, 2)
	if err != nil {
		return nil, nil, err
	}
	return engineOn(pool, cfg), pool.Close, nil
}

// engineOn builds the backup engine on an open pool.
func engineOn(pool *pgxpool.Pool, cfg *kernel.Config) *backup.Engine {
	return &backup.Engine{
		Pool: pool, DataDir: cfg.DataDir, Version: version,
		Backend: cfg.Attachments.Backend, S3Bucket: cfg.Attachments.S3Bucket,
		S3Endpoint: cfg.Attachments.S3Endpoint, S3Region: cfg.Attachments.S3Region,
		Tools: pgTools(cfg),
	}
}

// pgTools is how the commands run pg_dump and pg_restore.
func pgTools(cfg *kernel.Config) *pgtools.Tools {
	return &pgtools.Tools{PgDump: cfg.PgDump, PgRestore: cfg.PgRestore, DatabaseURL: cfg.DatabaseURL}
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
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	output := fs.String("output", "", `file to write, or "-" for standard output (default deskdb-backup-<time>.tar.gz)`)
	fs.StringVar(output, "o", "", "short for --output")
	baseID := fs.String("base", "", "back up only the base with this id")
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

	name := *output
	if name == "" {
		name = "deskdb-backup-" + time.Now().UTC().Format("20060102T150405Z") + ".tar.gz"
	}
	if name == "-" {
		_, err := eng.Backup(ctx, stdout, scope)
		return err
	}

	res, err := eng.BackupToFile(ctx, name, scope)
	if err != nil {
		return err
	}
	var rows int64
	for _, t := range res.Trailer.Tables {
		rows += t.Rows
	}
	_, _ = fmt.Fprintf(stderr, "Wrote %s: %d tables, %d rows, %d files, migration %d, PostgreSQL %d\n",
		name, len(res.Trailer.Tables), rows, countFiles(res), res.Manifest.MigrationVersion, res.Manifest.ServerVersionNum/10000)
	if w := backup.MissingFilesWarning(res.Trailer); w != "" {
		_, _ = fmt.Fprintln(stderr, "Warning: "+w)
	}
	return nil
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
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	fs.SetOutput(stderr)
	yes := fs.Bool("yes", false, "do not ask for confirmation")
	force := fs.Bool("force-replace", false, "replace the contents of a database that is not empty")
	skipFiles := fs.Bool("skip-attachments", false, "do not restore attachment files")
	schema := fs.String("target-schema", "", "base archives: the schema to create (default: the base's own)")
	metadata := fs.Bool("with-metadata", false, "base archives: also restore the base's rows of the deskdb schema")
	passFile := fs.String("passphrase-file", "", "encrypted archives: a file holding the passphrase (default: DESKDB_BACKUP_PASSPHRASE, else ask)")
	rest, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return errors.New("usage: deskdb restore [--yes] [--force-replace] [--skip-attachments] [--passphrase-file <file>] <archive>")
	}
	if rest[0] == "-" {
		return errors.New("restore reads the archive twice (checks first, then loads), so it needs a file, not standard input")
	}
	cfg, log, err := load(environ)
	if err != nil {
		return err
	}
	if err := checkTools(ctx, cfg); err != nil {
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

	opts := backup.RestoreOptions{ForceReplace: *force, SkipAttachments: *skipFiles, TargetSchema: *schema, Metadata: *metadata}
	plan, err := eng.Preflight(ctx, f, opts)
	if err != nil {
		return err
	}
	opts.Plan = plan
	printPlan(stdout, rest[0], plan, opts, cfg.DataDir)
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
	if len(res.AppliedMigrations) > 0 {
		_, _ = fmt.Fprintf(stdout, "Applied newer migrations: %v\n", res.AppliedMigrations)
	}
	return nil
}

func printPlan(w io.Writer, file string, p *backup.Plan, opts backup.RestoreOptions, dataDir string) {
	m := p.Manifest
	_, _ = fmt.Fprintf(w, "Archive %s\n", file)
	_, _ = fmt.Fprintf(w, "  written by DeskDB %s on %s, migration %d, PostgreSQL %d\n",
		m.DeskDBVersion, m.CreatedAt.Format(time.RFC3339), m.MigrationVersion, m.ServerVersionNum/10000)
	_, _ = fmt.Fprintf(w, "  checksums verified: %d rows, %d attachment files (%d bytes)\n", p.Rows, p.AttachmentFiles, p.AttachmentBytes)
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
