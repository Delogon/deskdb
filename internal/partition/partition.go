// Package partition is DeskDB's partitioning engine: range partitions by
// time on a timestamptz column, or on a uuid column that holds UUIDv7 values.
// It deals once with what PostgreSQL leaves to the application: partitions
// are created ahead of the data (Ensure, the daily premake) and never on the
// fly by a DEFAULT partition, old ones are dropped whole (DropBefore),
// parents are analysed (autovacuum does not), row estimates sum the
// partitions, and an index on a parent is built partition by partition.
//
// Rules (docs/OPERATIONS.md, "Partitions"):
//
//   - Partitions are named <parent>_p<yyyymmdd> after their start in UTC.
//     A parent's name has at most 53 characters, so the suffix fits.
//   - Ranges are explicit (FROM … TO …). Old years as year partitions and
//     recent months as month partitions live under one parent; the width is
//     only the default for new ones. Ensure fills a gap with partitions of
//     that width, clipped to existing neighbours.
//   - A parent has at most storage.max_partitions partitions (500).
//   - Partitions are never tables in DeskDB's metadata. Code that lists the
//     relations of a schema from the catalogue skips relispartition ones.
//
// Two kinds of parent: those in a base schema (owned by deskdb_bases, which
// the server role acts as), and the record history in the deskdb schema,
// which the server role does not own; its partitions come from the
// definer functions of migration 0082. Spec.Schema "deskdb" selects that
// backend, and only deskdb.record_history is allowed there.
package partition

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/settings"
)

// KeyKind is the type of a partition key.
type KeyKind int

const (
	// KeyTimestamp is a timestamptz column.
	KeyTimestamp KeyKind = iota
	// KeyUUIDv7 is a uuid column holding UUIDv7 values; bounds are Floor of
	// the bounding moments.
	KeyUUIDv7
)

// sqlName is the key kind as the SQL functions of migration 0082 name it.
func (k KeyKind) sqlName() (string, error) {
	switch k {
	case KeyTimestamp:
		return "timestamptz", nil
	case KeyUUIDv7:
		return "uuidv7", nil
	}
	return "", fmt.Errorf("partition: unknown key kind %d", k)
}

// Partition widths.
const (
	WidthDay   = "day"
	WidthWeek  = "week"
	WidthMonth = "month"
	WidthYear  = "year"
)

// Spec describes a partitioned table.
type Spec struct {
	Schema, Table string
	// Key is the partition key column.
	Key  string
	Kind KeyKind
	// Width is the width of new partitions: day, week, month or year.
	// Empty means month. The record history takes history.partition_width.
	Width string
	// Premake is how many partitions of Width the daily job keeps ready
	// ahead of now. 0 means 3.
	Premake int
	// MaxPartitions caps the partitions; 0 means storage.max_partitions.
	// The record history always takes the setting.
	MaxPartitions int
}

// Partition is one partition of a parent.
type Partition struct {
	Name string
	// From and To bound the partition, From inclusive. An open end is the
	// zero time (MINVALUE) or MaxTime (MAXVALUE).
	From, To time.Time
	// Rows is PostgreSQL's estimate, Bytes the size with indexes and TOAST.
	Rows, Bytes int64
}

// MaxTime stands for an open upper bound.
var MaxTime = time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)

// History is the record history's spec.
var History = Spec{Schema: "deskdb", Table: "record_history", Key: "created_at", Kind: KeyTimestamp, Width: WidthMonth, Premake: 3}

// ErrTooManyPartitions: Ensure would go beyond the partition cap
// (storage.max_partitions). The error's text names the setting and the width.
var ErrTooManyPartitions = errors.New("partition: too many partitions")

// maxNameLen is the longest parent name: 63 bytes minus "_pYYYYMMDD".
const maxNameLen = 53

// lockTimeout bounds how long Ensure and DropBefore wait for the parent.
const lockTimeout = 30 * time.Second

// Engine creates, lists and drops partitions.
type Engine struct {
	pool     *pgxpool.Pool
	settings *settings.Store

	heavy *jobs.Runner // UseHeavy

	specsMu sync.Mutex
	specs   []SpecSource
}

// New returns an engine on pool. Without settings, the cap is the default.
func New(pool *pgxpool.Pool, s *settings.Store) *Engine {
	return &Engine{pool: pool, settings: s}
}

func (s Spec) isHistory() bool { return s.Schema == "deskdb" }

func (s Spec) width() string {
	if s.Width == "" {
		return WidthMonth
	}
	return s.Width
}

func (s Spec) premake() int {
	if s.Premake <= 0 {
		return 3
	}
	return s.Premake
}

// validate checks a spec before any SQL is built from it.
func (s Spec) validate() error {
	if s.Schema == "" || s.Table == "" || s.Key == "" {
		return errors.New("partition: a spec needs a schema, a table and a key")
	}
	if len(s.Table) > maxNameLen {
		return fmt.Errorf("partition: the table name %q is longer than %d characters, which leaves no room for the partition suffix", s.Table, maxNameLen)
	}
	switch s.width() {
	case WidthDay, WidthWeek, WidthMonth, WidthYear:
	default:
		return fmt.Errorf("partition: width %q is not one of day, week, month, year", s.Width)
	}
	if _, err := s.Kind.sqlName(); err != nil {
		return err
	}
	if s.isHistory() && (s.Table != History.Table || s.Key != History.Key || s.Kind != History.Kind) {
		return fmt.Errorf("partition: deskdb.%s is not a partitioned table of DeskDB's own; only deskdb.record_history is", s.Table)
	}
	return nil
}

func (s Spec) qualified() string { return sqlbuilder.Ident(s.Schema, s.Table) }

// CreateParent creates the partitioned table of s in tx, as deskdb_bases,
// with the columns and constraints of columnsDDL (the text between the
// parentheses of CREATE TABLE; a primary key or unique constraint must
// include the key). It creates no partition. Parents in the deskdb schema
// come from migrations and are refused.
func (e *Engine) CreateParent(ctx context.Context, tx pgx.Tx, s Spec, columnsDDL string) error {
	if err := s.validate(); err != nil {
		return err
	}
	if s.isHistory() {
		return errors.New("partition: the parents of the deskdb schema are made by migrations")
	}
	if strings.TrimSpace(columnsDDL) == "" {
		return errors.New("partition: a parent needs columns")
	}
	stmt := "CREATE TABLE " + s.qualified() + " (" + columnsDDL + ") PARTITION BY RANGE (" + sqlbuilder.Ident(s.Key) + ")"
	if err := db.ExecAsBases(ctx, tx, stmt); err != nil {
		return fmt.Errorf("partition: create %s: %w", s.qualified(), err)
	}
	return nil
}

// Ensure creates the partitions that are missing for [from, to). It is safe
// to call from concurrent writers: the callers of one parent take turns (an
// advisory lock), and a partition is attached under a lock that writers do
// not wait for. It refuses with ErrTooManyPartitions beyond the cap.
func (e *Engine) Ensure(ctx context.Context, s Spec, from, to time.Time) error {
	if err := s.validate(); err != nil {
		return err
	}
	if !to.After(from) {
		return nil
	}
	if from.Before(time.Unix(0, 0)) {
		return errors.New("partition: a range starts in 1970 or later")
	}
	return pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		if err := db.SetLocalTimeouts(ctx, tx, db.KeepTimeout, lockTimeout); err != nil {
			return err
		}
		if s.isHistory() {
			// The definer function takes at most ten years at a time.
			for lo := from; lo.Before(to); {
				hi := lo.AddDate(5, 0, 0)
				if hi.After(to) {
					hi = to
				}
				if _, err := tx.Exec(ctx, `SELECT deskdb.history_partition_ensure($1, $2)`, lo, hi); err != nil {
					return ensureError(s, err)
				}
				lo = hi
			}
			return nil
		}
		kind, _ := s.Kind.sqlName()
		if err := db.SetBasesRole(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT deskdb.partition_ensure($1::regclass, $2, $3, $4, $5, $6)`,
			s.qualified(), kind, s.width(), e.maxPartitions(ctx, s), from, to); err != nil {
			return ensureError(s, err)
		}
		return db.ResetRole(ctx, tx)
	})
}

// EnsureAt creates the partitions that contain one of moments, and only
// those: a batch with one old reading and a current one makes two
// partitions, not every one in between. It is safe to call from concurrent
// writers like Ensure and refuses with ErrTooManyPartitions beyond the cap.
// Not for the record history, whose range is always contiguous.
func (e *Engine) EnsureAt(ctx context.Context, s Spec, moments []time.Time) error {
	if err := s.validate(); err != nil {
		return err
	}
	if s.isHistory() {
		return errors.New("partition: EnsureAt is for the parents of base schemas")
	}
	if len(moments) == 0 {
		return nil
	}
	for _, m := range moments {
		if m.Before(time.Unix(0, 0)) {
			return errors.New("partition: a moment is in 1970 or later")
		}
	}
	return pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		if err := db.SetLocalTimeouts(ctx, tx, db.KeepTimeout, lockTimeout); err != nil {
			return err
		}
		kind, _ := s.Kind.sqlName()
		if err := db.SetBasesRole(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT deskdb.partition_ensure_at($1::regclass, $2, $3, $4, $5)`,
			s.qualified(), kind, s.width(), e.maxPartitions(ctx, s), moments); err != nil {
			return ensureError(s, err)
		}
		return db.ResetRole(ctx, tx)
	})
}

func ensureError(s Spec, err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "54000" {
		return fmt.Errorf("%w: %s", ErrTooManyPartitions, pgErr.Message)
	}
	return fmt.Errorf("partition: ensure partitions of %s: %w", s.qualified(), err)
}

// DropBefore drops the partitions that lie entirely before cutoff and
// returns them with their row counts, in a transaction of its own. Only a
// retention job calls it, after it has written its audit event; one that
// writes the event in the same transaction uses DropBeforeTx.
func (e *Engine) DropBefore(ctx context.Context, s Spec, cutoff time.Time) ([]Partition, error) {
	var out []Partition
	err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		err := db.SetLocalTimeouts(ctx, tx, db.KeepTimeout, lockTimeout)
		if err != nil {
			return err
		}
		out, err = e.DropBeforeTx(ctx, tx, s, cutoff)
		return err
	})
	return out, err
}

// DropBeforeTx is DropBefore in the caller's transaction, under the caller's
// lock_timeout: the drop needs the whole parent for itself. A partition with an
// open start is never dropped.
func (e *Engine) DropBeforeTx(ctx context.Context, tx pgx.Tx, s Spec, cutoff time.Time) ([]Partition, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	var rows pgx.Rows
	var err error
	if s.isHistory() {
		rows, err = tx.Query(ctx, `SELECT name, from_ts, to_ts, rows FROM deskdb.history_partition_drop_before($1)`, cutoff)
	} else {
		kind, _ := s.Kind.sqlName()
		rows, err = tx.Query(ctx, `SELECT name, from_ts, to_ts, rows FROM deskdb.partition_drop_before($1::regclass, $2, $3)`,
			s.qualified(), kind, cutoff)
	}
	if err != nil {
		return nil, fmt.Errorf("partition: drop partitions of %s: %w", s.qualified(), err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Partition, error) {
		var p Partition
		var from, to pgtype.Timestamptz
		if err := r.Scan(&p.Name, &from, &to, &p.Rows); err != nil {
			return p, err
		}
		p.From, p.To = moment(from), moment(to)
		return p, nil
	})
	if err != nil {
		return nil, fmt.Errorf("partition: drop partitions of %s: %w", s.qualified(), err)
	}
	return out, nil
}

// List returns the partitions of s, oldest first, with PostgreSQL's row
// estimate and their size.
func (e *Engine) List(ctx context.Context, s Spec) ([]Partition, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	return list(ctx, e.pool, s)
}

func list(ctx context.Context, q db.Querier, s Spec) ([]Partition, error) {
	kind, _ := s.Kind.sqlName()
	rows, err := q.Query(ctx, `
		SELECT l.name, l.from_ts, l.to_ts, greatest(c.reltuples, 0)::bigint, pg_total_relation_size(c.oid)
		FROM deskdb.partition_list($1::regclass, $2) l
		JOIN pg_class c ON c.relname = l.name AND c.relnamespace = $3::regnamespace
		ORDER BY l.from_ts`, s.qualified(), kind, sqlbuilder.Ident(s.Schema))
	if err != nil {
		return nil, fmt.Errorf("partition: list partitions of %s: %w", s.qualified(), err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Partition, error) {
		var p Partition
		var from, to pgtype.Timestamptz
		if err := r.Scan(&p.Name, &from, &to, &p.Rows, &p.Bytes); err != nil {
			return p, err
		}
		p.From, p.To = moment(from), moment(to)
		return p, nil
	})
	if err != nil {
		return nil, fmt.Errorf("partition: list partitions of %s: %w", s.qualified(), err)
	}
	return out, nil
}

func moment(t pgtype.Timestamptz) time.Time {
	switch t.InfinityModifier {
	case pgtype.NegativeInfinity:
		return time.Time{}
	case pgtype.Infinity:
		return MaxTime
	}
	return t.Time.UTC()
}

// Analyze collects the statistics of the parent and its partitions.
// Autovacuum analyses partitions but never a parent, so the planner's view of
// the whole table is only as fresh as the last Analyze. It needs the owner of
// the parent: deskdb_bases for a base table, the database owner for the
// record history (the daily job runs in the maintenance process).
func (e *Engine) Analyze(ctx context.Context, s Spec) error {
	if err := s.validate(); err != nil {
		return err
	}
	if _, err := e.pool.Exec(ctx, "ANALYZE "+s.qualified()); err != nil {
		return fmt.Errorf("partition: analyze %s: %w", s.qualified(), err)
	}
	return nil
}

// RowEstimate is PostgreSQL's estimate of the rows of a table: the sum over
// the partitions of a partitioned table (the parent's own estimate is zero
// or stale), the table's own for any other.
func (e *Engine) RowEstimate(ctx context.Context, schema, table string) (int64, error) {
	return RowEstimate(ctx, e.pool, schema, table)
}

// RowEstimate is Engine.RowEstimate on any connection.
func RowEstimate(ctx context.Context, q db.Querier, schema, table string) (int64, error) {
	var n int64
	err := q.QueryRow(ctx, `
		WITH rel AS (SELECT to_regclass($1) AS oid)
		SELECT CASE
			WHEN c.relkind = 'p' THEN (
				SELECT coalesce(sum(greatest(p.reltuples, 0)), 0) FROM pg_partition_tree(rel.oid) t
				JOIN pg_class p ON p.oid = t.relid WHERE t.isleaf)
			ELSE greatest(c.reltuples, 0) END::bigint
		FROM rel JOIN pg_class c ON c.oid = rel.oid`, sqlbuilder.Ident(schema, table)).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, fmt.Errorf("partition: %s.%s does not exist", schema, table)
	}
	if err != nil {
		return 0, fmt.Errorf("partition: estimate rows of %s.%s: %w", schema, table, err)
	}
	return n, nil
}

// PartitionIndexName is the name of the index of one partition that belongs
// to the parent's index name: the index name cut to leave room, then the
// partition's suffix.
func PartitionIndexName(index, partition string) string {
	suffix := partition
	if i := strings.LastIndex(partition, "_p"); i >= 0 {
		suffix = partition[i:]
	}
	if len(index) > 63-len(suffix) {
		index = index[:63-len(suffix)]
	}
	return index + suffix
}

// CreateIndex builds the index name on the parent of s: definition is what
// follows "ON <table>" in CREATE INDEX, such as "(a, b)" or "USING brin (c)
// WHERE d IS NOT NULL", written by DeskDB's code and never by a person. The
// parent gets an index of its own only (ON ONLY), each partition one built
// CONCURRENTLY so writers go on, attached to the parent's index; when the last
// one is attached the parent's index is valid. It is resumable: an index of a
// partition that is already valid and attached is kept, one that a crash left
// invalid is built again. Partitions created later get the index when they
// are attached. Base parents only; the history's indexes come from migrations.
// Callers run it as heavy work (jobs.Runner.Heavy).
//
// attach runs the statement that attaches the index of a partition. It needs
// that index for itself, and every reader of the partition holds it, so the
// caller says how to wait. Nil runs it as it is.
func (e *Engine) CreateIndex(ctx context.Context, s Spec, name, definition string, attach func(stmt string) error) error {
	if err := s.validate(); err != nil {
		return err
	}
	if s.isHistory() {
		return errors.New("partition: the indexes of the deskdb schema are made by migrations")
	}
	if name == "" || len(name) > 63 || strings.TrimSpace(definition) == "" {
		return errors.New("partition: an index needs a name of at most 63 characters and a definition")
	}
	schema := sqlbuilder.Ident(s.Schema)
	parentIdx := sqlbuilder.Ident(s.Schema, name)
	if err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		return db.ExecAsBases(ctx, tx, "CREATE INDEX IF NOT EXISTS "+sqlbuilder.Ident(name)+" ON ONLY "+s.qualified()+" "+definition)
	}); err != nil {
		return fmt.Errorf("partition: create index %s: %w", name, err)
	}
	parts, err := e.List(ctx, s)
	if err != nil {
		return err
	}
	conn, err := e.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if attach == nil {
		attach = func(stmt string) error { _, err := conn.Exec(ctx, stmt); return err }
	}
	for _, p := range parts {
		if err := ctx.Err(); err != nil {
			return err
		}
		idx := PartitionIndexName(name, p.Name)
		var exists, valid, attached bool
		if err := conn.QueryRow(ctx, `
			SELECT true, i.indisvalid,
			       EXISTS (SELECT 1 FROM pg_inherits h WHERE h.inhrelid = c.oid AND h.inhparent = to_regclass($3))
			FROM pg_class c JOIN pg_index i ON i.indexrelid = c.oid
			WHERE c.relname = $1 AND c.relnamespace = $2::regnamespace`, idx, schema, parentIdx).
			Scan(&exists, &valid, &attached); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("partition: read index %s: %w", idx, err)
		}
		if exists && !valid {
			if _, err := conn.Exec(ctx, "DROP INDEX CONCURRENTLY IF EXISTS "+sqlbuilder.Ident(s.Schema, idx)); err != nil {
				return fmt.Errorf("partition: drop invalid index %s: %w", idx, err)
			}
			exists = false
		}
		if !exists {
			if err := asBasesSession(ctx, conn, "CREATE INDEX CONCURRENTLY IF NOT EXISTS "+sqlbuilder.Ident(idx)+
				" ON "+sqlbuilder.Ident(s.Schema, p.Name)+" "+definition); err != nil {
				return fmt.Errorf("partition: build index %s: %w", idx, err)
			}
		}
		if !attached {
			if err := attach("ALTER INDEX " + parentIdx + " ATTACH PARTITION " + sqlbuilder.Ident(s.Schema, idx)); err != nil {
				return fmt.Errorf("partition: attach index %s: %w", idx, err)
			}
		}
	}
	return nil
}

// asBasesSession runs one statement that cannot run in a transaction (CREATE
// INDEX CONCURRENTLY) as deskdb_bases, so that the index belongs to it, and
// resets the role afterwards. A connection whose role cannot be reset is
// closed rather than handed back to the pool.
func asBasesSession(ctx context.Context, conn *pgxpool.Conn, stmt string) error {
	if _, err := conn.Exec(ctx, `SELECT set_config('role',
		CASE WHEN to_regrole($1) IS NOT NULL AND pg_has_role(current_user, $1, 'MEMBER') THEN $1 ELSE current_user END, false)`, db.RoleBases); err != nil {
		return err
	}
	_, err := conn.Exec(ctx, stmt)
	if _, rerr := conn.Exec(context.WithoutCancel(ctx), "RESET ROLE"); rerr != nil {
		_ = conn.Conn().Close(context.WithoutCancel(ctx))
		if err == nil {
			err = rerr
		}
	}
	return err
}
