package main

// `deskdb restore --app-database <name> <archive>` (PC05): one app database
// from an archive, while DeskDB runs or not.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/pgconn"
	"github.com/Delogon/deskdb/internal/secrets"
)

type appRestoreOptions struct {
	Name, Archive                    string
	Yes                              bool
	PassphraseFile, KitFile, KeyFile string
	RequireSignature                 bool
}

// withApps gives the checker access to the app databases of the instance.
func withApps(ctx context.Context, cfg *kernel.Config, check *backup.Checker) (*pgconn.Apps, func(), error) {
	pool, err := db.Open(ctx, cfg.AdminDatabaseURL(), 6)
	if err != nil {
		return nil, nil, err
	}
	apps := pgconn.NewApps(pool, slog.Default())
	check.Apps = apps
	return apps, pool.Close, nil
}

func restoreAppCommand(ctx context.Context, cfg *kernel.Config, log *slog.Logger, o appRestoreOptions, stdin io.Reader, stdout io.Writer) error {
	database, err := pgconn.DatabaseName(strings.TrimPrefix(o.Name, "app_"))
	if err != nil {
		return err
	}
	keyring, err := secrets.LoadDefault(cfg.SecretKey, cfg.SecretKeyFile, cfg.DataDir)
	if err != nil {
		return err
	}
	in := bufio.NewReader(stdin)
	f, keys, err := openArchiveFile(o.Archive, decryptOptions{
		PassphraseFile: o.PassphraseFile, EnvPassphrase: cfg.Backup["DESKDB_BACKUP_PASSPHRASE"], Keyring: keyring,
		KitFile: o.KitFile, RecoveryKeyFile: o.KeyFile, InstanceKeys: instanceRecoveryKeys(ctx, cfg, keyring, log),
		Stdin: in, Stdout: stdout,
	})
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	check := &backup.Checker{Tools: pgTools(cfg), OwnerURL: cfg.AdminDatabaseURL(), RestoreURL: cfg.DatabaseURL, Log: log, RequireSignature: o.RequireSignature}
	trusted, fromKit, err := trustedSigningKeys(ctx, cfg, o.KitFile)
	if err != nil {
		return err
	}
	check.TrustedSigningKeys = func(context.Context) []string { return trusted }
	if !o.Yes {
		_, _ = fmt.Fprintf(stdout, "This will replace what the database %s holds with its copy in %s, and end its sessions.\nNothing changes when the archive is damaged or does not restore.\n\nContinue? Type yes: ", database, o.Archive)
		answer, _ := in.ReadString('\n')
		if strings.TrimSpace(strings.ToLower(answer)) != "yes" {
			return errors.New("cancelled, nothing was changed")
		}
	}
	apps, closeDB, err := withApps(ctx, cfg, check)
	if err != nil {
		return err
	}
	defer closeDB()
	rep, err := check.RestoreApp(ctx, f, keys, database, apps)
	if rep != nil && rep.Manifest.Kind != "" {
		printArchiveReport(stdout, o.Archive, rep, trusted, fromKit)
	}
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "Restored %s.\n", database)
	return nil
}

// printAppRestores says what became of the app databases in a restore of the
// instance. The error names those that were not restored.
func printAppRestores(w io.Writer, all []backup.AppRestore) error {
	var failed []string
	for _, a := range all {
		if a.Err != nil {
			failed = append(failed, a.Database)
			_, _ = fmt.Fprintf(w, "Not restored: the app database %s: %v\n", a.Database, a.Err)
			continue
		}
		_, _ = fmt.Fprintf(w, "Restored the app database %s.\n", a.Database)
	}
	if len(all) > len(failed) {
		_, _ = fmt.Fprintln(w, "On a server that did not have them, the logins of the app databases need a new password (docs/POSTGRES.md).")
	}
	if len(failed) == 0 {
		return nil
	}
	return fmt.Errorf("DeskDB is restored, but not the app database(s) %s; try again with --app-database <name>", strings.Join(failed, ", "))
}
