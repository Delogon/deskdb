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
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/attachments"
	"github.com/Delogon/deskdb/internal/auditchain"
	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Engine writes and restores archives against one database.
type Engine struct {
	// Pool is the database to back up, or the target of a restore.
	Pool *pgxpool.Pool
	// DataDir is DESKDB_DATA_DIR. Local attachment files live in its
	// attachments directory.
	DataDir string
	// Attachments says where attachment files live: Backend is "local" (also
	// the empty value) or "s3". With s3 the archive carries the object keys
	// but not the objects.
	Attachments kernel.AttachmentConfig
	// Version is the DeskDB version recorded in a manifest.
	Version string
	Log     *slog.Logger
	// LockTimeout bounds how long a backup waits for the locks on the tables
	// it dumps, for example behind a schema change; the backup then fails
	// instead of queueing. Zero means DefaultLockTimeout.
	LockTimeout time.Duration
	// Tools runs pg_dump and pg_restore (DESKDB_PG_DUMP, DESKDB_PG_RESTORE).
	Tools *pgtools.Tools
	// Signer signs instance archives (M5-S15); nil writes them unsigned. A
	// base archive is never signed: it is a snapshot the instance itself
	// restores.
	Signer crypt.ArchiveSigner

	// M7-D06: vector side tables. VectorAvailable says whether the target can
	// hold them (nil: pgvector is created in deskdb_ext). When it cannot, a
	// restore leaves the side tables out (RestoreResult.SideTablesSkipped) and
	// calls OnSideTablesSkipped, inside the restore's transaction, so that the
	// embedding fields on them can be marked paused (schema is the base's).
	VectorAvailable     func(ctx context.Context) bool
	OnSideTablesSkipped func(ctx context.Context, tx pgx.Tx, schema string, tables []string) error
	// Apps gives an instance backup the app databases (PC05), and a restore the
	// databases to put them in. nil: they are left out.
	Apps Apps
	// OnReplace runs before a restore over a base drops the base's schema, in
	// the restore's transaction (PC03: the views of its read connections).
	OnReplace func(ctx context.Context, tx pgx.Tx, baseID uuid.UUID) error
}

// NewEngine returns an engine for the database of pool and the settings of
// cfg. Callers set the optional fields (Log, Signer, LockTimeout and the
// vector hooks) on the result.
func NewEngine(pool *pgxpool.Pool, cfg *kernel.Config, version string, tools *pgtools.Tools) *Engine {
	return &Engine{Pool: pool, DataDir: cfg.DataDir, Attachments: cfg.Attachments, Version: version, Tools: tools}
}

// DefaultLockTimeout is the lock wait of a backup when Engine.LockTimeout is
// not set.
const DefaultLockTimeout = 30 * time.Second

// ErrTableRewritten means a table was rewritten (by a column type change or a
// TRUNCATE) or dropped after the backup's snapshot was taken; the snapshot would
// see it empty, so the backup stops. Running it again succeeds.
var ErrTableRewritten = errors.New("backup: a table was rewritten or dropped while the backup started; run the backup again")

func (e *Engine) tools() (*pgtools.Tools, error) {
	if e.Tools == nil {
		return nil, errors.New("backup: pg_dump and pg_restore are not configured (Engine.Tools is nil)")
	}
	return e.Tools, nil
}

func (e *Engine) lockTimeout() time.Duration {
	if e.LockTimeout <= 0 {
		return DefaultLockTimeout
	}
	return e.LockTimeout
}

// relNodes are the tables being dumped with the storage file the snapshot
// sees.
type relNodes map[tableKey]relNode

type tableKey struct{ schema, table string }

type relNode struct {
	oid  uint32
	node uint32 // 0 for a partitioned table, which has no storage of its own
	// parent: a partitioned table. Its rows are those of its partitions,
	// which pg_dump copies one by one and the counts list (M7-D03).
	parent bool
}

// lockTables takes ACCESS SHARE on every table of the dump (every table of
// the schemas, and the named tables of the deskdb schema), waiting at most
// LockTimeout, and fails when one of them was rewritten after the snapshot.
func (e *Engine) lockTables(ctx context.Context, tx pgx.Tx, schemas, deskdb []string) (relNodes, error) {
	// M7-D03: partitioned tables are locked too (the lock reaches their
	// partitions), and their partitions are listed so that a rewrite of one
	// is noticed; a partition of a named deskdb table belongs to it.
	rows, err := tx.Query(ctx, `
		SELECT n.nspname, c.relname, c.oid, c.relfilenode, c.relkind = 'p'
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r', 'p') AND (n.nspname = ANY($1) OR (n.nspname = 'deskdb' AND
		      (CASE WHEN c.relispartition THEN (SELECT r.relname FROM pg_class r WHERE r.oid = pg_partition_root(c.oid))
		            ELSE c.relname END) = ANY($2)))
		ORDER BY n.nspname, c.relname`, schemas, deskdb)
	if err != nil {
		return nil, fmt.Errorf("backup: list tables to lock: %w", err)
	}
	nodes := relNodes{}
	var names []string
	for rows.Next() {
		var k tableKey
		var n relNode
		if err := rows.Scan(&k.schema, &k.table, &n.oid, &n.node, &n.parent); err != nil {
			rows.Close()
			return nil, err
		}
		nodes[k] = n
		names = append(names, sqlbuilder.Ident(k.schema, k.table))
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nodes, nil
	}
	timeout := e.lockTimeout()
	if err := db.SetLocalTimeouts(ctx, tx, db.KeepTimeout, timeout); err != nil {
		return nil, fmt.Errorf("backup: set lock timeout: %w", err)
	}
	// Schema changes of the bases wait before they ask for a table lock, so
	// that pg_dump's locks do not queue behind them (db.ShareBaseSchemas).
	baseRows, err := tx.Query(ctx, `SELECT id FROM deskdb.bases WHERE schema_name = ANY($1)`, schemas)
	if err != nil {
		return nil, fmt.Errorf("backup: list bases to lock: %w", err)
	}
	bases, err := pgx.CollectRows(baseRows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("backup: list bases to lock: %w", err)
	}
	if err := db.ShareBaseSchemas(ctx, tx, bases); err != nil {
		if db.IsLockTimeout(err) {
			return nil, fmt.Errorf("backup: a schema change holds a base the backup needs; it waited %s, try again later: %w", timeout, err)
		}
		return nil, fmt.Errorf("backup: lock the schemas of the bases: %w", err)
	}
	if _, err := tx.Exec(ctx, "LOCK TABLE "+strings.Join(names, ", ")+" IN ACCESS SHARE MODE"); err != nil {
		if db.IsLockTimeout(err) {
			return nil, fmt.Errorf("backup: a schema change holds a table the backup needs; it waited %s, try again later: %w", timeout, err)
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "42P01" {
			return nil, fmt.Errorf("%w (%s)", ErrTableRewritten, pgErr.Message)
		}
		return nil, fmt.Errorf("backup: lock the tables: %w", err)
	}
	if err := nodes.checkAll(ctx, tx); err != nil {
		return nil, err
	}
	return nodes, nil
}

// check fails when the table's storage is no longer the one the snapshot
// sees: it was rewritten after the snapshot was taken.
func (n relNodes) check(ctx context.Context, tx pgx.Tx, schema, table string) error {
	r, ok := n[tableKey{schema, table}]
	if !ok {
		return nil
	}
	var changed bool
	if err := tx.QueryRow(ctx, `SELECT pg_relation_filenode($1::oid) IS DISTINCT FROM NULLIF($2::oid, 0::oid)`, r.oid, r.node).Scan(&changed); err != nil {
		return fmt.Errorf("backup: check %s.%s: %w", schema, table, err)
	}
	if changed {
		return fmt.Errorf("%w (%s.%s)", ErrTableRewritten, schema, table)
	}
	return nil
}

func (n relNodes) checkAll(ctx context.Context, tx pgx.Tx) error {
	for _, k := range n.sorted() {
		if err := n.check(ctx, tx, k.schema, k.table); err != nil {
			return err
		}
	}
	return nil
}

func (n relNodes) sorted() []tableKey {
	keys := make([]tableKey, 0, len(n))
	for k := range n {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].schema != keys[j].schema {
			return keys[i].schema < keys[j].schema
		}
		return keys[i].table < keys[j].table
	})
	return keys
}

// countRows counts, in the snapshot, the rows of the tables of the dump that
// the engine does not copy itself. A base restore checks what it loads
// against these counts; for an instance they are what the plan reports.
func countRows(ctx context.Context, tx pgx.Tx, nodes relNodes, skip func(tableKey) bool) ([]TableRows, error) {
	var out []TableRows
	for _, k := range nodes.sorted() {
		if skip(k) || nodes[k].parent {
			continue
		}
		t := TableRows{Schema: k.schema, Table: k.table}
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+sqlbuilder.Ident(k.schema, k.table)).Scan(&t.Rows); err != nil {
			return nil, fmt.Errorf("backup: count rows of %s.%s: %w", k.schema, k.table, err)
		}
		out = append(out, t)
	}
	return out, nil
}

func tableNames(ts []TableInfo) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = t.Name
	}
	return out
}

func (e *Engine) log() *slog.Logger {
	if e.Log != nil {
		return e.Log
	}
	return slog.Default()
}

func (e *Engine) localFiles() attachments.LocalStore { return attachments.NewLocalStore(e.DataDir) }

// s3Files says whether attachments live in S3, not in the data directory.
func (e *Engine) s3Files() bool { return e.Attachments.Backend == "s3" }

// Result is what a finished backup reports.
type Result struct {
	Manifest Manifest
	Trailer  Trailer
}

// Backup streams an archive of scope to w. It reads the database in one
// REPEATABLE READ, read-only transaction whose snapshot it hands to pg_dump,
// so concurrent writes never tear the archive, and it holds at most a few
// megabytes of the dump in memory.
func (e *Engine) Backup(ctx context.Context, w io.Writer, scope Scope) (*Result, error) {
	tools, err := e.tools()
	if err != nil {
		return nil, err
	}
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

	// The snapshot is taken by the first statement and exported for pg_dump,
	// which reads the database in it while this transaction stays open.
	var snapshot string
	if err := tx.QueryRow(ctx, "SELECT pg_export_snapshot()").Scan(&snapshot); err != nil {
		return nil, fmt.Errorf("backup: take snapshot: %w", err)
	}
	var exporter int32
	if scope.ReadPoint != nil {
		if err := tx.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&exporter); err != nil {
			return nil, fmt.Errorf("backup: read backend: %w", err)
		}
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
	layout, err := db.StoredLayout(ctx, tx)
	if err != nil {
		return nil, fmt.Errorf("backup: %w", err)
	}
	m.LayoutVersion = max(layout, 1)
	// M5-S13: the head of the audit chain goes into every manifest.
	if head, ok, err := auditchain.ReadHead(ctx, tx); err != nil {
		return nil, fmt.Errorf("backup: %w", err)
	} else if ok {
		m.AuditAnchor = &AuditAnchor{HeadSeq: head.Seq, HeadHash: auditchain.Hex(head.Hash), Rows: head.Rows, Pending: head.Pending, At: m.CreatedAt}
	}

	// Which base schemas are in scope, and which deskdb rows the engine
	// copies itself: an instance dump holds the whole deskdb schema, a base
	// archive the base's rows of it (pg_dump cannot filter rows).
	var schemas []string
	var tables []TableInfo
	if scope.Base != nil {
		var schema string
		err := tx.QueryRow(ctx, `SELECT schema_name FROM deskdb.bases WHERE id = $1`, *scope.Base).Scan(&schema)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("backup: base %s does not exist", *scope.Base)
		}
		if err != nil {
			return nil, fmt.Errorf("backup: read base: %w", err)
		}
		m.Scope = ScopeInfo{Kind: "base", BaseID: *scope.Base, SchemaName: schema}
		schemas = []string{schema}
		all, err := deskdbTables(ctx, tx)
		if err != nil {
			return nil, err
		}
		for _, t := range all {
			_, scoped := baseFilters[t.Name]
			if !scoped && !instanceOnly[t.Name] {
				return nil, unsupported("deskdb.%s is not classified for base-scoped backups; add it to baseFilters or instanceOnly in internal/backup/scope.go", t.Name)
			}
			if scoped {
				tables = append(tables, t)
			}
		}
	} else {
		if schemas, err = instanceSchemas(ctx, tx, &m); err != nil {
			return nil, err
		}
		if e.Apps != nil {
			if m.AppDatabases, err = e.Apps.AppDatabases(ctx); err != nil {
				return nil, fmt.Errorf("backup: list the app databases: %w", err)
			}
		}
	}
	m.Schemas = schemas
	m.Tables = tables

	// Rewrites (ALTER COLUMN TYPE, TRUNCATE) are not MVCC-safe: once one
	// commits, this snapshot sees the table empty. Like pg_dump, lock every
	// table that is dumped right away, so none can be rewritten until the
	// dump ends, and check that none was rewritten between the snapshot and
	// the lock. pg_dump's own locks come later and are compatible.
	lockSchemas := schemas
	if scope.Base == nil {
		lockSchemas = append([]string{"deskdb"}, schemas...)
	}
	nodes, err := e.lockTables(ctx, tx, lockSchemas, tableNames(tables))
	if err != nil {
		return nil, err
	}
	trailer := Trailer{}
	if trailer.Tables, err = countRows(ctx, tx, nodes, func(k tableKey) bool {
		return scope.Base != nil && k.schema == "deskdb"
	}); err != nil {
		return nil, err
	}

	// Attachments: decide what goes into the archive while the snapshot is
	// still open. For the instance too: the files are walked after the
	// snapshot ends, so a file a row of the snapshot refers to may be gone
	// by then (purged from the trash meanwhile). It is reported as missing.
	m.AttachmentBackend = "local"
	if e.s3Files() {
		m.AttachmentBackend = "s3"
	}
	keys, err := attachmentKeys(ctx, tx, scope.Base)
	if err != nil {
		return nil, err
	}

	aw := newArchiveWriter(w, m.CreatedAt)
	if err := aw.jsonEntry(manifestName, m); err != nil {
		return nil, err
	}

	// The database: pg_dump in the snapshot of this transaction.
	dw := &chunkWriter{a: aw, prefix: dumpDir, dump: true}
	opts := pgtools.DumpOptions{Snapshot: snapshot, LockTimeoutMillis: int(e.lockTimeout().Milliseconds())}
	if scope.Base != nil {
		opts.Schemas = schemas
	}
	dumpCtx, dumpDone := context.WithCancel(ctx)
	if scope.ReadPoint != nil {
		opts.AppName = "deskdb-backup-" + uuid.NewString()
		go e.awaitDumpLocks(dumpCtx, exporter, opts.AppName, schemas, scope.ReadPoint)
	}
	err = tools.Dump(ctx, dw, opts)
	dumpDone()
	if err != nil {
		if dw.err != nil {
			return nil, dw.err
		}
		return nil, fmt.Errorf("backup: pg_dump: %w", err)
	}
	if err := dw.flush(); err != nil {
		return nil, err
	}
	if dw.chunks == 0 {
		return nil, errors.New("backup: pg_dump wrote nothing")
	}
	// Belt and braces: the locks keep every table as the snapshot sees it.
	if err := nodes.checkAll(ctx, tx); err != nil {
		return nil, err
	}

	// A base archive's rows of the deskdb schema, copied with the base's
	// filter.
	if scope.Base != nil {
		pgConn := tx.Conn().PgConn()
		for _, t := range tables {
			cw := &chunkWriter{a: aw, prefix: dataPrefix("deskdb", t.Name)}
			if _, err := pgConn.CopyTo(ctx, cw, "COPY ("+baseSelect(t.Name, t.Columns, *scope.Base)+") TO STDOUT"); err != nil {
				if cw.err != nil {
					return nil, cw.err
				}
				return nil, fmt.Errorf("backup: copy deskdb.%s: %w", t.Name, err)
			}
			if err := cw.flush(); err != nil {
				return nil, err
			}
			if err := nodes.check(ctx, tx, "deskdb", t.Name); err != nil {
				return nil, err
			}
			trailer.Tables = append(trailer.Tables, TableRows{Schema: "deskdb", Table: t.Name, Rows: cw.rows})
		}
		seqs, err := ownedSequences(ctx, tx, "deskdb", tableNames(tables))
		if err != nil {
			return nil, err
		}
		trailer.Sequences = append(trailer.Sequences, seqs...)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("backup: end snapshot: %w", err)
	}

	// Each app database has a snapshot of its own, after the one above is over.
	if trailer.AppDatabases, err = e.dumpApps(ctx, aw, tools, m.AppDatabases); err != nil {
		return nil, err
	}

	switch {
	case e.s3Files():
		if keys == nil {
			keys = []string{}
		}
		if err := aw.jsonEntry(s3KeysName, S3Keys{Bucket: e.Attachments.S3Bucket, Endpoint: e.Attachments.S3Endpoint, Region: e.Attachments.S3Region, Keys: keys}); err != nil {
			return nil, err
		}
	case scope.Base != nil:
		if trailer.MissingFiles, err = e.writeFiles(aw, keys); err != nil {
			return nil, err
		}
	default:
		if trailer.MissingFiles, err = e.writeAllFiles(aw, keys); err != nil {
			return nil, err
		}
	}
	for _, name := range trailer.MissingFiles {
		e.log().Warn("backup: attachment file referenced but not found", "key", name)
	}

	trailer.Entries = aw.entries
	if scope.Base == nil {
		if err := e.signTrailer(ctx, &trailer); err != nil {
			return nil, err
		}
	}
	if err := aw.jsonEntry(trailerName, trailer); err != nil {
		return nil, err
	}
	if err := aw.close(); err != nil {
		return nil, fmt.Errorf("backup: finish archive: %w", err)
	}
	return &Result{Manifest: m, Trailer: trailer}, nil
}

func readMigrations(ctx context.Context, q db.Querier) ([]MigrationRef, error) {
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
func instanceSchemas(ctx context.Context, q db.Querier, m *Manifest) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT schema_name FROM deskdb.bases ORDER BY schema_name`)
	if err != nil {
		return nil, fmt.Errorf("backup: list bases: %w", err)
	}
	var schemas []string
	// M7-D06: deskdb_ext holds pgvector, which DeskDB creates there. The dump
	// lists both, but a restore never runs those entries: it creates pgvector
	// itself where it may, or leaves the side tables out (vector.go).
	known := map[string]bool{"deskdb": true, "public": true, "deskdb_ext": true}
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
		if !known[s] && !derivedSchema(s) { // M6-A15: SQL views are rebuilt, not backed up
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
	// pgvector is not listed: a restore handles it (vector.go).
	ext, err := q.Query(ctx, `SELECT extname FROM pg_extension WHERE extname NOT IN ('plpgsql', 'vector') ORDER BY extname`)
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
		m.Notes = append(m.Notes, "the dump creates the extensions of the source database, which the target server must offer: "+strings.Join(extensions, ", "))
	}
	var eventTriggers int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM pg_event_trigger`).Scan(&eventTriggers); err != nil {
		return nil, fmt.Errorf("backup: list event triggers: %w", err)
	}
	if eventTriggers > 0 {
		m.Notes = append(m.Notes, fmt.Sprintf("the dump holds %d event trigger(s) of the source database; restoring them needs a superuser", eventTriggers))
	}
	return schemas, nil
}

// awaitDumpLocks calls readPoint once pg_dump, run as appName, holds a lock
// on every table of schemas that the exporting transaction locked. Until
// then a write that alters one of them would queue in front of pg_dump's
// lock and wait for the exporting transaction, which waits for pg_dump.
// It gives up quietly when ctx ends: the dump finished or failed.
func (e *Engine) awaitDumpLocks(ctx context.Context, exporter int32, appName string, schemas []string, readPoint func()) {
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		var locked bool
		err := e.Pool.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE application_name = $2)
			   AND NOT EXISTS (
				SELECT 1 FROM pg_locks mine
				JOIN pg_class c ON c.oid = mine.relation
				JOIN pg_namespace n ON n.oid = c.relnamespace
				WHERE mine.pid = $1 AND mine.locktype = 'relation' AND mine.granted
				  AND c.relkind IN ('r', 'p') AND n.nspname = ANY($3)
				  AND NOT EXISTS (
					SELECT 1 FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
					WHERE l.relation = mine.relation AND l.granted AND a.application_name = $2))`,
			exporter, appName, schemas).Scan(&locked)
		if ctx.Err() != nil {
			return
		}
		if err != nil || locked {
			// Without an answer, let the write go rather than hold it.
			readPoint()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// attachmentKeys lists, sorted, the storage keys of the files that the rows
// of one base (or of every base) refer to: attachment fields and comment
// attachments, with the thumbnails the references say exist.
func attachmentKeys(ctx context.Context, q db.Querier, base *uuid.UUID) ([]string, error) {
	refs, args, err := attachments.RefsSQL(ctx, q, attachments.RefFilter{Base: base})
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `SELECT DISTINCT workspace_id, file_id, thumb FROM (`+refs+`) r`, args...)
	if err != nil {
		return nil, fmt.Errorf("backup: read attachment references: %w", err)
	}
	defer rows.Close()
	seen := map[string]bool{}
	var keys []string
	for rows.Next() {
		var workspace, file uuid.UUID
		var thumb bool
		if err := rows.Scan(&workspace, &file, &thumb); err != nil {
			return nil, err
		}
		add := func(thumbnail bool) {
			if key := attachments.Key(workspace, file, thumbnail); !seen[key] {
				seen[key] = true
				keys = append(keys, key)
			}
		}
		add(false)
		if thumb {
			add(true)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Strings(keys)
	return keys, nil
}

// writeFiles puts the named local attachment files into the archive and
// returns the keys that were not found on disk.
func (e *Engine) writeFiles(aw *archiveWriter, keys []string) (missing []string, err error) {
	root, err := e.localFiles().OpenRoot()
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
// still in the trash, for example) are included on purpose. referenced are
// the keys the snapshot's rows refer to; those not found are returned as
// missing, like files that vanished between the listing and the read.
func (e *Engine) writeAllFiles(aw *archiveWriter, referenced []string) ([]string, error) {
	root, err := e.localFiles().OpenRoot()
	if errors.Is(err, os.ErrNotExist) {
		sort.Strings(referenced)
		return referenced, nil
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
			if !strings.HasPrefix(d.Name(), attachments.UploadTempPrefix) {
				keys = append(keys, p)
			}
			return nil
		default:
			return fmt.Errorf("backup: %s in the attachment directory is not a regular file", p)
		}
	})
	if err != nil {
		return nil, fmt.Errorf("backup: list attachment files: %w", err)
	}
	var missing []string
	written := map[string]bool{}
	for _, key := range keys {
		ok, err := writeFile(aw, root, key)
		if err != nil {
			return nil, err
		}
		if !ok {
			missing = append(missing, key)
		}
		written[key] = ok
	}
	for _, key := range referenced {
		if _, listed := written[key]; !listed {
			missing = append(missing, key)
			written[key] = false
		}
	}
	sort.Strings(missing)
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
