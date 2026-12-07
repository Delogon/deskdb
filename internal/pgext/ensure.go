package pgext

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

// KindEnsure is the job kind that creates and updates the extension. It needs
// the owner role, so in the role split `deskdb maintain` runs it
// (app.MaintenanceKinds).
const KindEnsure = "pgext.ensure"

// EnsureSchedule is how often it runs besides once at every start.
const EnsureSchedule = "@every 10m"

// Outcome is what one Ensure did.
type Outcome struct {
	// Action is "none" (nothing to do), "off" (the setting is off), "skipped"
	// (not installed on the server, or too old), "created", "updated",
	// "granted" (only the schema right was missing) or "refused" (the role
	// may not create the extension: the admin page shows the SQL).
	Action string
	Reason string
}

// Ensure creates the extension where it is available and the setting is auto,
// updates it when the server's files are newer, and gives the application
// role USAGE on deskdb_ext. It must run as the owner role (the maintenance
// process, or a single-role setup). A refusal by PostgreSQL is not an error:
// it is recorded so that the admin page shows the SQL for a database
// administrator, and DeskDB goes on without the extension.
func (s *Service) Ensure(ctx context.Context) (Outcome, error) {
	defer func() { _, _ = s.Refresh(context.WithoutCancel(ctx)) }()
	if s.currentMode(ctx) == "off" {
		return Outcome{Action: "off", Reason: "extensions." + s.name + " is off"}, nil
	}
	r, err := s.inspect(ctx, s.name)
	if err != nil {
		return Outcome{}, err
	}
	switch {
	case r.installed == "" && r.available == "":
		return Outcome{Action: "skipped", Reason: "the server has no " + s.name + " extension installed"}, nil
	case r.installed == "" && CompareVersions(r.available, s.min) < 0:
		return Outcome{Action: "skipped", Reason: fmt.Sprintf("the server has %s %s, older than the minimum %s", s.name, r.available, s.min)}, nil
	case r.installed == "":
		return s.create(ctx, r)
	case r.schema != Schema:
		return Outcome{Action: "skipped", Reason: fmt.Sprintf("%s is created in the schema %q, not %s", s.name, r.schema, Schema)}, nil
	}
	// Created. Bring it up to the server's files, then make sure the
	// application role can use it.
	if CompareVersions(r.installed, r.available) < 0 {
		return s.update(ctx, r)
	}
	if !r.canUse {
		tx, err := s.begin(ctx)
		if err != nil {
			return Outcome{}, err
		}
		defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
		if err := s.grant(ctx, tx); err != nil {
			return Outcome{}, fmt.Errorf("pgext: grant usage on %s: %w", Schema, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return Outcome{}, err
		}
		return Outcome{Action: "granted"}, nil
	}
	return Outcome{Action: "none"}, nil
}

// beginner is what a pool or a connection offers to start a transaction.
type beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

func (s *Service) begin(ctx context.Context) (pgx.Tx, error) {
	b, ok := s.db.(beginner)
	if !ok {
		return nil, fmt.Errorf("pgext: the database handle cannot begin a transaction")
	}
	return b.Begin(ctx)
}

func (s *Service) create(ctx context.Context, r reading) (Outcome, error) {
	ident := sqlbuilder.Ident(s.name)
	schema := sqlbuilder.Ident(Schema)
	tx, err := s.begin(ctx)
	if err != nil {
		return Outcome{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	steps := []string{
		"CREATE SCHEMA IF NOT EXISTS " + schema,
		"CREATE EXTENSION IF NOT EXISTS " + ident + " SCHEMA " + schema,
	}
	for _, q := range steps {
		if _, err := tx.Exec(ctx, q); err != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
			return s.failed(ctx, err)
		}
	}
	if err := s.grant(ctx, tx); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return s.failed(ctx, err)
	}
	var version string
	if err := tx.QueryRow(ctx, `SELECT extversion FROM pg_extension WHERE extname = $1`, s.name).Scan(&version); err != nil {
		return Outcome{}, err
	}
	if err := audit.Record(ctx, tx, audit.Entry{
		Action: audit.ExtensionCreated, ObjectType: "extension", ObjectID: s.name,
		Details: map[string]any{"name": s.name, "version": version, "schema": Schema},
	}); err != nil {
		return Outcome{}, err
	}
	if err := s.writeAttempt(ctx, tx, ExtensionAttempt{At: time.Now().UTC(), Action: "created"}); err != nil {
		return Outcome{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Outcome{}, err
	}
	s.log.Info("pgext: created the extension", "extension", s.name, "version", version, "schema", Schema)
	return Outcome{Action: "created", Reason: version}, nil
}

// failed records why creating did not work: a refusal for lack of rights is an
// ordinary result (the admin page shows the SQL), anything else an error the
// job reports.
func (s *Service) failed(ctx context.Context, cause error) (Outcome, error) {
	action := "failed"
	if isRefused(cause) {
		action = "refused"
	}
	if err := s.writeAttempt(context.WithoutCancel(ctx), s.db, ExtensionAttempt{At: time.Now().UTC(), Action: action, Error: cause.Error()}); err != nil {
		s.log.Warn("pgext: record the attempt", "err", err)
	}
	if action == "refused" {
		s.log.Warn("pgext: this database role may not create the extension; the admin page shows the SQL for a database administrator", "extension", s.name, "err", cause)
		return Outcome{Action: "refused", Reason: cause.Error()}, nil
	}
	return Outcome{}, fmt.Errorf("pgext: create %s: %w", s.name, cause)
}

func (s *Service) update(ctx context.Context, r reading) (Outcome, error) {
	tx, err := s.begin(ctx)
	if err != nil {
		return Outcome{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, "ALTER EXTENSION "+sqlbuilder.Ident(s.name)+" UPDATE"); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return s.failed(ctx, err)
	}
	if err := s.grant(ctx, tx); err != nil {
		return Outcome{}, err
	}
	var version string
	if err := tx.QueryRow(ctx, `SELECT extversion FROM pg_extension WHERE extname = $1`, s.name).Scan(&version); err != nil {
		return Outcome{}, err
	}
	if err := audit.Record(ctx, tx, audit.Entry{
		Action: audit.ExtensionUpdated, ObjectType: "extension", ObjectID: s.name,
		Details: map[string]any{"name": s.name, "from": r.installed, "version": version},
	}); err != nil {
		return Outcome{}, err
	}
	if err := s.writeAttempt(ctx, tx, ExtensionAttempt{At: time.Now().UTC(), Action: "updated"}); err != nil {
		return Outcome{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Outcome{}, err
	}
	s.log.Info("pgext: updated the extension", "extension", s.name, "from", r.installed, "to", version)
	return Outcome{Action: "updated", Reason: version}, nil
}

// grant gives the application role, and the role that owns the base tables,
// USAGE on the schema, where those roles exist (a single-role setup has no
// other role to give it to). The base role creates the side tables of
// embedding fields, whose vector column needs the type in the schema.
func (s *Service) grant(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `
		DO $$ BEGIN
			IF EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = 'deskdb_ext') THEN
				IF to_regrole('deskdb_app') IS NOT NULL THEN
					GRANT USAGE ON SCHEMA deskdb_ext TO deskdb_app;
				END IF;
				IF to_regrole('deskdb_bases') IS NOT NULL THEN
					GRANT USAGE ON SCHEMA deskdb_ext TO deskdb_bases;
				END IF;
			END IF;
		END $$`)
	return err
}
