package main

// `deskdb backup verify <archive> [--restore]` (M5-S06): the checks that run
// after every backup, by hand, on any archive file.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/secrets"
)

// scratchTemplate is the template of the scratch database; empty is
// template0. Tests on a server older than 18 set it (see backup.Checker).
var scratchTemplate string

func backupVerifyCommand(ctx context.Context, args []string, environ []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("backup verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	restoreToo := fs.Bool("restore", false, "also restore the dump into a scratch database, compare row counts with the archive and run pg_amcheck")
	passFile := fs.String("passphrase-file", "", "encrypted archives: a file holding the passphrase (default: DESKDB_BACKUP_PASSPHRASE, else ask)")
	kitFile := fs.String("kit", "", "recovery_key archives: the recovery kit file of the instance that wrote it")
	requireSig := fs.Bool("require-signature", false, "fail an archive that is not signed")
	keyFile := fs.String("recovery-key-file", "", "recovery_key archives: a file holding the recovery key (deskdb-rk1-...)")
	rest, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return errors.New("usage: deskdb backup verify [--restore] [--passphrase-file <file> | --kit <file> | --recovery-key-file <file>] <archive>")
	}
	cfg, log, err := load(environ)
	if err != nil {
		return err
	}
	keyring, err := secrets.LoadDefault(cfg.SecretKey, cfg.SecretKeyFile, cfg.DataDir)
	if err != nil {
		return err
	}

	f, keys, err := openArchiveFile(rest[0], decryptOptions{
		PassphraseFile: *passFile, EnvPassphrase: cfg.Backup["DESKDB_BACKUP_PASSPHRASE"], Keyring: keyring,
		KitFile: *kitFile, RecoveryKeyFile: *keyFile, InstanceKeys: instanceRecoveryKeys(ctx, cfg, keyring, log),
		Stdin: stdin, Stdout: stdout,
	})
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	tools := pgTools(cfg)
	check := &backup.Checker{Tools: tools, OwnerURL: cfg.AdminDatabaseURL(), RestoreURL: cfg.DatabaseURL, Log: log, Template: scratchTemplate, RequireSignature: *requireSig}
	// M5-S15: the signing key of the kit, else of the database, is the one the archive must carry.
	trusted, fromKit, err := trustedSigningKeys(ctx, cfg, *kitFile)
	if err != nil {
		return err
	}
	check.TrustedSigningKeys = func(context.Context) []string { return trusted }
	if *restoreToo {
		_, closeDB, err := withApps(ctx, cfg, check) // PC05
		if err != nil {
			return err
		}
		defer closeDB()
		rep, err := check.Drill(ctx, f, keys)
		var skip *backup.SkipError
		if errors.As(err, &skip) {
			return fmt.Errorf("the restore drill cannot run: %s", skip.Reason)
		}
		if rep != nil && rep.Manifest.Kind != "" {
			printArchiveReport(stdout, rest[0], &rep.ArchiveReport, trusted, fromKit)
		}
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(stdout, "Restored into a scratch database (dropped again): %d tables, %d rows, all counts match the archive.\n", rep.Tables, rep.Rows)
		if rep.AppDatabase != "" {
			_, _ = fmt.Fprintf(stdout, "The app database %s was restored too.\n", rep.AppDatabase)
		} else if rep.AppSkipped != "" {
			_, _ = fmt.Fprintf(stdout, "No app database was restored: %s.\n", rep.AppSkipped)
		}
		switch rep.AmcheckStatus {
		case backup.AmcheckOK:
			_, _ = fmt.Fprintln(stdout, "pg_amcheck --heapallindexed found no corruption.")
		default:
			_, _ = fmt.Fprintf(stdout, "pg_amcheck did not run: %s\n", rep.AmcheckDetail)
		}
		return nil
	}
	rep, err := check.CheckArchive(ctx, f, keys)
	if rep != nil {
		printArchiveReport(stdout, rest[0], rep, trusted, fromKit)
	}
	return err
}

// openArchiveFile opens an archive and finds what decrypts it.
func openArchiveFile(path string, o decryptOptions) (*os.File, crypt.KeySource, error) {
	var keys crypt.KeySource
	f, err := os.Open(path)
	if err != nil {
		return nil, keys, err
	}
	header, encrypted, err := crypt.IsEncrypted(f)
	if err != nil {
		err = fmt.Errorf("%s: %w", path, err)
	} else if encrypted {
		if keys, err = o.keysFor(header); err == nil {
			_, err = f.Seek(0, io.SeekStart)
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, keys, err
	}
	return f, keys, nil
}

func printArchiveReport(w io.Writer, file string, r *backup.ArchiveReport, trusted []string, fromKit bool) {
	m := r.Manifest
	how := "plain"
	if r.Encrypted {
		how = "encrypted, every chunk authenticated"
	}
	_, _ = fmt.Fprintf(w, "Archive %s (%s)\n", file, how)
	_, _ = fmt.Fprintf(w, "  written by DeskDB %s on %s, migration %d, PostgreSQL %d\n",
		m.DeskDBVersion, m.CreatedAt.Format("2006-01-02 15:04 MST"), m.MigrationVersion, m.ServerVersionNum/10000)
	_, _ = fmt.Fprintf(w, "  read %d bytes: %d entries and %d attachment files match the checksums in the trailer\n", r.Bytes, r.Entries, r.Files)
	if r.DumpEntries > 0 {
		_, _ = fmt.Fprintf(w, "  pg_restore --list reads the dump: %d entries\n", r.DumpEntries)
	}
	if good := r.Trailer.GoodAppDatabases(); len(good) > 0 {
		_, _ = fmt.Fprintf(w, "  app databases: %s\n", strings.Join(good, ", "))
	}
	printSignature(w, r.Signature, trusted, fromKit)
	for _, warn := range r.Warnings {
		_, _ = fmt.Fprintf(w, "  Warning: %s\n", warn)
	}
}

// printSignature says what the archive's signature is, when it has one, and
// when the signing key is one of the trusted ones, whose it is: the recovery
// kit's (fromKit) or the database's. A key that is not trusted is refused
// before this is reached, so a line that is absent means no comparison was made.
func printSignature(w io.Writer, s crypt.SignatureStatus, trusted []string, fromKit bool) {
	if !s.Present {
		return
	}
	_, _ = fmt.Fprintf(w, "  signature valid: %s, key %s\n", strings.Join(s.Algorithms, " + "), s.KeyID)
	if !slices.Contains(trusted, s.KeyID) {
		return
	}
	if fromKit {
		_, _ = fmt.Fprintln(w, "  signing key matches the recovery kit")
	} else {
		_, _ = fmt.Fprintln(w, "  signing key matches the signing key of this database")
	}
}
