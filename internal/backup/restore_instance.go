package backup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

// Restore loads an archive into the database of the engine.
//
// An instance archive needs an empty database (or ForceReplace) and no running
// server. pg_restore loads the dump in one transaction; what the database held
// before is set aside first and dropped only once the dump is in, so a failed
// restore leaves it as it was. Migrations newer than the archive and the
// layout steps run afterwards.
//
// A base archive adds the base's schema to a running instance, in one
// transaction of the engine's own: pg_restore prints the SQL of the dump,
// which the engine runs together with the base's deskdb rows.
func (e *Engine) Restore(ctx context.Context, src io.ReadSeeker, opts RestoreOptions) (*RestoreResult, error) {
	plan := opts.Plan
	if plan == nil {
		var err error
		if plan, err = e.Preflight(ctx, src, opts); err != nil {
			return nil, err
		}
	}
	tools, err := e.tools()
	if err != nil {
		return nil, err
	}
	m := plan.Manifest
	sums := map[string]EntryInfo{}
	for _, en := range plan.Trailer.Entries {
		sums[en.Name] = en
	}
	if m.Scope.Kind == "instance" {
		if opts.Replace || opts.Fork != nil {
			return nil, errors.New("restore: Replace and Fork need a base archive")
		}
		return e.restoreInstance(ctx, src, plan, opts, tools, sums)
	}
	return e.restoreBase(ctx, src, plan, opts, tools, sums)
}

// ------------------------------------------------------------- instance

func (e *Engine) restoreInstance(ctx context.Context, src io.ReadSeeker, plan *Plan, opts RestoreOptions, tools *pgtools.Tools, sums map[string]EntryInfo) (*RestoreResult, error) {
	m := plan.Manifest
	release, pid, err := lockExclusive(ctx, e.Pool)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := ensureNoServer(ctx, e.Pool, pid); err != nil {
		return nil, err
	}
	state, bases, err := e.targetState(ctx)
	if err != nil {
		return nil, err
	}
	if state == stateInUse && !opts.ForceReplace {
		return nil, ErrTargetInUse
	}

	// The files first: a failed restore can leave unreferenced files behind,
	// never rows that refer to missing ones.
	files := 0
	if !opts.SkipAttachments {
		if files, err = e.restoreFiles(src, sums, nil); err != nil {
			return nil, err
		}
	}

	// What the database holds is renamed aside, not dropped: pg_restore runs
	// in a transaction of its own, and if it fails the old schemas go back.
	present := bases
	if state != stateEmpty {
		var hasDeskdb bool
		if err := e.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = 'deskdb')`).Scan(&hasDeskdb); err != nil {
			return nil, fmt.Errorf("restore: inspect target: %w", err)
		}
		if hasDeskdb {
			present = append([]string{"deskdb"}, present...)
		}
	}
	aside, err := e.setAside(ctx, present)
	if err != nil {
		return nil, err
	}

	// M7-D06: pgvector itself is never restored from the dump (only a
	// superuser may create it): the engine creates it where it may, and
	// without it the vector side tables are left out (review C1).
	var restoreOpts pgtools.RestoreOptions
	list, cleanup, skippedSide, err := e.restoreList(ctx, src, sums, tools)
	if err != nil {
		return nil, e.putBack(ctx, aside, err)
	}
	defer cleanup()
	restoreOpts.UseList = list
	ar, err := openArchive(src, sums)
	if err != nil {
		return nil, e.putBack(ctx, aside, err)
	}
	dump, err := ar.dump()
	if err == nil {
		err = tools.Restore(ctx, dump, restoreOpts)
		if err != nil {
			err = fmt.Errorf("restore: pg_restore: %w", err)
		}
	}
	ar.close()
	if err != nil {
		return nil, e.putBack(ctx, aside, err)
	}

	// The safety nets, and what was set aside goes, in one transaction.
	tx, err := e.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("restore: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	for _, s := range aside {
		if _, err := tx.Exec(ctx, "DROP SCHEMA "+sqlbuilder.Ident(s)+" CASCADE"); err != nil {
			return nil, fmt.Errorf("restore: drop the replaced schema %s: %w", s, err)
		}
	}
	if err := dropConversionTriggers(ctx, tx, nil, true); err != nil {
		return nil, err
	}
	if len(skippedSide) > 0 && e.OnSideTablesSkipped != nil {
		bySchema := map[string][]string{}
		for _, s := range skippedSide {
			schema, table, _ := strings.Cut(s, ".")
			bySchema[schema] = append(bySchema[schema], table)
		}
		for schema, tables := range bySchema {
			if err := e.OnSideTablesSkipped(ctx, tx, schema, tables); err != nil {
				return nil, fmt.Errorf("restore: pause the embedding fields: %w", err)
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("restore: commit: %w", err)
	}

	result := &RestoreResult{Manifest: m, Rows: plan.Rows, Files: files}
	if len(skippedSide) > 0 {
		result.SideTablesSkipped = skippedSide
		result.Notes = append(result.Notes, vectorNote(skippedSide))
	}
	migrations, err := db.LoadMigrations()
	if err != nil {
		return result, err
	}
	result.AppliedMigrations, err = migrations.Apply(ctx, e.Pool)
	if err != nil {
		return result, fmt.Errorf("restore: the data is restored but the newer migrations failed: %w", err)
	}
	// PC03: the views of the read connections went with the replaced schemas.
	// They stay closed until the maintenance process has built them again,
	// which the server asks for.
	if _, err := e.Pool.Exec(ctx, `
		INSERT INTO deskdb.pg_read_changes (connection_id, kind, at)
		SELECT id, 'shrink', now() - interval '1 hour' FROM deskdb.pg_read_connections`); err != nil {
		return result, fmt.Errorf("restore: the data is restored but its read connections could not be marked: %w", err)
	}
	// An archive from an older data layout is upgraded to this build's.
	if _, _, err := db.UpgradeLayout(ctx, e.Pool); err != nil {
		return result, fmt.Errorf("restore: the data is restored but its layout could not be upgraded: %w", err)
	}
	return result, nil
}

// setAside renames the schemas to free names and returns the new names by
// old name.
func (e *Engine) setAside(ctx context.Context, schemas []string) (map[string]string, error) {
	aside := map[string]string{}
	if len(schemas) == 0 {
		return aside, nil
	}
	var suffix [4]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return nil, err
	}
	tx, err := e.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("restore: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	for _, s := range schemas {
		to := s
		if len(to) > 40 {
			to = to[:40]
		}
		to += "_replaced_" + hex.EncodeToString(suffix[:])
		if _, err := tx.Exec(ctx, "ALTER SCHEMA "+sqlbuilder.Ident(s)+" RENAME TO "+sqlbuilder.Ident(to)); err != nil {
			return nil, fmt.Errorf("restore: set %s aside: %w", s, err)
		}
		aside[s] = to
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("restore: set the old schemas aside: %w", err)
	}
	return aside, nil
}

// putBack gives the schemas set aside their names again after a failed
// restore and returns cause.
func (e *Engine) putBack(ctx context.Context, aside map[string]string, cause error) error {
	if len(aside) == 0 {
		return cause
	}
	ctx = context.WithoutCancel(ctx)
	tx, err := e.Pool.Begin(ctx)
	if err == nil {
		defer func() { _ = tx.Rollback(ctx) }()
		for from, to := range aside {
			if _, err = tx.Exec(ctx, "ALTER SCHEMA "+sqlbuilder.Ident(to)+" RENAME TO "+sqlbuilder.Ident(from)); err != nil {
				break
			}
		}
		if err == nil {
			err = tx.Commit(ctx)
		}
	}
	if err != nil {
		var names []string
		for _, to := range aside {
			names = append(names, to)
		}
		return fmt.Errorf("%w; the previous contents are in the schemas %s and could not be renamed back: %v", cause, strings.Join(names, ", "), err)
	}
	return cause
}

// dropConversionTriggers removes the triggers that note writes for field
// conversions in the base schemas (all but deskdb when schemas is nil). With
// orphansOnly it removes only those without a running conversion row.
func dropConversionTriggers(ctx context.Context, tx pgx.Tx, schemas []string, orphansOnly bool) error {
	rows, err := tx.Query(ctx, `
		SELECT n.nspname, c.relname, t.tgname,
		       COALESCE(substring(pg_get_triggerdef(t.oid) FROM 'conversion_note_write\(''([0-9a-f-]+)''\)'), '')
		FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE NOT t.tgisinternal AND t.tgfoid = to_regproc($1)
		  AND n.nspname <> 'deskdb' AND ($2::text[] IS NULL OR n.nspname = ANY($2))
		ORDER BY 1, 2, 3`, conversionFunction, schemas)
	if err != nil {
		return fmt.Errorf("restore: list conversion triggers: %w", err)
	}
	type trig struct{ schema, table, name, conversion string }
	var list []trig
	for rows.Next() {
		var t trig
		if err := rows.Scan(&t.schema, &t.table, &t.name, &t.conversion); err != nil {
			rows.Close()
			return err
		}
		list = append(list, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, t := range list {
		if orphansOnly && t.conversion != "" {
			var running bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.field_conversions WHERE id::text = $1 AND state = 'running')`, t.conversion).Scan(&running); err != nil {
				return fmt.Errorf("restore: read field conversions: %w", err)
			}
			if running {
				continue
			}
		}
		if _, err := tx.Exec(ctx, "DROP TRIGGER "+sqlbuilder.Ident(t.name)+" ON "+sqlbuilder.Ident(t.schema, t.table)); err != nil {
			return fmt.Errorf("restore: drop conversion trigger %s: %w", t.name, err)
		}
	}
	return nil
}
