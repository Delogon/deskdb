// Package embeddings keeps vectors of text fields for search by meaning
// (M7-D12, contracts section 9). A text or long-text field of a standard
// table can be made "searchable by meaning": its values are sent to the
// embedding model the instance's AI provider offers (internal/ai), and the
// vectors that come back are stored in one side table per field in the base
// schema, <table>__emb_<n>, with pgvector's halfvec type in deskdb_ext.
//
// What happens where:
//
//   - Enabling (http.go, enable.go) checks pgvector, the provider, the
//     consent and the personal data rules, shows an estimate, asks the
//     provider once to learn the vector length, creates the side table and
//     queues the backfill.
//   - The backfill (pipeline.go) runs in the heavy lane, 64 texts per call,
//     resumable from the record where it stopped, and pauses with a reason
//     when the budget is spent or the provider keeps failing.
//   - Afterwards the outbox consumer (consumer.go) queues small update jobs
//     for changed records; a write of a record never waits for a vector.
//   - The hourly check (check.go) drops what a deleted, converted or
//     personal field may no longer keep, pauses what lost pgvector, resumes
//     what a new month's budget allows, and asks the index advisor for an
//     HNSW index once a field holds more vectors than embeddings.exact_rows.
//   - Similar and EmbedQuery (similar.go) are the search functions D16 uses.
//
// Side tables are not tables in DeskDB's metadata: no list, view, export, SQL
// view or MCP answer shows them. They are part of a base's backup and of a
// duplicated base; a restore without pgvector leaves them out and pauses the
// fields (PauseSkipped).
package embeddings

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/advisor"
	"github.com/Delogon/deskdb/internal/ai"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/pgext"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/settings"
	"github.com/Delogon/deskdb/internal/tables"
)

// States of an embedding field.
const (
	StateBackfilling = "backfilling"
	StateReady       = "ready"
	StatePaused      = "paused"
	StateFailed      = "failed"
	StateReplacing   = "replacing"
)

// Reasons of a pause.
const (
	ReasonBudget    = "budget"
	ReasonProvider  = "provider"
	ReasonExtension = "extension"
	ReasonModel     = "model"
	ReasonPerson    = "person"
)

// Limits.
const (
	// BatchSize is how many texts go to the provider in one call.
	BatchSize = 64
	// MaxDims is the longest vector DeskDB stores: HNSW indexes halfvec up to
	// 4,000 dimensions (pgvector 0.7.0 and later).
	MaxDims = 4000
	// MaxK is the most hits Similar returns per call.
	MaxK = 100
	// providerTries is how often a batch is sent before the field pauses.
	providerTries = 5
)

// Settings.
const (
	KeyExactRows = "embeddings.exact_rows"
	KeyMaxChars  = "embeddings.max_chars"
)

// Job kinds.
const (
	KindBackfill = "embedding.backfill"
	KindUpdate   = "embedding.update"
	KindCheck    = "embedding.check"
	// CheckSchedule is how often every embedding field is looked at.
	CheckSchedule = "@every 1h"
)

// DefineSettings declares embeddings.exact_rows and embeddings.max_chars with
// the profile's defaults.
func DefineSettings(s *settings.Store, profile kernel.Profile) {
	s.Define(settings.Def{
		Key: KeyExactRows, Kind: settings.KindInt, Default: kernel.EmbeddingExactRows(profile), Min: 1000, Max: 10_000_000,
		Description: "Up to this many vectors per field, search by meaning compares every vector (exact). Above it DeskDB builds an approximate index in the heavy lane.",
	})
	s.Define(settings.Def{
		Key: KeyMaxChars, Kind: settings.KindInt, Default: kernel.EmbeddingMaxChars, Min: 100, Max: 100_000,
		Description: "The text of a value is cut after this many characters before it is sent to the embedding model.",
	})
}

// Options are what New needs.
type Options struct {
	Pool    *pgxpool.Pool
	Tables  *tables.Service
	Records *records.Service
	// AI is the AI layer, asked for when it is needed (the app builds it
	// after this service).
	AI       func() *ai.Service
	Authz    *authz.Service
	Settings *settings.Store
	Queue    *jobs.Queue
	Heavy    *jobs.Runner
	// Advisor builds the HNSW index of a large field. Nil: search stays exact.
	Advisor *advisor.Service
	// VectorReady tells whether pgvector can be used (pgext.Service.VectorReady).
	VectorReady func() bool
	Profile     kernel.Profile
	Log         *slog.Logger
	Now         func() time.Time
}

// Service manages embedding fields.
type Service struct {
	pool     *pgxpool.Pool
	tables   *tables.Service
	records  *records.Service
	ai       func() *ai.Service
	authz    *authz.Service
	settings *settings.Store
	heavy    *jobs.Runner
	advisor  *advisor.Service
	ready    func() bool
	profile  kernel.Profile
	log      *slog.Logger
	now      func() time.Time

	backfill kindQueue[backfillArgs]
	update   kindQueue[updateArgs]
	check    kindQueue[checkArgs]

	cache     *queryCache
	retryWait atomic.Int64

	mu      sync.Mutex
	ext     extInfo
	latency map[uuid.UUID]time.Duration // last search per field
}

type kindQueue[T any] interface {
	Enqueue(ctx context.Context, db jobs.DB, args T, opts ...jobs.EnqueueOption) (uuid.UUID, error)
}

// New builds the service and registers its job kinds on the queue.
func New(o Options) (*Service, error) {
	s := &Service{
		pool: o.Pool, tables: o.Tables, records: o.Records, ai: o.AI, authz: o.Authz, settings: o.Settings,
		heavy: o.Heavy, advisor: o.Advisor, ready: o.VectorReady, profile: o.Profile, log: o.Log, now: o.Now,
		cache: newQueryCache(256, 10*time.Minute), latency: map[uuid.UUID]time.Duration{},
	}
	s.retryWait.Store(int64(retryWait))
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.ready == nil {
		s.ready = func() bool { return false }
	}
	if o.Queue != nil {
		s.backfill = jobs.Register(o.Queue, KindBackfill, jobs.KindOptions{MaxAttempts: 5, Timeout: 12 * time.Hour, MaxConcurrent: 1},
			func(ctx context.Context, j jobs.Job[backfillArgs]) error { return s.runBackfill(ctx, j.Args.RowID) })
		s.update = jobs.Register(o.Queue, KindUpdate, jobs.KindOptions{MaxAttempts: 8, Timeout: 10 * time.Minute, MaxConcurrent: 2},
			func(ctx context.Context, j jobs.Job[updateArgs]) error { return s.runUpdate(ctx, j.Args) })
		check := jobs.Register(o.Queue, KindCheck, jobs.KindOptions{MaxAttempts: 2, Timeout: 10 * time.Minute, MaxConcurrent: 1},
			func(ctx context.Context, j jobs.Job[checkArgs]) error { return s.runCheck(ctx, j.Args) })
		if err := check.Every("embedding-check", CheckSchedule, checkArgs{}); err != nil {
			return nil, err
		}
		s.check = check
	}
	return s, nil
}

func (s *Service) aiService() *ai.Service { return s.ai() }

// SetVectorReady replaces what tells whether pgvector can be used. Tests on
// a server whose pgvector is older than DeskDB's minimum use it.
func (s *Service) SetVectorReady(f func() bool) { s.ready = f }

// extInfo is what the database's pgvector offers.
type extInfo struct {
	version string
	at      time.Time
}

// vectorType is the column type of side tables: halfvec (pgvector 0.7.0 and
// later; DeskDB requires 0.8.0), or vector on an older server that only a
// test database has.
func (s *Service) extension(ctx context.Context) (typ string, iterative bool, err error) {
	s.mu.Lock()
	e := s.ext
	s.mu.Unlock()
	if e.version == "" || s.now().Sub(e.at) > time.Minute {
		var v *string
		if err := s.pool.QueryRow(ctx, `SELECT (SELECT extversion FROM pg_extension WHERE extname = 'vector')`).Scan(&v); err != nil {
			return "", false, err
		}
		if v == nil {
			return "", false, errNoVector
		}
		e = extInfo{version: *v, at: s.now()}
		s.mu.Lock()
		s.ext = e
		s.mu.Unlock()
	}
	typ = "halfvec"
	if pgext.CompareVersions(e.version, "0.7.0") < 0 {
		typ = "vector"
	}
	return typ, pgext.CompareVersions(e.version, "0.8.0") >= 0, nil
}

var errNoVector = kernel.Conflict("Search by meaning needs the PostgreSQL extension pgvector. An instance admin can see what is missing on the Extensions page of the admin panel.")

// row is one row of deskdb.embedding_fields.
type row struct {
	ID, FieldID, TableID, BaseID, WorkspaceID uuid.UUID
	Generation                                int
	SideTable, Model                          string
	Dims                                      int
	State, PausedReason                       string
	PausedAt                                  *time.Time
	EnabledBy                                 *uuid.UUID
	EnabledAt                                 time.Time
	PersonalConfirmed                         bool
	Done, Total, Chars                        int64
	Cursor                                    *uuid.UUID
	Stale                                     bool
	LastError                                 string
	IndexID                                   *uuid.UUID
}

const rowColumns = `id, field_id, table_id, base_id, workspace_id, generation, side_table, model, coalesce(dims, 0), state,
	coalesce(paused_reason, ''), paused_at, enabled_by, enabled_at, personal_confirmed, records_done, records_total, chars_sent,
	cursor_id, stale, coalesce(last_error, ''), index_id`

func scanRow(r pgx.Row) (row, error) {
	var x row
	err := r.Scan(&x.ID, &x.FieldID, &x.TableID, &x.BaseID, &x.WorkspaceID, &x.Generation, &x.SideTable, &x.Model, &x.Dims, &x.State,
		&x.PausedReason, &x.PausedAt, &x.EnabledBy, &x.EnabledAt, &x.PersonalConfirmed, &x.Done, &x.Total, &x.Chars,
		&x.Cursor, &x.Stale, &x.LastError, &x.IndexID)
	return x, err
}

func collectRows(rows pgx.Rows, err error) ([]row, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) { return scanRow(r) })
}

func (s *Service) rowByID(ctx context.Context, q db.Querier, id uuid.UUID) (row, error) {
	return scanRow(q.QueryRow(ctx, `SELECT `+rowColumns+` FROM deskdb.embedding_fields WHERE id = $1`, id))
}

// rowsOfField returns the field's rows: the current one first, then one in
// state replacing.
func (s *Service) rowsOfField(ctx context.Context, q db.Querier, fieldID uuid.UUID) ([]row, error) {
	return collectRows(q.Query(ctx, `SELECT `+rowColumns+` FROM deskdb.embedding_fields WHERE field_id = $1
		ORDER BY (state = 'replacing'), generation`, fieldID))
}

// current is the field's row that searches use, if any.
func (s *Service) current(ctx context.Context, q db.Querier, fieldID uuid.UUID) (row, bool, error) {
	x, err := scanRow(q.QueryRow(ctx, `SELECT `+rowColumns+` FROM deskdb.embedding_fields WHERE field_id = $1 AND state <> 'replacing'`, fieldID))
	if errors.Is(err, pgx.ErrNoRows) {
		return row{}, false, nil
	}
	return x, err == nil, err
}

func (s *Service) intSetting(ctx context.Context, key string, fallback int64) int64 {
	if s.settings == nil {
		return fallback
	}
	v, err := s.settings.Int(ctx, key)
	if err != nil || v <= 0 {
		return fallback
	}
	return v
}

func (s *Service) maxChars(ctx context.Context) int {
	return int(s.intSetting(ctx, KeyMaxChars, kernel.EmbeddingMaxChars))
}

func (s *Service) exactRows(ctx context.Context) int64 {
	return s.intSetting(ctx, KeyExactRows, kernel.EmbeddingExactRows(s.profile))
}

// Embeddable reports whether a field can be searchable by meaning: text or
// long text, with its own column.
func Embeddable(f tables.Field) bool {
	return (f.Type == fieldtypes.Text || f.Type == fieldtypes.LongText) && f.HasColumn()
}

// sideTableName is the name of the side table of generation n. A long
// physical name is shortened (its first 27 characters and 8 hex digits of a
// hash of the whole), so that the side table's constraints and the index the
// advisor names after it stay within PostgreSQL's 63 bytes.
func sideTableName(t tables.Table, n int) string {
	base := t.PhysicalName
	if len(base) > 36 {
		sum := sha256.Sum256([]byte(base))
		base = base[:27] + "_" + hex.EncodeToString(sum[:4])
	}
	return base + "__emb_" + strconv.Itoa(n)
}

func qualified(schema, name string) string { return sqlbuilder.Ident(schema, name) }

// createSideTable creates the side table as the owner of base tables. The id
// is the record's id: there is no foreign key, because the table's purge
// (DROP TABLE) must not depend on it; rows of deleted records are removed by
// the update jobs and the hourly check, and a search joins the table, so a
// stale row is never a hit. Naming the column id lets a duplicated base give
// the rows the records' new ids.
func createSideTable(ctx context.Context, q interface {
	SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults
}, schema, side, typ string, dims int) error {
	ddl := fmt.Sprintf(`CREATE TABLE %s (
		id uuid NOT NULL CONSTRAINT %s PRIMARY KEY,
		content_hash bytea NOT NULL,
		model text NOT NULL,
		embedded_at timestamptz NOT NULL DEFAULT now(),
		vec deskdb_ext.%s(%d) NOT NULL)`,
		qualified(schema, side), sqlbuilder.Ident(side+"_pk"), typ, dims)
	return db.ExecAsBases(ctx, q, ddl)
}

func dropSideTable(ctx context.Context, q db.Execer, schema, side string) error {
	_, err := q.Exec(ctx, `DROP TABLE IF EXISTS `+qualified(schema, side))
	return err
}

// schemaOf is the schema of a base.
func schemaOf(ctx context.Context, q db.Querier, baseID uuid.UUID) (string, error) {
	var schema string
	err := q.QueryRow(ctx, `SELECT schema_name FROM deskdb.bases WHERE id = $1`, baseID).Scan(&schema)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", kernel.NotFound("base")
	}
	return schema, err
}

// sideExists reports whether a side table is there.
func sideExists(ctx context.Context, q db.Querier, schema, side string) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, qualified(schema, side)).Scan(&ok)
	return ok, err
}
