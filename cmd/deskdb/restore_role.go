package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/kernel"
)

// withOwnerURL lets a command that runs as the database owner role do without
// DESKDB_DATABASE_URL: the owner's URL stands in for it when that is unset.
// `deskdb migrate` and `deskdb restore` read only AdminDatabaseURL, which is
// the owner's, so the runtime role's URL is not needed for them; configuration
// loading requires one all the same.
func withOwnerURL(environ []string) []string {
	var owner, runtime string
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, "DESKDB_OWNER_DATABASE_URL="); ok {
			owner = v
		} else if v, ok := strings.CutPrefix(kv, "DESKDB_DATABASE_URL="); ok {
			runtime = v
		}
	}
	if owner == "" || runtime != "" {
		return environ
	}
	return append(append([]string(nil), environ...), "DESKDB_DATABASE_URL="+owner)
}

// checkRestoreRole stops a restore early, before the archive is read and
// before anything is written, when the connection it would use cannot create
// schemas in the database (the runtime role deskdb_app cannot), or cannot
// replace the deskdb schema that is already there. M5 drill D1/D8.
func checkRestoreRole(ctx context.Context, cfg *kernel.Config) error {
	conn, err := db.Connect(ctx, cfg.AdminDatabaseURL())
	if err != nil {
		return fmt.Errorf("connect to the database: %w", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	st, err := db.InspectRole(ctx, conn)
	if err != nil {
		return err
	}
	if st.Superuser {
		return nil
	}
	var canCreate, schemaExists bool
	var database string
	if err := conn.QueryRow(ctx, `SELECT current_database(), has_database_privilege(current_database(), 'CREATE'),
		to_regnamespace('deskdb') IS NOT NULL`).Scan(&database, &canCreate, &schemaExists); err != nil {
		return fmt.Errorf("check the database role: %w", err)
	}
	if canCreate && (!schemaExists || st.OwnsSchema) {
		return nil
	}
	if cfg.OwnerDatabaseURL == "" {
		return fmt.Errorf("restore needs the database owner role, but the connection DESKDB_DATABASE_URL is the runtime role %s, which cannot create or replace the DeskDB schemas in database %s. "+
			"Set DESKDB_OWNER_DATABASE_URL to the owner role's URL (deskdb_owner) for this command; with compose, run it in the deskdb-maintain service: "+
			"`docker compose run --rm deskdb-maintain restore ...`. Nothing was changed", st.User, database)
	}
	return fmt.Errorf("restore needs the database owner role, but DESKDB_OWNER_DATABASE_URL connects as %s, which cannot create or replace the DeskDB schemas in database %s. "+
		"Use the URL of the role that owns the database (deskdb_owner). Nothing was changed", st.User, database)
}
