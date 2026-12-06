// Package pgext finds out which PostgreSQL extensions the server has, creates
// the one DeskDB uses (pgvector, for search by meaning) where it may, and says
// plainly where it cannot. DeskDB runs on PostgreSQL it does not control: the
// official image, a managed service, a distribution's packages. So nothing
// here is required: without the extension everything but the features that
// need it works as before.
//
// State is read from the catalogue and cached (refreshed at start and every
// hour, and when the admin page is opened). Creating the extension needs the
// owner role, so it runs in the maintenance process (Ensure, the job kind
// KindEnsure); the application role only gets USAGE on the schema deskdb_ext
// that holds it. Every reference to the extension's objects is
// schema-qualified (deskdb_ext.halfvec). Contracts section 8.
package pgext

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// The one extension DeskDB uses, and where it lives.
const (
	Vector = "vector"
	// Schema holds the extension's objects.
	Schema = "deskdb_ext"
	// MinVectorVersion is the oldest pgvector DeskDB accepts. 0.8.0 (October
	// 2024) added iterative index scans, which keep filtered searches (the
	// permission and filter conditions of every DeskDB query) from returning
	// too few rows, and dropped PostgreSQL 12. Older releases would give wrong
	// (short) result lists under a filter, so they are refused, not tolerated.
	MinVectorVersion = "0.8.0"
	// RefreshEvery is how often the cached state is read again.
	RefreshEvery = time.Hour
)

// State is what the server has of an extension.
type State int

const (
	// Absent: not in pg_available_extensions, so not installed on the server.
	Absent State = iota
	// Available: installed on the server but not created in this database.
	Available
	// Ready: created in this database.
	Ready
)

// String is the name used in the API.
func (s State) String() string {
	switch s {
	case Available:
		return "available"
	case Ready:
		return "ready"
	}
	return "absent"
}

// DB is what the service reads and writes with: a pool or a connection.
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Options configure a Service.
type Options struct {
	// DB is the database. In the maintenance process it is the owner's.
	DB DB
	// Mode returns the value of the setting extensions.vector ("auto" or
	// "off"). Nil means auto.
	Mode func(ctx context.Context) string
	// Extension is the extension that VectorReady asks about. Tests set a name
	// that does not exist to see the absent case; empty means "vector".
	Extension string
	// MinVersion is the oldest accepted version; empty means MinVectorVersion.
	MinVersion string
	Log        *slog.Logger
}

// Service reads and creates extensions.
type Service struct {
	db   DB
	mode func(ctx context.Context) string
	name string
	min  string
	log  *slog.Logger

	mu     sync.Mutex // serialises Refresh
	cached atomic.Pointer[ExtensionInfo]
}

// New creates the service. Call Refresh or Start before asking VectorReady.
func New(o Options) *Service {
	s := &Service{db: o.DB, mode: o.Mode, name: o.Extension, min: o.MinVersion, log: o.Log}
	if s.name == "" {
		s.name = Vector
	}
	if s.min == "" {
		s.min = MinVectorVersion
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	return s
}

// Name is the extension this service is about.
func (s *Service) Name() string { return s.name }

// MinVersion is the oldest accepted version.
func (s *Service) MinVersion() string { return s.min }

// State reports whether the named extension is absent, available or ready,
// and its version: the installed version when ready, else the version that
// creating it would install ("" when absent). A failed query reads as absent;
// Refresh keeps the last good answer instead.
func (s *Service) State(ctx context.Context, name string) (State, string) {
	r, err := s.inspect(ctx, name)
	if err != nil {
		s.log.Warn("pgext: read the state of an extension", "extension", name, "err", err)
		return Absent, ""
	}
	if r.installed != "" {
		return Ready, r.installed
	}
	if r.available != "" {
		return Available, r.available
	}
	return Absent, ""
}

// VectorReady reports whether search by meaning can use pgvector: the
// extension is created in deskdb_ext, is not older than the minimum version,
// and the application role may use the schema. It answers from the cache
// (Start refreshes it hourly) and is false before the first read.
func (s *Service) VectorReady() bool {
	in := s.cached.Load()
	return in != nil && in.Usable
}

// Start reads the state now and then every hour until ctx ends. It does not
// block.
func (s *Service) Start(ctx context.Context) {
	go func() {
		s.refreshLogged(ctx)
		t := time.NewTicker(RefreshEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.refreshLogged(ctx)
			}
		}
	}()
}

func (s *Service) refreshLogged(ctx context.Context) {
	if _, err := s.Refresh(ctx); err != nil && ctx.Err() == nil {
		s.log.Warn("pgext: could not read the extension state; keeping the last answer", "err", err)
	}
}

// Refresh reads the state again and replaces the cache.
func (s *Service) Refresh(ctx context.Context) (ExtensionInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.inspect(ctx, s.name)
	if err != nil {
		return ExtensionInfo{}, err
	}
	in := s.describe(ctx, r)
	s.cached.Store(&in)
	return in, nil
}

// Info is the cached description, or a fresh one when nothing is cached.
func (s *Service) Info(ctx context.Context) (ExtensionInfo, error) {
	if in := s.cached.Load(); in != nil {
		return *in, nil
	}
	return s.Refresh(ctx)
}

// reading is what the catalogue says about one extension.
type reading struct {
	installed string // version created in this database
	schema    string // schema it is in
	available string // default_version of the server's files
	canUse    bool   // the application role (else the connection's own) may use deskdb_ext
	schemaOK  bool   // deskdb_ext exists
	appRole   string // the role the SQL lines grant to
}

func (s *Service) inspect(ctx context.Context, name string) (reading, error) {
	var r reading
	var installed, schema, available *string
	err := s.db.QueryRow(ctx, `
		SELECT (SELECT e.extversion FROM pg_extension e WHERE e.extname = $1),
		       (SELECT n.nspname FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace WHERE e.extname = $1),
		       (SELECT a.default_version FROM pg_available_extensions a WHERE a.name = $1),
		       EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $2),
		       COALESCE((SELECT has_schema_privilege(COALESCE(to_regrole('deskdb_app')::text, current_user), $2, 'USAGE') FROM pg_namespace WHERE nspname = $2), false),
		       COALESCE(to_regrole('deskdb_app')::text, current_user)`, name, Schema).
		Scan(&installed, &schema, &available, &r.schemaOK, &r.canUse, &r.appRole)
	if err != nil {
		return r, fmt.Errorf("pgext: read %s: %w", name, err)
	}
	r.installed, r.schema, r.available = deref(installed), deref(schema), deref(available)
	return r, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// CompareVersions compares dotted numeric versions ("0.8.7" against "0.8.0"):
// negative when a is older. A part that is not a number counts as 0 ("0.8.0-dev"
// is 0.8.0).
func CompareVersions(a, b string) int {
	pa, pb := versionParts(a), versionParts(b)
	for i := range max(len(pa), len(pb)) {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

func versionParts(v string) []int {
	var out []int
	for _, p := range strings.Split(strings.TrimPrefix(v, "v"), ".") {
		digits := p
		for i, c := range p {
			if c < '0' || c > '9' {
				digits = p[:i]
				break
			}
		}
		n, _ := strconv.Atoi(digits)
		out = append(out, n)
	}
	return out
}

// isRefused reports whether PostgreSQL refused an operation for lack of
// rights (insufficient privilege, or an extension that is not trusted).
func isRefused(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && (pg.Code == "42501" || pg.Code == "0LP01")
}
