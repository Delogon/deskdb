package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Engine writes and restores archives against one database.
type Engine struct {
	// Pool is the database to back up, or the target of a restore.
	Pool *pgxpool.Pool
	// DataDir is DESKDB_DATA_DIR. Local attachment files live in its
	// attachments directory.
	DataDir string
	// Backend is "local" (also the empty value) or "s3". With s3 the archive
	// carries the object keys but not the objects.
	Backend    string
	S3Bucket   string
	S3Endpoint string
	S3Region   string
	// Version is the DeskDB version recorded in a manifest.
	Version string
	Log     *slog.Logger
}

func (e *Engine) log() *slog.Logger {
	if e.Log != nil {
		return e.Log
	}
	return slog.Default()
}

func (e *Engine) attachmentsRoot() string { return filepath.Join(e.DataDir, "attachments") }

// Result is what a finished backup reports.
type Result struct {
	Manifest Manifest
	Trailer  Trailer
}

// attachmentRef is one stored file that the database refers to.
type attachmentRef struct {
	workspace uuid.UUID
	file      uuid.UUID
	thumbnail bool
}

// blobKey is the storage key of an attachment, as internal/attachments
// builds it. The round-trip test downloads a restored file, which fails if
// the two ever disagree.
func blobKey(workspace, file uuid.UUID, thumbnail bool) string {
	name := file.String()
	if thumbnail {
		name += ".png"
	}
	return workspace.String() + "/" + name
}

// Backup streams an archive of scope to w. It reads the database in one
// REPEATABLE READ, read-only transaction, so concurrent writes never tear
// the archive, and it holds at most a few megabytes of a table in memory.
func (e *Engine) Backup(ctx context.Context, w io.Writer, scope Scope) (*Result, error) {
	conn, err := e.Pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("backup: connect: %w", err)
	}
	defer conn.Release()
	tx, err := conn.Conn().BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("backup: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	// The snapshot is taken by the first statement. Exporting it makes it
	// available to extra connections should the dump ever be parallelised.
	var snapshot string
	if err := tx.QueryRow(ctx, "SELECT pg_export_snapshot()").Scan(&snapshot); err != nil {
		return nil, fmt.Errorf("backup: take snapshot: %w", err)
	}
	for _, s := range []string{
		"SET LOCAL statement_timeout = 0",
		"SET LOCAL idle_in_transaction_session_timeout = 0",
		// Qualified names in everything the server prints, whatever the
		// role's search_path is.
		"SET LOCAL search_path = pg_catalog",
	} {
		if _, err := tx.Exec(ctx, s); err != nil {
			return nil, fmt.Errorf("backup: %s: %w", s, err)
		}
	}

	m := Manifest{Kind: Kind, Format: FormatVersion, DeskDBVersion: e.Version, Snapshot: snapshot,
		CreatedAt: time.Now().UTC().Truncate(time.Second), Scope: ScopeInfo{Kind: "instance"}}
	var serverVersion string
	if err := tx.QueryRow(ctx, "SHOW server_version_num").Scan(&serverVersion); err != nil {
		return nil, fmt.Errorf("backup: read server version: %w", err)
	}
	if _, err := fmt.Sscanf(serverVersion, "%d", &m.ServerVersionNum); err != nil {
		return nil, fmt.Errorf("backup: unexpected server version %q", serverVersion)
	}
	if m.Migrations, err = readMigrations(ctx, tx); err != nil {
		return nil, err
	}
	m.MigrationVersion = m.Migrations[len(m.Migrations)-1].Version

	// Which base schemas are in scope.
	var schemas []string
	var baseWorkspace uuid.UUID
	if scope.Base != nil {
		var schema string
		err := tx.QueryRow(ctx, `SELECT schema_name, workspace_id FROM deskdb.bases WHERE id = $1`, *scope.Base).Scan(&schema, &baseWorkspace)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("backup: base %s does not exist", *scope.Base)
		}
		if err != nil {
			return nil, fmt.Errorf("backup: read base: %w", err)
		}
		m.Scope = ScopeInfo{Kind: "base", BaseID: *scope.Base, SchemaName: schema}
		schemas = []string{schema}
	} else {
		if schemas, err = instanceSchemas(ctx, tx, &m); err != nil {
			return nil, err
		}
	}
	m.Schemas = schemas

	tables, err := deskdbTables(ctx, tx)
	if err != nil {
		return nil, err
	}
	if scope.Base != nil {
		var kept []TableInfo
		for _, t := range tables {
			_, scoped := baseFilters[t.Name]
			if !scoped && !instanceOnly[t.Name] {
				return nil, unsupported("deskdb.%s is not classified for base-scoped backups; add it to baseFilters or instanceOnly in internal/backup/scope.go", t.Name)
			}
			if scoped {
				kept = append(kept, t)
			}
		}
		tables = kept
	}
	m.Tables = tables

	// Describe every base schema before anything is written, so that an
	// unsupported object stops the backup before it produces a partial file.
	dumps := make([]SchemaDump, 0, len(schemas))
	for _, s := range schemas {
		d, err := describeSchema(ctx, tx, s)
		if err != nil {
			return nil, err
		}
		dumps = append(dumps, d)
	}

	// Attachments: decide what goes into the archive while the snapshot is
	// still open.
	var refs []attachmentRef
	switch e.Backend {
	case "s3":
		m.AttachmentBackend = "s3"
		if refs, err = attachmentRefs(ctx, tx, scope.Base); err != nil {
			return nil, err
		}
	default:
		m.AttachmentBackend = "local"
		if scope.Base != nil {
			if refs, err = attachmentRefs(ctx, tx, scope.Base); err != nil {
				return nil, err
			}
		}
	}

	aw := newArchiveWriter(w, m.CreatedAt)
	if err := aw.jsonEntry(manifestName, m); err != nil {
		return nil, err
	}
	for _, d := range dumps {
		if err := aw.jsonEntry(schemaDir+d.Name+".json", d); err != nil {
			return nil, err
		}
	}

	trailer := Trailer{}
	pgConn := tx.Conn().PgConn()
	copyOut := func(schema, table, sql string) error {
		cw := &chunkWriter{a: aw, prefix: dataPrefix(schema, table)}
		if _, err := pgConn.CopyTo(ctx, cw, "COPY ("+sql+") TO STDOUT"); err != nil {
			if cw.err != nil {
				return cw.err
			}
			return fmt.Errorf("backup: copy %s.%s: %w", schema, table, err)
		}
		if err := cw.flush(); err != nil {
			return err
		}
		trailer.Tables = append(trailer.Tables, TableRows{Schema: schema, Table: table, Rows: cw.rows})
		return nil
	}

	var deskdbNames []string
	for _, t := range tables {
		sql := "SELECT " + quoteList(t.Columns) + " FROM " + quoteIdent("deskdb", t.Name)
		if scope.Base != nil {
			sql = baseSelect(t.Name, t.Columns, *scope.Base)
		}
		if err := copyOut("deskdb", t.Name, sql); err != nil {
			return nil, err
		}
		deskdbNames = append(deskdbNames, t.Name)
	}
	seqs, err := ownedSequences(ctx, tx, "deskdb", deskdbNames)
	if err != nil {
		return nil, err
	}
	trailer.Sequences = append(trailer.Sequences, seqs...)

	for _, d := range dumps {
		var names []string
		for _, t := range d.Tables {
			cols := copyColumns(t)
			if len(cols) == 0 {
				return nil, unsupported("table %s.%s has no columns that can be copied", d.Name, t.Name)
			}
			if err := copyOut(d.Name, t.Name, "SELECT "+quoteList(cols)+" FROM "+quoteIdent(d.Name, t.Name)); err != nil {
				return nil, err
			}
			names = append(names, t.Name)
		}
		seqs, err := ownedSequences(ctx, tx, d.Name, names)
		if err != nil {
			return nil, err
		}
		trailer.Sequences = append(trailer.Sequences, seqs...)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("backup: end snapshot: %w", err)
	}

	switch {
	case e.Backend == "s3":
		keys := S3Keys{Bucket: e.S3Bucket, Endpoint: e.S3Endpoint, Region: e.S3Region, Keys: []string{}}
		for _, r := range refs {
			keys.Keys = append(keys.Keys, blobKey(r.workspace, r.file, false))
			if r.thumbnail {
				keys.Keys = append(keys.Keys, blobKey(r.workspace, r.file, true))
			}
		}
		sort.Strings(keys.Keys)
		if err := aw.jsonEntry(s3KeysName, keys); err != nil {
			return nil, err
		}
	case scope.Base != nil:
		var keys []string
		for _, r := range refs {
			keys = append(keys, blobKey(r.workspace, r.file, false))
			if r.thumbnail {
				keys = append(keys, blobKey(r.workspace, r.file, true))
			}
		}
		sort.Strings(keys)
		if trailer.MissingFiles, err = e.writeFiles(aw, keys); err != nil {
			return nil, err
		}
	default:
		if trailer.MissingFiles, err = e.writeAllFiles(aw); err != nil {
			return nil, err
		}
	}
	for _, name := range trailer.MissingFiles {
		e.log().Warn("backup: attachment file referenced but not found", "key", name)
	}

	trailer.Entries = aw.entries
	if err := aw.jsonEntry(trailerName, trailer); err != nil {
		return nil, err
	}
	if err := aw.close(); err != nil {
		return nil, fmt.Errorf("backup: finish archive: %w", err)
	}
	return &Result{Manifest: m, Trailer: trailer}, nil
}

func readMigrations(ctx context.Context, q querier) ([]MigrationRef, error) {
	rows, err := q.Query(ctx, `SELECT version, name, checksum FROM deskdb.schema_migrations ORDER BY version`)
	if err != nil {
		return nil, fmt.Errorf("backup: read migrations (is the database migrated?): %w", err)
	}
	defer rows.Close()
	var out []MigrationRef
	for rows.Next() {
		var r MigrationRef
		if err := rows.Scan(&r.Version, &r.Name, &r.Checksum); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, errors.New("backup: the database has no applied migrations")
	}
	return out, nil
}

// instanceSchemas returns the base schemas of a whole-instance backup and
// refuses a database that holds schemas DeskDB did not create. Things
// outside DeskDB's schemas that a restore cannot recreate, such as
// extensions, are listed in the manifest notes.
func instanceSchemas(ctx context.Context, q querier, m *Manifest) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT schema_name FROM deskdb.bases ORDER BY schema_name`)
	if err != nil {
		return nil, fmt.Errorf("backup: list bases: %w", err)
	}
	var schemas []string
	known := map[string]bool{"deskdb": true, "public": true}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			rows.Close()
			return nil, err
		}
		schemas = append(schemas, s)
		known[s] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	all, err := q.Query(ctx, `
		SELECT nspname FROM pg_namespace
		WHERE nspname NOT LIKE 'pg\_%' AND nspname <> 'information_schema' ORDER BY nspname`)
	if err != nil {
		return nil, fmt.Errorf("backup: list schemas: %w", err)
	}
	present := map[string]bool{}
	var foreign []string
	for all.Next() {
		var s string
		if err := all.Scan(&s); err != nil {
			all.Close()
			return nil, err
		}
		present[s] = true
		if !known[s] {
			foreign = append(foreign, s)
		}
	}
	all.Close()
	if err := all.Err(); err != nil {
		return nil, err
	}
	if len(foreign) > 0 {
		return nil, unsupported("the database has schemas DeskDB did not create (%s); move them elsewhere or back them up separately", strings.Join(foreign, ", "))
	}
	for _, s := range schemas {
		if !present[s] {
			return nil, fmt.Errorf("backup: base schema %s is registered in deskdb.bases but missing from the database", s)
		}
	}
	var inPublic []string
	pub, err := q.Query(ctx, `
		SELECT c.relname FROM pg_class c WHERE c.relnamespace = 'public'::regnamespace
		AND c.relkind IN ('r', 'p', 'v', 'm', 'f', 'S')`)
	if err != nil {
		return nil, fmt.Errorf("backup: inspect public schema: %w", err)
	}
	for pub.Next() {
		var n string
		if err := pub.Scan(&n); err != nil {
			pub.Close()
			return nil, err
		}
		inPublic = append(inPublic, n)
	}
	pub.Close()
	if err := pub.Err(); err != nil {
		return nil, err
	}
	if len(inPublic) > 0 {
		return nil, unsupported("the public schema holds relations DeskDB did not create (%s)", strings.Join(inPublic, ", "))
	}

	var extensions []string
	ext, err := q.Query(ctx, `SELECT extname FROM pg_extension WHERE extname <> 'plpgsql' ORDER BY extname`)
	if err != nil {
		return nil, fmt.Errorf("backup: list extensions: %w", err)
	}
	for ext.Next() {
		var n string
		if err := ext.Scan(&n); err != nil {
			ext.Close()
			return nil, err
		}
		extensions = append(extensions, n)
	}
	ext.Close()
	if err := ext.Err(); err != nil {
		return nil, err
	}
	if len(extensions) > 0 {
		m.Notes = append(m.Notes, "extensions installed in the source database are not part of the archive and must be installed in the target before restoring: "+strings.Join(extensions, ", "))
	}
	var eventTriggers int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM pg_event_trigger`).Scan(&eventTriggers); err != nil {
		return nil, fmt.Errorf("backup: list event triggers: %w", err)
	}
	if eventTriggers > 0 {
		m.Notes = append(m.Notes, fmt.Sprintf("%d event trigger(s) in the source database are not part of the archive", eventTriggers))
	}
	return schemas, nil
}

// attachmentRefs lists the stored files that the rows of one base (or of every
// base) refer to: attachment fields and comment attachments.
func attachmentRefs(ctx context.Context, q querier, base *uuid.UUID) ([]attachmentRef, error) {
	type column struct {
		schema, table, column string
		workspace             uuid.UUID
	}
	filter, args := "", []any{}
	if base != nil {
		filter, args = " AND b.id = $1", append(args, *base)
	}
	rows, err := q.Query(ctx, `
		SELECT b.schema_name, t.physical_name, f.physical_name, b.workspace_id
		FROM deskdb.fields f
		JOIN deskdb.tables t ON t.id = f.table_id
		JOIN deskdb.bases b ON b.id = t.base_id
		WHERE f.type = 'attachment'`+filter+`
		  AND EXISTS (SELECT 1 FROM pg_attribute a
		              WHERE a.attrelid = to_regclass(quote_ident(b.schema_name) || '.' || quote_ident(t.physical_name))
		                AND a.attname = f.physical_name AND NOT a.attisdropped)`, args...)
	if err != nil {
		return nil, fmt.Errorf("backup: list attachment fields: %w", err)
	}
	var columns []column
	for rows.Next() {
		var c column
		if err := rows.Scan(&c.schema, &c.table, &c.column, &c.workspace); err != nil {
			rows.Close()
			return nil, err
		}
		columns = append(columns, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	seen := map[attachmentRef]bool{}
	var out []attachmentRef
	collect := func(sql string, workspace uuid.UUID, args ...any) error {
		r, err := q.Query(ctx, sql, args...)
		if err != nil {
			return fmt.Errorf("backup: read attachment references: %w", err)
		}
		defer r.Close()
		for r.Next() {
			var id uuid.UUID
			var thumb bool
			if err := r.Scan(&id, &thumb); err != nil {
				return err
			}
			ref := attachmentRef{workspace: workspace, file: id, thumbnail: thumb}
			if !seen[ref] {
				seen[ref] = true
				out = append(out, ref)
			}
		}
		return r.Err()
	}
	for _, c := range columns {
		col := quoteIdent(c.column)
		sql := `SELECT (e->>'id')::uuid, COALESCE((e->>'hasThumbnail')::boolean, false)
			FROM ` + quoteIdent(c.schema, c.table) + `, jsonb_array_elements(CASE WHEN jsonb_typeof(` + col + `) = 'array' THEN ` + col + ` ELSE '[]'::jsonb END) e`
		if err := collect(sql, c.workspace); err != nil {
			return nil, err
		}
	}
	commentSQL := `
		SELECT (e->>'id')::uuid, COALESCE((e->>'hasThumbnail')::boolean, false), b.workspace_id
		FROM deskdb.record_comments c
		JOIN deskdb.tables t ON t.id = c.table_id JOIN deskdb.bases b ON b.id = t.base_id,
		     jsonb_array_elements(CASE WHEN jsonb_typeof(c.attachments) = 'array' THEN c.attachments ELSE '[]'::jsonb END) e
		WHERE true` + filter
	r, err := q.Query(ctx, commentSQL, args...)
	if err != nil {
		return nil, fmt.Errorf("backup: read comment attachments: %w", err)
	}
	for r.Next() {
		var ref attachmentRef
		if err := r.Scan(&ref.file, &ref.thumbnail, &ref.workspace); err != nil {
			r.Close()
			return nil, err
		}
		if !seen[ref] {
			seen[ref] = true
			out = append(out, ref)
		}
	}
	r.Close()
	if err := r.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// writeFiles puts the named local attachment files into the archive and
// returns the keys that were not found on disk.
func (e *Engine) writeFiles(aw *archiveWriter, keys []string) (missing []string, err error) {
	root, err := os.OpenRoot(e.attachmentsRoot())
	if errors.Is(err, os.ErrNotExist) {
		return keys, nil
	}
	if err != nil {
		return nil, fmt.Errorf("backup: open attachment directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	for _, key := range keys {
		ok, err := writeFile(aw, root, key)
		if err != nil {
			return nil, err
		}
		if !ok {
			missing = append(missing, key)
		}
	}
	return missing, nil
}

// writeAllFiles puts every file of the local attachment directory into the
// archive. Files that no row refers to any more (a deleted record that is
// still in the trash, for example) are included on purpose.
func (e *Engine) writeAllFiles(aw *archiveWriter) ([]string, error) {
	root, err := os.OpenRoot(e.attachmentsRoot())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("backup: open attachment directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	var keys []string
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return nil
		case d.Type().IsRegular():
			keys = append(keys, p)
			return nil
		default:
			return fmt.Errorf("backup: %s in the attachment directory is not a regular file", p)
		}
	})
	if err != nil {
		return nil, fmt.Errorf("backup: list attachment files: %w", err)
	}
	var missing []string
	for _, key := range keys {
		ok, err := writeFile(aw, root, key)
		if err != nil {
			return nil, err
		}
		if !ok {
			missing = append(missing, key)
		}
	}
	return missing, nil
}

func writeFile(aw *archiveWriter, root *os.Root, key string) (bool, error) {
	if !fs.ValidPath(key) || path.Clean(key) != key {
		return false, fmt.Errorf("backup: unsafe attachment key %q", key)
	}
	f, err := root.Open(filepath.FromSlash(key))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("backup: open attachment %s: %w", key, err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return false, fmt.Errorf("backup: stat attachment %s: %w", key, err)
	}
	if err := aw.streamEntry(filesDir+key, info.Size(), f); err != nil {
		return false, err
	}
	return true, nil
}
