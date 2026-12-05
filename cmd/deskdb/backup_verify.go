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
	"strings"

	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/kernel"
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

	f, err := os.Open(rest[0])
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	var keys backup.KeySource
	header, encrypted, err := backup.IsEncrypted(f)
	if err != nil {
		return fmt.Errorf("%s: %w", rest[0], err)
	}
	if encrypted {
		o := decryptOptions{
			PassphraseFile: *passFile, EnvPassphrase: cfg.Backup["DESKDB_BACKUP_PASSPHRASE"], Keyring: keyring,
			KitFile: *kitFile, RecoveryKeyFile: *keyFile, InstanceKeys: instanceRecoveryKeys(ctx, cfg, keyring, log),
			Stdin: stdin, Stdout: stdout,
		}
		if keys, err = o.keysFor(header); err != nil {
			return err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
	}

	tools := pgTools(cfg)
	check := &backup.Checker{Tools: tools, OwnerURL: kernel.VerifyDatabaseURL(cfg, envLookup(environ)), Log: log, Template: scratchTemplate}
	if *restoreToo {
		rep, err := check.Drill(ctx, f, keys)
		var skip *backup.SkipError
		if errors.As(err, &skip) {
			return fmt.Errorf("the restore drill cannot run: %s", skip.Reason)
		}
		if rep != nil && rep.Manifest.Kind != "" {
			printArchiveReport(stdout, rest[0], &rep.ArchiveReport)
		}
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(stdout, "Restored into a scratch database (dropped again): %d tables, %d rows, all counts match the archive.\n", rep.Tables, rep.Rows)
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
		printArchiveReport(stdout, rest[0], rep)
	}
	return err
}

func printArchiveReport(w io.Writer, file string, r *backup.ArchiveReport) {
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
}

// envLookup returns a getenv over an environment slice.
func envLookup(environ []string) func(string) string {
	return func(name string) string {
		for i := len(environ) - 1; i >= 0; i-- {
			if v, ok := strings.CutPrefix(environ[i], name+"="); ok {
				return v
			}
		}
		return ""
	}
}
