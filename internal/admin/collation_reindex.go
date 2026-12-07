package admin

// The one-click REINDEX after a collation change (M5-S10, docs/OPERATIONS.md
// "Sorting and collations"). The scorecard row "Collation versions match"
// (db_collation) warns when the C library or ICU under a collation changed its
// rules. The fix is to rebuild every index that was built with the old rules
// and then record the new version, in that order: recording first would hide
// a stale index. This job does both.
//
// It rebuilds one index at a time with REINDEX INDEX CONCURRENTLY, so reads
// and writes go on, and only the indexes whose recorded collation version
// differs from the one in use. Catalog indexes cannot be rebuilt concurrently
// and are rebuilt with a plain REINDEX INDEX.
//
// Changing indexes needs the table's owner. With the three-role setup
// (M5-S09) that is the owner role, not the runtime role, so the job connects
// with the owner database URL (see
// OpsOptions.OwnerDatabaseURL) when one is configured. Without it the job uses the
// runtime connection, which works only where one role does everything.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/admin/adminroute"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/jobs"
)

// KindReindexCollation is the job kind of the rebuild. It needs the owner
// role, so in the role split `deskdb maintain` runs it (M5 review S1).
const KindReindexCollation = "admin.reindex_collation"

// ownerSetting names the owner role's connection URL in the messages the job
// writes (M5-S09). Its value reaches the job through
// OpsOptions.OwnerDatabaseURL, which the wiring fills from the configuration.
const ownerSetting = "the owner database URL"

type reindexArgs struct {
	ActorID uuid.UUID `json:"actorId"`
}

// ReindexStarted is the answer to starting the job.
type ReindexStarted struct {
	JobID uuid.UUID `json:"jobId"`
	// OwnerConnection is true when the job will connect as the owner role.
	OwnerConnection bool `json:"ownerConnection" doc:"Whether the job rebuilds indexes as the owner role: in the deskdb maintain process (or with an owner database URL). When false it uses the server's own role, which may lack the right to."`
}

type reindexOutput struct{ Body ReindexStarted }

// registerReindexJob registers the job kind. It is a no-op without a queue.
func (o *Ops) registerReindexJob() error {
	if o.queue == nil {
		return nil
	}
	o.reindex = jobs.Register(o.queue, KindReindexCollation,
		jobs.KindOptions{MaxAttempts: 1, Timeout: 6 * time.Hour, MaxConcurrent: 1},
		func(ctx context.Context, j jobs.Job[reindexArgs]) error { return o.runReindex(ctx) })
	return nil
}

func (o *Ops) registerReindex(srv *httpx.Server) {
	httpx.Register(srv,
		adminroute.Operation(http.MethodPost, adminroute.Path+"/database/reindex-collations", "startAdminCollationReindex",
			"Rebuild the indexes whose collation version changed, then record the new version. Runs as a background job; the scorecard row turns green when it is done."),
		adminroute.Guard(o.startReindex))
}

func (o *Ops) startReindex(ctx context.Context, _ *auth.Empty, actor auth.Actor) (*reindexOutput, error) {
	if o.queue == nil {
		return nil, httpx.Err(errors.New("admin: no job queue"))
	}
	var id uuid.UUID
	err := pgx.BeginFunc(ctx, o.pool, func(tx pgx.Tx) error {
		var err error
		if id, err = o.reindex.Enqueue(ctx, tx, reindexArgs{ActorID: actor.UserID}); err != nil {
			return err
		}
		uid := actor.UserID
		return audit.Record(ctx, tx, audit.Entry{
			ActorID: &uid, Action: audit.AdminCollationReindex, ObjectType: "job", ObjectID: id.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
		})
	})
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &reindexOutput{Body: ReindexStarted{JobID: id, OwnerConnection: o.ownerURL != "" || o.maintainExpected}}, nil
}

// runReindex connects as the owner role when one is configured and rebuilds.
func (o *Ops) runReindex(ctx context.Context) error {
	var conn *pgx.Conn
	if o.ownerURL != "" {
		c, err := db.Connect(ctx, o.ownerURL)
		if err != nil {
			return fmt.Errorf("connect as the owner role: %w", err)
		}
		defer func() { _ = c.Close(context.Background()) }()
		conn = c
	} else {
		pc, err := o.pool.Acquire(ctx)
		if err != nil {
			return fmt.Errorf("acquire connection: %w", err)
		}
		defer pc.Release()
		conn = pc.Conn()
	}
	n, err := ReindexStale(ctx, conn, slog.Default())
	slog.Info("collation reindex finished", "indexes", n, "error", err)
	return err
}

// dropLeftoverIndexes removes the invalid indexes that a cancelled REINDEX
// CONCURRENTLY leaves behind (named <index>_ccnew, _ccnew1, ...). It logs what
// it cannot drop and carries on: the next rebuild then reports it.
func dropLeftoverIndexes(ctx context.Context, conn *pgx.Conn, log *slog.Logger) {
	rows, err := conn.Query(ctx, `
		SELECT n.nspname, c.relname
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE NOT i.indisvalid AND c.relname ~ '_ccnew[0-9]*$'
		  AND EXISTS (SELECT 1 FROM pg_class o WHERE o.oid = i.indrelid)
		  AND n.nspname NOT LIKE 'pg\_%'
		ORDER BY 1, 2`)
	if err != nil {
		log.Warn("could not look for leftover indexes", "error", err)
		return
	}
	var names []string
	for rows.Next() {
		var schema, name string
		if err := rows.Scan(&schema, &name); err != nil {
			rows.Close()
			return
		}
		names = append(names, sqlbuilder.Ident(schema, name))
	}
	rows.Close()
	for _, name := range names {
		if _, err := conn.Exec(ctx, "DROP INDEX CONCURRENTLY IF EXISTS "+name); err != nil {
			log.Warn("could not drop an index left by a cancelled rebuild", "index", name, "error", err)
			continue
		}
		log.Info("dropped an index left by a cancelled rebuild", "index", name)
	}
}

// ReindexStale rebuilds the indexes that depend on a collation whose version
// changed, one by one, and then records the versions in use: first of those
// collations, then of the database. It returns how many indexes it rebuilt.
//
// PostgreSQL does not record a collation version per index (since PostgreSQL
// 14 only the collation and the database carry one), so an index counts as
// stale when one of its key columns uses a collation whose recorded version is
// not the one in use: a named collation, or the database default (oid 100)
// when the database's version changed. Indexes created without a collation
// (numbers, the built-in C.UTF-8 provider, which has no version) never match.
//
// It carries on after a failed statement and returns every failure together,
// and records no version while any index failed, so the scorecard keeps
// warning until the work is complete.
//
// A rebuild of a large index can run longer than the database's statement
// timeout (10 minutes) or the pool's (30 seconds), so the session runs without
// either, and is reset afterwards: the connection may belong to a pool. An
// earlier rebuild that was cut short leaves an invalid index named *_ccnew;
// those are dropped first.
func ReindexStale(ctx context.Context, conn *pgx.Conn, log *slog.Logger) (int, error) {
	type object struct{ schema, name string }

	if _, err := conn.Exec(ctx, `SET statement_timeout = 0`); err != nil {
		return 0, fmt.Errorf("lift the statement timeout: %w", err)
	}
	if _, err := conn.Exec(ctx, `SET lock_timeout = 0`); err != nil {
		return 0, fmt.Errorf("lift the lock timeout: %w", err)
	}
	defer func() {
		rctx := context.WithoutCancel(ctx)
		_, _ = conn.Exec(rctx, `RESET statement_timeout`)
		_, _ = conn.Exec(rctx, `RESET lock_timeout`)
	}()
	dropLeftoverIndexes(ctx, conn, log)

	staleCollations, err := staleCollationOIDs(ctx, conn)
	if err != nil {
		return 0, err
	}
	rows, err := conn.Query(ctx, `
		SELECT DISTINCT n.nspname, c.relname
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE i.indcollation::oid[] && $1::oid[]
		  AND c.relkind = 'i' -- M7-D03: the index of a partitioned table is rebuilt through those of its partitions
		ORDER BY 1, 2`, staleCollations)
	if err != nil {
		return 0, fmt.Errorf("find stale indexes: %w", err)
	}
	var stale []object
	for rows.Next() {
		var i object
		if err := rows.Scan(&i.schema, &i.name); err != nil {
			rows.Close()
			return 0, err
		}
		stale = append(stale, i)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	var failures []string
	done := 0
	for _, i := range stale {
		name := sqlbuilder.Ident(i.schema, i.name)
		verb := "REINDEX INDEX CONCURRENTLY "
		if strings.HasPrefix(i.schema, "pg_") {
			verb = "REINDEX INDEX " // catalogs cannot be rebuilt concurrently
		}
		if _, err := conn.Exec(ctx, verb+name); err != nil {
			failures = append(failures, name+": "+err.Error())
			log.Error("reindex failed", "index", name, "error", err)
			continue
		}
		done++
	}
	if len(failures) > 0 {
		return done, fmt.Errorf("rebuilt %d of %d indexes; %d failed (the role must own them: set %s): %s",
			done, len(stale), len(failures), ownerSetting, strings.Join(failures, "; "))
	}

	// Record the versions now in use. A collation the role does not own
	// (those of pg_catalog belong to the superuser) is reported, not hidden.
	crows, err := conn.Query(ctx, `
		SELECT n.nspname, c.collname
		FROM pg_collation c JOIN pg_namespace n ON n.oid = c.collnamespace
		WHERE c.oid = ANY($1::oid[]) AND c.oid <> 100
		ORDER BY 1, 2`, staleCollations)
	if err != nil {
		return done, fmt.Errorf("find stale collations: %w", err)
	}
	var collations []object
	for crows.Next() {
		var c object
		if err := crows.Scan(&c.schema, &c.name); err != nil {
			crows.Close()
			return done, err
		}
		collations = append(collations, c)
	}
	crows.Close()
	if err := crows.Err(); err != nil {
		return done, err
	}
	for _, c := range collations {
		if _, err := conn.Exec(ctx, "ALTER COLLATION "+sqlbuilder.Ident(c.schema, c.name)+" REFRESH VERSION"); err != nil {
			failures = append(failures, c.schema+"."+c.name+": "+err.Error())
		}
	}
	if slices.Contains(staleCollations, 100) {
		var dbname string
		if err := conn.QueryRow(ctx, `SELECT current_database()`).Scan(&dbname); err != nil {
			return done, err
		}
		if _, err := conn.Exec(ctx, "ALTER DATABASE "+sqlbuilder.Ident(dbname)+" REFRESH COLLATION VERSION"); err != nil {
			failures = append(failures, "database "+dbname+": "+err.Error())
		}
	}
	if len(failures) > 0 {
		return done, fmt.Errorf("the indexes were rebuilt, but the new version could not be recorded (%s): %s", ownerSetting, strings.Join(failures, "; "))
	}
	return done, nil
}

// staleCollationOIDs lists the collations whose recorded version differs from
// the one in use, and 100 (the database default) when the database's does.
func staleCollationOIDs(ctx context.Context, conn *pgx.Conn) ([]uint32, error) {
	rows, err := conn.Query(ctx, `
		SELECT c.oid::int8 FROM pg_collation c
		WHERE c.collversion IS NOT NULL AND c.collversion IS DISTINCT FROM pg_collation_actual_version(c.oid)
		UNION
		SELECT 100 FROM pg_database
		WHERE datname = current_database() AND datcollversion IS NOT NULL
		  AND datcollversion IS DISTINCT FROM pg_database_collation_actual_version(oid)`)
	if err != nil {
		return nil, fmt.Errorf("find stale collations: %w", err)
	}
	defer rows.Close()
	out := []uint32{}
	for rows.Next() {
		var oid int64
		if err := rows.Scan(&oid); err != nil {
			return nil, err
		}
		out = append(out, uint32(oid)) // #nosec G115 -- an oid is a 32-bit unsigned number
	}
	return out, rows.Err()
}
