package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/kernel"
)

// M5-S09: `deskdb migrate` against a superuser connection turns the install
// into the three-role setup of internal/db/roles.go (docs/INSTALL.md,
// "Database roles").

// convertSuperuser checks whether the connection of the schema-changing
// commands is a superuser's. If so it creates the roles, hands the database to
// them and returns a configuration whose owner connection is the same server
// acting as deskdb_owner, so that the migrations that follow create everything
// as the owner. It reports the two URLs for the operator, or writes them to
// credentialsFile (0600) for the all-in-one image. It does nothing, and
// returns cfg unchanged, for any other role. Nothing changes on a dry run.
func convertSuperuser(ctx context.Context, cfg *kernel.Config, dryRun bool, credentialsFile string, stdout io.Writer) (*kernel.Config, error) {
	adminURL := cfg.AdminDatabaseURL()
	conn, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		return nil, fmt.Errorf("connect to the database: %w", err)
	}
	st, err := db.InspectRole(ctx, conn)
	_ = conn.Close(ctx)
	if err != nil {
		return nil, err
	}
	if !st.Superuser {
		return cfg, nil
	}
	if dryRun {
		_, _ = fmt.Fprintf(stdout, "The database role %s is a superuser. A real run creates the roles %s, %s and %s and hands the database to them; this dry run changes nothing.\n\n",
			st.User, db.RoleOwner, db.RoleBases, db.RoleApp)
		return cfg, nil
	}
	given := db.Passwords{Owner: cfg.OwnerPassword, App: cfg.AppPassword}
	if credentialsFile != "" && given.Owner == "" && given.App == "" {
		// The file is where the passwords are kept, so they are new every time
		// it is written (a first run that failed after creating the roles left
		// none behind).
		if given.Owner, err = db.GeneratePassword(); err != nil {
			return nil, err
		}
		if given.App, err = db.GeneratePassword(); err != nil {
			return nil, err
		}
	}
	conv, err := db.ConvertSuperuser(ctx, adminURL, given)
	if err != nil {
		return nil, err
	}
	actAs, err := db.ActAs(adminURL, db.RoleOwner)
	if err != nil {
		return nil, err
	}
	out := *cfg
	out.OwnerDatabaseURL = actAs
	reportConversion(stdout, st.User, conv, credentialsFile)
	if credentialsFile != "" && conv.NewRoles {
		if err := writeCredentials(credentialsFile, conv); err != nil {
			return nil, err
		}
	}
	return &out, nil
}

// reportConversion tells the operator what changed and what to configure.
func reportConversion(w io.Writer, was string, conv *db.Conversion, credentialsFile string) {
	_, _ = fmt.Fprintf(w, "The database role %s is a superuser, which the server must not run as: a flaw in the server would reach the files and programs of the database host.\n", was)
	_, _ = fmt.Fprintf(w, "DeskDB now owns its data with %s (owner of the schema; migrate, backup and restore connect as it), %s (owner of the base schemas, a group role)\nand %s (what `deskdb serve` connects as).\n\n", db.RoleOwner, db.RoleBases, db.RoleApp)
	switch {
	case conv.NewRoles && credentialsFile != "":
		_, _ = fmt.Fprintf(w, "The two login roles got new passwords; the URLs are in %s.\n\n", credentialsFile)
	case conv.NewRoles:
		_, _ = fmt.Fprintf(w, "The two login roles got new passwords. Set these now; they are shown once:\n\n  DESKDB_DATABASE_URL=%s\n  DESKDB_OWNER_DATABASE_URL=%s\n\n", conv.AppURL, conv.OwnerURL)
		_, _ = fmt.Fprintln(w, "Then run `deskdb serve` with those and `deskdb migrate`, `backup` and `restore` with DESKDB_OWNER_DATABASE_URL.")
		_, _ = fmt.Fprintln(w, "Until you do, this run uses the superuser connection, acting as the owner role.")
		_, _ = fmt.Fprintln(w)
	default:
		_, _ = fmt.Fprintf(w, "The roles existed and keep their passwords. Point DESKDB_DATABASE_URL at %s and DESKDB_OWNER_DATABASE_URL at %s.\n\n", db.RoleApp, db.RoleOwner)
	}
}

// writeCredentials stores the two URLs where only the current user reads them,
// as shell assignments.
func writeCredentials(path string, conv *db.Conversion) error {
	body := fmt.Sprintf("DESKDB_DATABASE_URL='%s'\nDESKDB_OWNER_DATABASE_URL='%s'\n", conv.AppURL, conv.OwnerURL)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(body), 0o600); err != nil {
		return fmt.Errorf("write the role credentials: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("write the role credentials: %w", err)
	}
	return nil
}
