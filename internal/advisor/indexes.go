package advisor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// IndexSpec asks for one managed index (contracts section 6).
type IndexSpec struct {
	Table tables.Table // loaded with its fields
	// Kind is "btree", "fulltext" or "vector".
	Kind     string
	FieldIDs []uuid.UUID
	// Definition is the CREATE INDEX statement of a fulltext or vector index,
	// built by the caller; it may name no index and must be about Table and
	// nothing else. A btree index is built by the advisor from FieldIDs.
	Definition string
	Reason     string
	// Directions are "asc" or "desc" per field of a btree index; empty is
	// ascending. Empty values sort last in both, as the list does.
	Directions []string
	// WithID appends the record id, the tie-break of the list's keyset order.
	WithID bool
	// By is the person who asked; nil when DeskDB decided. A person may go
	// past the size cap.
	By *uuid.UUID
	// On is, for a vector index, the side table of Table that holds the
	// vectors (M7-D12: "<table>__emb_<n>", in the same schema). The index is
	// then on that table and named after it, so that a backup recognises it
	// as part of the side table.
	On string
}

// Index is a row of deskdb.managed_indexes.
type Index struct {
	ID             uuid.UUID   `json:"id"`
	BaseID         uuid.UUID   `json:"baseId"`
	TableID        uuid.UUID   `json:"tableId"`
	FieldIDs       []uuid.UUID `json:"fieldIds"`
	Kind           string      `json:"kind"`
	Name           string      `json:"name"`
	State          string      `json:"state"`
	Reason         string      `json:"reason"`
	CreatedBy      *uuid.UUID  `json:"createdBy,omitempty"`
	CreatedAt      time.Time   `json:"createdAt"`
	ReadyAt        *time.Time  `json:"readyAt,omitempty"`
	LastUsedAt     *time.Time  `json:"lastUsedAt,omitempty"`
	Bytes          int64       `json:"bytes"`
	EstimatedBytes int64       `json:"estimatedBytes"`
	Error          string      `json:"error,omitempty"`

	schema, definition string
}

const indexColumns = `id, base_id, table_id, field_ids, kind, index_name, state, reason, created_by, created_at,
	ready_at, last_used_at, bytes, estimated_bytes, coalesce(error, ''), schema_name, definition`

func scanIndex(row pgx.Row) (Index, error) {
	var x Index
	err := row.Scan(&x.ID, &x.BaseID, &x.TableID, &x.FieldIDs, &x.Kind, &x.Name, &x.State, &x.Reason, &x.CreatedBy, &x.CreatedAt,
		&x.ReadyAt, &x.LastUsedAt, &x.Bytes, &x.EstimatedBytes, &x.Error, &x.schema, &x.definition)
	return x, err
}

type buildArgs struct {
	IndexID uuid.UUID `json:"indexId"`
}

// indexName is di_ and 12 hex digits of a hash of what the index is: never a
// label.
func indexName(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return "di_" + hex.EncodeToString(sum[:6])
}

// plan is what a spec comes to: the index's name, the table it is on (quoted)
// and its body, the column list or "USING ..." that follows the table. The
// statements that build it are rendered from these parts.
type plan struct {
	name, table, body string
	fieldIDs          []uuid.UUID
	columns           []string // physical names, for the size estimate
}

// concurrentHead starts the statement of an index built next to the writes.
const concurrentHead = "CREATE INDEX CONCURRENTLY IF NOT EXISTS "

// definition is the statement that builds the index next to the writes, as
// deskdb.managed_indexes stores it (backups and layout checks read it).
func (p plan) definition() string { return concurrentHead + p.name + " ON " + p.table + " " + p.body }

// plain is the statement that builds it inside a transaction: on a table
// created there, also a partitioned parent.
func (p plan) plain() string {
	return "CREATE INDEX IF NOT EXISTS " + p.name + " ON " + p.table + " " + p.body
}

// bodyOn is the body of a stored index on table (quoted): what follows the
// table in its definition. It is false for a definition that is not about
// the table.
func (x Index) bodyOn(table string) (string, bool) {
	return strings.CutPrefix(x.definition, concurrentHead+x.Name+" ON "+table+" ")
}

func (s *Service) plan(spec IndexSpec) (plan, error) {
	t := spec.Table
	if t.ID == uuid.Nil || t.SchemaName == "" || t.PhysicalName == "" {
		return plan{}, kernel.Invalid("The index names no table.")
	}
	if len(spec.FieldIDs) == 0 || len(spec.FieldIDs) > 8 {
		return plan{}, kernel.Invalid("An index covers between 1 and 8 fields.")
	}
	var cols []string
	seen := map[uuid.UUID]bool{}
	for _, id := range spec.FieldIDs {
		f, ok := t.Field(id)
		if !ok {
			return plan{}, kernel.Invalid("The index names a field that the table does not have.")
		}
		if seen[id] {
			return plan{}, kernel.Invalid("The index names a field twice.")
		}
		seen[id] = true
		cols = append(cols, f.PhysicalName)
	}
	table := sqlbuilder.New().QualIdent(t.SchemaName, t.PhysicalName).Text()
	switch spec.Kind {
	case KindBTree:
		var list []string
		var sig []string
		for i, c := range cols {
			dir := "ASC"
			if i < len(spec.Directions) && strings.EqualFold(spec.Directions[i], "desc") {
				dir = "DESC"
			}
			list = append(list, sqlbuilder.New().Ident(c).Text()+" "+dir+" NULLS LAST")
			sig = append(sig, spec.FieldIDs[i].String()+dir)
		}
		if spec.WithID {
			list = append(list, `"id" ASC`)
			sig = append(sig, "id")
		}
		name := indexName(t.ID.String(), KindBTree, strings.Join(sig, ","))
		return plan{name: name, table: table, body: "(" + strings.Join(list, ", ") + ")", fieldIDs: spec.FieldIDs, columns: cols}, nil
	case KindVector:
		// M7-D12: a vector index is on a side table of t, named after it.
		if !sideTablePattern.MatchString(spec.On) || !strings.HasPrefix(spec.On, sideTablePrefix(t)) {
			return plan{}, kernel.Invalid("A vector index must name a side table of its table.")
		}
		side := t
		side.PhysicalName = spec.On
		rest, err := indexTail(spec.Definition, side)
		if err != nil {
			return plan{}, err
		}
		sum := sha256.Sum256([]byte(t.ID.String() + "\x00" + spec.On + "\x00" + rest))
		name := spec.On + "_" + hex.EncodeToString(sum[:4])
		if len(name) > 63 {
			return plan{}, kernel.Invalid("The name of the side table is too long for an index.")
		}
		return plan{name: name, table: sqlbuilder.New().QualIdent(t.SchemaName, spec.On).Text(), body: rest, fieldIDs: spec.FieldIDs}, nil
	case KindFullText:
		rest, err := indexTail(spec.Definition, t)
		if err != nil {
			return plan{}, err
		}
		name := indexName(t.ID.String(), spec.Kind, rest)
		return plan{name: name, table: table, body: rest, fieldIDs: spec.FieldIDs, columns: cols}, nil
	}
	return plan{}, kernel.Invalid("An index is btree, fulltext or vector.")
}

// sideTablePattern is the name of a vector side table (M7-D12).
var sideTablePattern = regexp.MustCompile(`^[a-z0-9_]+__emb_[0-9]+$`)

// sideTablePrefix is what the name of a side table of t starts with: the
// table's physical name, or for a long one its first 27 characters (the
// embeddings package shortens it so that index names stay within 63 bytes).
func sideTablePrefix(t tables.Table) string {
	if len(t.PhysicalName) > 36 {
		return t.PhysicalName[:27]
	}
	return t.PhysicalName + "__emb_"
}

var createIndexHead = regexp.MustCompile(`(?is)^\s*CREATE\s+INDEX\s+(?:CONCURRENTLY\s+)?(?:IF\s+NOT\s+EXISTS\s+)?(?:(?:"[^"]*"|[A-Za-z_][A-Za-z0-9_$]*)\s+)?ON\s+(?:ONLY\s+)?`)

// indexTail checks that def is one CREATE INDEX statement on the table t and
// returns what follows the table's name ("USING gin (...)").
func indexTail(def string, t tables.Table) (string, error) {
	bad := kernel.Invalid("The index definition must be one CREATE INDEX statement on the table of the index.")
	def = strings.TrimSpace(strings.TrimRight(strings.TrimSpace(def), ";"))
	if def == "" || strings.ContainsAny(def, ";") || strings.Contains(def, "--") || strings.Contains(def, "/*") {
		return "", bad
	}
	head := createIndexHead.FindString(def)
	if head == "" {
		return "", bad
	}
	rest := def[len(head):]
	quoted := sqlbuilder.New().QualIdent(t.SchemaName, t.PhysicalName).Text()
	plain := t.SchemaName + "." + t.PhysicalName
	switch {
	case strings.HasPrefix(rest, quoted):
		rest = rest[len(quoted):]
	case strings.HasPrefix(rest, plain):
		rest = rest[len(plain):]
	default:
		return "", bad
	}
	rest = strings.TrimSpace(rest)
	if len(rest) < 2 || (!strings.HasPrefix(strings.ToUpper(rest), "USING ") && rest[0] != '(') {
		return "", bad
	}
	return rest, nil
}

// Ensure makes sure that the index exists: it returns a ready index with the
// same definition as it is, and otherwise records the index and queues a heavy
// job that builds it with CREATE INDEX CONCURRENTLY. The caps apply: at most
// storage.max_indexes_per_table B-tree indexes per table, and, unless a person
// asks, never more index bytes than table bytes.
func (s *Service) Ensure(ctx context.Context, spec IndexSpec) (uuid.UUID, error) {
	p, err := s.plan(spec)
	if err != nil {
		return uuid.Nil, err
	}
	t := spec.Table
	est := s.estimateBytes(ctx, t, p.columns, spec.WithID)
	if spec.Kind == KindVector {
		// An HNSW graph is about as large as the vectors it holds (M7-D12).
		est = s.relationBytes(ctx, sqlbuilder.New().QualIdent(t.SchemaName, spec.On).Text())
	}
	var id uuid.UUID
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, t.ID.String()+p.name); err != nil {
			return err
		}
		existing, err := scanIndex(tx.QueryRow(ctx, `SELECT `+indexColumns+` FROM deskdb.managed_indexes WHERE table_id = $1 AND index_name = $2 FOR UPDATE`, t.ID, p.name))
		switch {
		case err == nil:
			switch existing.State {
			case StateReady, StateBuilding:
				id = existing.ID
				return nil
			case StateDropping:
				return kernel.Conflict("This index is being dropped. Try again in a moment.")
			}
			// failed: build it again below
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		if spec.Kind == KindBTree {
			if err := s.checkCaps(ctx, tx, t, est, spec.By != nil); err != nil {
				return err
			}
		}
		reason := strings.TrimSpace(spec.Reason)
		if len(reason) > 500 {
			reason = reason[:500]
		}
		if existing.ID != uuid.Nil {
			id = existing.ID
			if _, err := tx.Exec(ctx, `
				UPDATE deskdb.managed_indexes SET state = 'building', error = NULL, reason = $2, estimated_bytes = $3, definition = $4,
				       created_by = $5, created_at = now() WHERE id = $1`, id, reason, est, p.definition(), spec.By); err != nil {
				return err
			}
		} else {
			id = kernel.NewID()
			if _, err := tx.Exec(ctx, `
				INSERT INTO deskdb.managed_indexes (id, base_id, table_id, schema_name, field_ids, kind, index_name, definition, reason, created_by, estimated_bytes)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
				id, t.BaseID, t.ID, t.SchemaName, p.fieldIDs, spec.Kind, p.name, p.definition(), reason, spec.By, est); err != nil {
				return err
			}
		}
		_, err = s.build.Enqueue(ctx, tx, buildArgs{IndexID: id})
		return err
	})
	return id, err
}

// checkCaps applies the per-table caps to a new B-tree index.
func (s *Service) checkCaps(ctx context.Context, tx pgx.Tx, t tables.Table, est int64, byPerson bool) error {
	var count int
	var used int64
	if err := tx.QueryRow(ctx, `
		SELECT count(*), coalesce(sum(CASE WHEN bytes > 0 THEN bytes ELSE estimated_bytes END), 0)
		FROM deskdb.managed_indexes WHERE table_id = $1 AND kind = 'btree' AND state IN ('building', 'ready')`, t.ID).Scan(&count, &used); err != nil {
		return err
	}
	if limit := s.maxIndexes(ctx); count >= limit {
		return kernel.Conflict(fmt.Sprintf("This table already has the most indexes DeskDB keeps for it (%d).", limit))
	}
	if byPerson {
		return nil
	}
	var tableBytes int64
	if err := s.pool.QueryRow(ctx, `SELECT coalesce(pg_table_size(to_regclass($1)), 0)`, qualified(t)).Scan(&tableBytes); err != nil {
		return err
	}
	if tableBytes > 0 && used+est > tableBytes {
		return kernel.Conflict("The indexes of this table would take more disk than the table itself. A person can still ask for this one.")
	}
	return nil
}

func qualified(t tables.Table) string {
	return sqlbuilder.New().QualIdent(t.SchemaName, t.PhysicalName).Text()
}

// Ready tells whether a ready index of that kind covers the fields: for a
// B-tree index the fields are its leading columns in that order, for other
// kinds the fields it was built for.
func (s *Service) Ready(ctx context.Context, tableID uuid.UUID, kind string, fieldIDs []uuid.UUID) bool {
	if len(fieldIDs) == 0 {
		return false
	}
	var ok bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM deskdb.managed_indexes
		WHERE table_id = $1 AND kind = $2 AND state = 'ready'
		  AND (field_ids = $3::uuid[] OR ($2 = 'btree' AND field_ids[1:cardinality($3::uuid[])] = $3::uuid[])))`,
		tableID, kind, fieldIDs).Scan(&ok)
	return err == nil && ok
}

// List returns the managed indexes of a table, oldest first.
func (s *Service) List(ctx context.Context, tableID uuid.UUID) ([]Index, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+indexColumns+` FROM deskdb.managed_indexes WHERE table_id = $1 ORDER BY created_at, id`, tableID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Index, error) { return scanIndex(r) })
}

// Get returns one managed index.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (Index, error) {
	x, err := scanIndex(s.pool.QueryRow(ctx, `SELECT `+indexColumns+` FROM deskdb.managed_indexes WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Index{}, errNotFound
	}
	return x, err
}

// Drop drops a managed index. It refuses an index that is still being built.
func (s *Service) Drop(ctx context.Context, id uuid.UUID) error {
	return s.DropBy(ctx, id, nil, "requested")
}

// DropBy is Drop with the person who asked (nil: DeskDB itself) and why.
func (s *Service) DropBy(ctx context.Context, id uuid.UUID, by *uuid.UUID, why string) error {
	var x Index
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		x, err = scanIndex(tx.QueryRow(ctx, `SELECT `+indexColumns+` FROM deskdb.managed_indexes WHERE id = $1 FOR UPDATE`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if x.State == StateBuilding {
			return kernel.Conflict("This index is still being built. Cancel the build first.")
		}
		_, err = tx.Exec(ctx, `UPDATE deskdb.managed_indexes SET state = 'dropping' WHERE id = $1`, id)
		return err
	})
	if err != nil {
		return err
	}
	return s.finishDrop(ctx, x, by, why)
}

// finishDrop drops the index in PostgreSQL, then forgets it and writes the
// audit event.
func (s *Service) finishDrop(ctx context.Context, x Index, by *uuid.UUID, why string) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	_, derr := conn.Exec(ctx, "DROP INDEX CONCURRENTLY IF EXISTS "+sqlbuilder.New().QualIdent(x.schema, x.Name).Text())
	conn.Release()
	if derr != nil {
		return fmt.Errorf("advisor: drop index: %w", derr)
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if tag, err := tx.Exec(ctx, `DELETE FROM deskdb.managed_indexes WHERE id = $1`, x.ID); err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return s.auditDropped(ctx, tx, x, by, why)
	})
}

func (s *Service) auditDropped(ctx context.Context, tx pgx.Tx, x Index, by *uuid.UUID, why string) error {
	var ws uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT workspace_id FROM deskdb.bases WHERE id = $1`, x.BaseID).Scan(&ws); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	return record(ctx, tx, audit.IndexManagedDropped, ws, by, "table", x.TableID, map[string]any{
		"index": x.Name, "kind": x.Kind, "fieldIds": x.FieldIDs, "why": why, "bytes": x.Bytes, "by": byWho(by),
	})
}

func byWho(by *uuid.UUID) string {
	if by == nil {
		return "system"
	}
	return "member"
}

// DropForField drops the managed indexes that cover a field, inside the
// transaction that deletes the field, converts its type or swaps its column.
// The advisor proposes them again if they are still wanted. lock takes the
// table; it is called when there is an index to drop.
func (s *Service) DropForField(ctx context.Context, tx pgx.Tx, fieldID uuid.UUID, lock func() error) error {
	rows, err := tx.Query(ctx, `SELECT `+indexColumns+` FROM deskdb.managed_indexes WHERE field_ids @> ARRAY[$1]::uuid[] FOR UPDATE`, fieldID)
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Index, error) { return scanIndex(r) })
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return nil
	}
	s.cancelBuild(ctx, list[0].TableID)
	if err := lock(); err != nil {
		return err
	}
	for _, x := range list {
		if _, err := tx.Exec(ctx, "DROP INDEX IF EXISTS "+sqlbuilder.New().QualIdent(x.schema, x.Name).Text()); err != nil {
			return fmt.Errorf("advisor: drop index of a changed field: %w", err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.managed_indexes WHERE id = $1`, x.ID); err != nil {
			return err
		}
		if err := s.auditDropped(ctx, tx, x, nil, "field changed"); err != nil {
			return err
		}
	}
	return nil
}

// cancelBuild asks the build of a table's index to stop, because a schema
// change is about to need the table.
func (s *Service) cancelBuild(ctx context.Context, tableID uuid.UUID) {
	if s.heavy == nil {
		return
	}
	open, err := s.heavy.Open(ctx, nil)
	if err != nil {
		return
	}
	for _, j := range open {
		if j.Kind == "index.build" && j.TableID != nil && *j.TableID == tableID {
			_, _ = s.heavy.Cancel(ctx, j.ID)
		}
	}
}

// relationBytes is the size of a relation with its TOAST data, or 0.
func (s *Service) relationBytes(ctx context.Context, qualified string) int64 {
	var n int64
	if err := s.pool.QueryRow(ctx, `SELECT coalesce(pg_table_size(to_regclass($1)), 0)`, qualified).Scan(&n); err != nil {
		return 0
	}
	return n
}
