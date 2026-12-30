package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/fsinfo"
)

// RestoreOptions tunes a restore.
type RestoreOptions struct {
	// ForceReplace allows restoring into a database that already holds data:
	// the deskdb schema and every base schema are dropped first.
	ForceReplace bool
	// SkipAttachments leaves the attachment files out of the restore.
	SkipAttachments bool
	// SkipAppDatabases leaves the app databases of an instance archive out.
	SkipAppDatabases bool
	// TargetSchema is for base-scoped archives: the schema to create. It
	// defaults to the schema the base had.
	TargetSchema string
	// Metadata is for base-scoped archives: also insert the base's rows of the
	// deskdb schema. They refer to workspace and user rows that must already
	// exist, and they must not exist yet.
	Metadata bool
	// Plan is the result of Preflight. Without it Restore runs the checks.
	Plan *Plan
	// TrustedSigningKeys are the ids of the signing keys the archive may be
	// signed by (M5-S15): the key in the recovery kit. Empty: the engine's
	// signer's keys, and when it has none the signature is only checked for
	// integrity, with a warning.
	TrustedSigningKeys []string
	// RequireSignature refuses an archive that is not signed. Off by default:
	// archives written before M5-S15 are unsigned and must still restore.
	RequireSignature bool

	// Replace is for base archives: restore over the base that exists, in the
	// one transaction. The base keeps its row, its members and permissions,
	// its share links (those whose view the archive has), comments and record
	// history; its tables, fields, views, links and records are replaced by
	// the archive's, with their original ids. The old schema is dropped in
	// the transaction, so a failure changes nothing. Implies Metadata.
	Replace bool
	// Fork is for base archives: restore as a new base with new ids for
	// everything the archive holds. Implies Metadata. The new base gets no
	// members, permissions, share links, comments, history or webhooks, and
	// its automations are turned off.
	Fork *ForkOptions
	// PostLoad runs in the restore transaction after all rows are loaded,
	// before the commit. An error rolls the restore back.
	PostLoad func(ctx context.Context, tx pgx.Tx, info LoadInfo) error
	// Progress is told how many of the archive's rows are loaded.
	Progress func(done, total int64)
	// Actor is who runs a base restore. The trash entries a restore
	// recreates name the person who deleted the thing; when that account no
	// longer exists they name the actor (or else a workspace owner).
	Actor *uuid.UUID
}

// ForkOptions describes the base that Restore creates from an archive.
type ForkOptions struct {
	// Workspace is the workspace of the new base.
	Workspace uuid.UUID
}

// LoadInfo tells PostLoad which base was restored.
type LoadInfo struct {
	// BaseID is the base that now holds the data: the archive's own for a
	// Replace, a new one for a Fork.
	BaseID uuid.UUID
	// Schema is the PostgreSQL schema of the base.
	Schema string
	// WorkspaceID is the base's workspace.
	WorkspaceID uuid.UUID
	// Dropped is what a Replace could not keep, by deskdb table.
	Dropped map[string]int64
}

// Plan is what a restore will do, as found by Preflight.
type Plan struct {
	Manifest Manifest
	Trailer  Trailer
	// Signature is what the archive says about its signature (M5-S15).
	Signature crypt.SignatureStatus
	// TargetState is "empty", "unused" (migrated, no data) or "in use" for an
	// instance restore.
	TargetState string
	// Rows is the number of rows in the archive.
	Rows            int64
	AttachmentFiles int
	AttachmentBytes int64
	// PendingMigrations are the migrations of this build that are newer than
	// the archive; they run after the data is loaded.
	PendingMigrations []int64
	Warnings          []string
}

// RestoreResult reports a finished restore.
type RestoreResult struct {
	Manifest          Manifest
	Rows              int64
	Files             int
	AppliedMigrations []int64
	// BaseID is the base a Replace or Fork restored into.
	BaseID uuid.UUID
	// Dropped counts rows of the base that a Replace could not keep because
	// what they belong to is not in the archive, by deskdb table.
	Dropped map[string]int64
	// CopyFiles lists attachment objects that a Fork on S3 must copy itself:
	// the archive holds keys, not objects. Keys are "<workspace>/<file>".
	CopyFiles []FileCopy
	// SideTablesSkipped lists the vector side tables (M7-D12) the restore left
	// out because the target has no pgvector, as "schema.table"; Notes says so
	// in words.
	SideTablesSkipped []string
	Notes             []string
	// AppDatabases is what became of the app databases of the archive.
	AppDatabases []AppRestore
}

// FileCopy is one stored object a fork gives a key of its own.
type FileCopy struct{ From, To string }

// ErrTargetInUse means the target database holds data and ForceReplace was
// not given.
var ErrTargetInUse = errors.New("the target database is not empty; use --force-replace to replace its contents")

// Preflight checks an archive and its target without changing anything: the
// checksums, the format and migration versions, the PostgreSQL version, that
// the target is empty (instance archives), that no server runs against it
// and that there is room for the attachment files.
func (e *Engine) Preflight(ctx context.Context, src io.ReadSeeker, opts RestoreOptions) (*Plan, error) {
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("restore: rewind archive: %w", err)
	}
	sum, err := verifyArchive(src)
	if err != nil {
		return nil, err
	}
	m := sum.manifest
	plan := &Plan{Manifest: m, Trailer: sum.trailer, AttachmentFiles: sum.files, AttachmentBytes: sum.fileBytes, Signature: sum.signature}
	// M5-S15: the signature must be valid (checked while reading) and, when we know
	// which key to expect, be that key's. A base archive is the instance's own
	// snapshot and is only judged when it carries a signature.
	if m.Scope.Kind == "instance" || sum.signature.Present {
		trusted := opts.TrustedSigningKeys
		if len(trusted) == 0 && e.Signer != nil {
			trusted = e.Signer.TrustedKeyIDs(ctx)
		}
		warning, err := sum.signature.Assess(trusted, opts.RequireSignature)
		if err != nil {
			return nil, fmt.Errorf("restore: %w", err)
		}
		if warning != "" {
			plan.Warnings = append(plan.Warnings, warning)
		}
	}
	for _, t := range sum.trailer.Tables {
		plan.Rows += t.Rows
	}

	if m.Format == 1 {
		return nil, fmt.Errorf("restore: archive format 1 was written by a development build before backups used pg_dump; this build reads format %d only, so write a new backup with this build", FormatVersion)
	}
	if m.Format != FormatVersion {
		return nil, fmt.Errorf("restore: archive format %d is not known to this build (it reads format %d)", m.Format, FormatVersion)
	}
	if m.Scope.Kind == ScopeAppDatabase {
		return nil, fmt.Errorf("restore: the archive holds only the app database %s; restore it with --app-database %s",
			strings.Join(sum.trailer.GoodAppDatabases(), ", "), strings.TrimPrefix(strings.Join(sum.trailer.GoodAppDatabases(), ""), "app_"))
	}
	if m.Scope.Kind != "instance" && m.Scope.Kind != "base" {
		return nil, fmt.Errorf("restore: unknown archive scope %q", m.Scope.Kind)
	}

	migrations, err := db.LoadMigrations()
	if err != nil {
		return nil, err
	}
	known := map[int64]db.Migration{}
	var newest int64
	for _, mig := range migrations.All() {
		known[mig.Version] = mig
		newest = max(newest, mig.Version)
	}
	if m.MigrationVersion > newest {
		return nil, fmt.Errorf("restore: the archive is at migration %d but this DeskDB knows migrations up to %d; use a newer DeskDB",
			m.MigrationVersion, newest)
	}
	for _, ref := range m.Migrations {
		mig, ok := known[ref.Version]
		if !ok || mig.Checksum != ref.Checksum {
			return nil, fmt.Errorf("restore: migration %d (%s) of the archive differs from this build; the archive comes from a different DeskDB lineage", ref.Version, ref.Name)
		}
	}
	for _, mig := range migrations.All() {
		if mig.Version > m.MigrationVersion {
			plan.PendingMigrations = append(plan.PendingMigrations, mig.Version)
		}
	}
	if m.Layout() > db.LayoutVersion {
		return nil, fmt.Errorf("restore: the archive has data layout %d but this DeskDB knows layouts up to %d; use a newer DeskDB: %w",
			m.Layout(), db.LayoutVersion, db.ErrLayoutNewer)
	}
	if m.Scope.Kind == "base" && m.Layout() < db.LayoutVersion {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("the archive has data layout %d; the base's data is upgraded to layout %d as it is restored", m.Layout(), db.LayoutVersion))
	}

	if err := db.CheckVersion(ctx, e.Pool); err != nil {
		return nil, fmt.Errorf("restore: target: %w", err)
	}
	var raw string
	if err := e.Pool.QueryRow(ctx, "SHOW server_version_num").Scan(&raw); err != nil {
		return nil, fmt.Errorf("restore: read target version: %w", err)
	}
	var target int
	if _, err := fmt.Sscanf(raw, "%d", &target); err != nil {
		return nil, fmt.Errorf("restore: unexpected PostgreSQL version %q", raw)
	}
	if target/10000 < m.ServerVersionNum/10000 {
		return nil, fmt.Errorf("restore: the archive was written by PostgreSQL %d and the target runs PostgreSQL %d; restore into the same or a newer major version",
			m.ServerVersionNum/10000, target/10000)
	}

	files := !opts.SkipAttachments && sum.files > 0
	if files && e.s3Files() {
		return nil, errors.New("restore: the archive holds attachment files but this instance stores attachments in S3; restoring files into S3 is not supported, use --skip-attachments and upload the files from the archive yourself")
	}
	if !opts.SkipAttachments && m.AttachmentBackend == "s3" {
		plan.Warnings = append(plan.Warnings, "the archive lists S3 object keys only; the objects themselves are not in the archive and must still exist in the bucket")
	}
	if len(sum.trailer.MissingFiles) > 0 {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("%d attachment file(s) were missing from storage when the archive was written", len(sum.trailer.MissingFiles)))
	}
	if w := sum.trailer.AppDatabasesWarning(); w != "" {
		plan.Warnings = append(plan.Warnings, w)
	}
	if files {
		dir := fsinfo.NearestExisting(e.localFiles().Dir())
		if free, _, _, _ := fsinfo.Usage(dir); free >= 0 && free < sum.fileBytes {
			return nil, fmt.Errorf("restore: the attachments need %d bytes but only %d are free in %s", sum.fileBytes, free, dir)
		}
	}
	if m.Scope.Kind == "instance" && m.MigrationVersion < db.LayoutMigration {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("the archive is from before the data layout was recorded (migration %d); its data is upgraded to layout %d after the restore", m.MigrationVersion, db.LayoutVersion))
	}
	plan.Warnings = append(plan.Warnings, m.Notes...)

	if m.Scope.Kind == "base" {
		err = e.preflightBase(ctx, m, opts)
	} else {
		plan.TargetState, err = e.preflightInstance(ctx, opts)
	}
	if err != nil {
		return nil, err
	}
	return plan, nil
}

// targetSchemaOf is the schema a base archive is restored into.
func targetSchemaOf(m Manifest, opts RestoreOptions) string {
	if opts.TargetSchema != "" {
		return opts.TargetSchema
	}
	return m.Scope.SchemaName
}

func (e *Engine) preflightBase(ctx context.Context, m Manifest, opts RestoreOptions) error {
	if opts.Replace && opts.Fork != nil {
		return errors.New("restore: Replace and Fork exclude each other")
	}
	target := targetSchemaOf(m, opts)
	var exists bool
	if err := e.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)`, target).Scan(&exists); err != nil {
		return fmt.Errorf("restore: check schema: %w", err)
	}
	if opts.Replace {
		var schema string
		err := e.Pool.QueryRow(ctx, `SELECT schema_name FROM deskdb.bases WHERE id = $1`, m.Scope.BaseID).Scan(&schema)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("restore: base %s does not exist; there is nothing to replace", m.Scope.BaseID)
		}
		if err != nil {
			return fmt.Errorf("restore: read base: %w", err)
		}
		if schema != target {
			return fmt.Errorf("restore: the base lives in schema %s, the archive was written from %s", schema, target)
		}
		exists = false
	}
	if exists {
		return fmt.Errorf("restore: schema %s already exists; choose another target schema", target)
	}
	rows, err := e.Pool.Query(ctx, `SELECT version, checksum FROM deskdb.schema_migrations`)
	if err != nil {
		return fmt.Errorf("restore: the target database is not migrated: %w", err)
	}
	have := map[int64]string{}
	for rows.Next() {
		var v int64
		var sum string
		if err := rows.Scan(&v, &sum); err != nil {
			rows.Close()
			return err
		}
		have[v] = sum
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, ref := range m.Migrations {
		if have[ref.Version] != ref.Checksum {
			return fmt.Errorf("restore: the target database lacks migration %d (%s) that the archive was written with", ref.Version, ref.Name)
		}
	}
	return nil
}

// preflightInstance classifies the target database and checks that no server
// uses it.
func (e *Engine) preflightInstance(ctx context.Context, opts RestoreOptions) (string, error) {
	release, pid, err := lockExclusive(ctx, e.Pool)
	if err != nil {
		return "", err
	}
	defer release()
	if err := ensureNoServer(ctx, e.Pool, pid); err != nil {
		return "", err
	}
	state, _, err := e.targetState(ctx)
	if err != nil {
		return "", err
	}
	if state == stateInUse && !opts.ForceReplace {
		return "", ErrTargetInUse
	}
	return state, nil
}

const (
	stateEmpty  = "empty"
	stateUnused = "unused"
	stateInUse  = "in use"
)

// TargetInUse reports whether the database holds DeskDB data (users,
// workspaces or bases), as a restore classifies it.
func (e *Engine) TargetInUse(ctx context.Context) (bool, error) {
	state, _, err := e.targetState(ctx)
	return state == stateInUse, err
}

// targetState looks at what the target database holds. A database that holds
// schemas DeskDB did not create is never restored into, forced or not.
func (e *Engine) targetState(ctx context.Context) (state string, baseSchemas []string, err error) {
	rows, err := e.Pool.Query(ctx, `
		SELECT nspname FROM pg_namespace
		WHERE nspname NOT LIKE 'pg\_%' AND nspname NOT IN ('information_schema', 'public') ORDER BY nspname`)
	if err != nil {
		return "", nil, fmt.Errorf("restore: list schemas: %w", err)
	}
	var present []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			rows.Close()
			return "", nil, err
		}
		present = append(present, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", nil, err
	}
	if len(present) == 0 {
		return stateEmpty, nil, nil
	}
	hasDeskdb := false
	registered := map[string]bool{}
	var foreign []string
	var bases []string
	var haveBases bool
	if err := e.Pool.QueryRow(ctx, `SELECT to_regclass('deskdb.bases') IS NOT NULL`).Scan(&haveBases); err != nil {
		return "", nil, err
	}
	if haveBases {
		r, err := e.Pool.Query(ctx, `SELECT schema_name FROM deskdb.bases`)
		if err != nil {
			return "", nil, fmt.Errorf("restore: list bases: %w", err)
		}
		for r.Next() {
			var s string
			if err := r.Scan(&s); err != nil {
				r.Close()
				return "", nil, err
			}
			registered[s] = true
		}
		r.Close()
		if err := r.Err(); err != nil {
			return "", nil, err
		}
	}
	for _, s := range present {
		switch {
		case s == "deskdb":
			hasDeskdb = true
		case registered[s] || strings.HasPrefix(s, "b_") || derivedSchema(s): // M6-A15: SQL views go with the bases
			bases = append(bases, s)
		default:
			foreign = append(foreign, s)
		}
	}
	if len(foreign) > 0 {
		return "", nil, fmt.Errorf("restore: the target database holds schemas DeskDB did not create (%v); restore into a database of its own", foreign)
	}
	if !hasDeskdb {
		if len(bases) > 0 {
			return stateInUse, bases, nil
		}
		return stateEmpty, bases, nil
	}
	used := false
	for _, t := range []string{"users", "workspaces", "bases"} {
		var n int
		err := e.Pool.QueryRow(ctx, `SELECT CASE WHEN to_regclass('deskdb.`+t+`') IS NULL THEN 0
			ELSE (xpath('/row/n/text()', query_to_xml('SELECT count(*) AS n FROM deskdb.`+t+`', false, true, '')))[1]::text::int END`).Scan(&n)
		if err != nil {
			return "", nil, fmt.Errorf("restore: count %s: %w", t, err)
		}
		if n > 0 {
			used = true
		}
	}
	if used || len(bases) > 0 {
		return stateInUse, bases, nil
	}
	return stateUnused, bases, nil
}
