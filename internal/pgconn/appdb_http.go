package pgconn

// PC04: the admin API of app databases. Instance admins only (adminroute);
// making one, a new password, switching off and dropping need a recent
// sign-in. None of it is available over MCP.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/admin/adminroute"
	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// reasonToBeDeleted is why the login of a database that is to be deleted is
// disabled.
const reasonToBeDeleted = "to_be_deleted"

type appDatabaseList struct{ Body api.AppDatabaseList }
type appDatabaseOut struct{ Body api.AppDatabase }
type appDatabaseSecret struct{ Body api.AppDatabaseSecret }

type appDatabaseInput struct {
	ID uuid.UUID `path:"databaseId"`
}

type createAppDatabaseInput struct{ Body api.AppDatabaseCreate }

type updateAppDatabaseInput struct {
	ID   uuid.UUID `path:"databaseId"`
	Body api.AppDatabaseUpdate
}

type dropAppDatabaseInput struct {
	ID   uuid.UUID `path:"databaseId"`
	Body api.AppDatabaseDrop
}

// Register mounts /api/v1/admin/app-databases.
func (a *AppDatabases) Register(srv *httpx.Server) {
	const root = adminroute.Path + "/app-databases"
	const one = root + "/{databaseId}"
	httpx.Register(srv, adminroute.Operation(http.MethodGet, root, "listAppDatabases",
		"The app databases, whether more can be made, and the extensions their owners may create"),
		adminroute.Guard(a.list))
	create := adminroute.Operation(http.MethodPost, root, "createAppDatabase",
		"Make an app database and its login; the password is shown once")
	create.DefaultStatus = http.StatusCreated
	httpx.Register(srv, create, adminroute.Guard(a.create))
	httpx.Register(srv, adminroute.Operation(http.MethodPatch, one, "updateAppDatabase",
		"Change the note, the size limit or the connection limit"), adminroute.Guard(a.update))
	httpx.Register(srv, adminroute.Operation(http.MethodPost, one+"/rotate", "rotateAppDatabasePassword",
		"Set a new password, shown once"), adminroute.Guard(a.rotate))
	httpx.Register(srv, adminroute.Operation(http.MethodPost, one+"/disable", "disableAppDatabase",
		"Switch the database off and delete it after seven days"), adminroute.Guard(a.disable))
	httpx.Register(srv, adminroute.Operation(http.MethodPost, one+"/restore", "restoreAppDatabase",
		"Keep a database that was to be deleted, or switch its login on again"), adminroute.Guard(a.restore))
	drop := adminroute.Operation(http.MethodPost, one+"/drop", "dropAppDatabase",
		"Drop the database now; its name has to be typed")
	httpx.Register(srv, drop, adminroute.Guard(a.dropNow))
	a.registerBackupRoutes(srv, root, one)
}

const appColumns = `a.id, a.slug, a.note, a.size_limit_bytes, a.state, a.created_by, a.created_at, a.disabled_at,
	a.size_bytes, a.measured_at, a.read_only_reason, a.login_id,
	a.provisioned_at IS NOT NULL AND NOT EXISTS (SELECT 1 FROM pg_database d WHERE d.datname = 'app_' || a.slug),
	a.restore_state, a.restore_error, a.restore_at, a.no_final_backup`

// appRow is a row of deskdb.app_databases.
type appRow struct {
	ID         uuid.UUID
	Slug, Note string
	Limit      *int64
	State      string
	CreatedBy  *uuid.UUID
	CreatedAt  time.Time
	DisabledAt *time.Time
	Size       *int64
	MeasuredAt *time.Time
	ReadOnly   string
	LoginID    uuid.UUID
	// PC05
	Missing                    bool
	RestoreState, RestoreError string
	RestoreAt                  *time.Time
	NoFinalBackup              bool
}

func readApp(ctx context.Context, q db.Querier, id uuid.UUID, suffix string) (appRow, error) {
	rows, err := q.Query(ctx, `SELECT `+appColumns+` FROM deskdb.app_databases a WHERE a.id = $1 `+suffix, id)
	if err != nil {
		return appRow{}, fmt.Errorf("pgconn: read the app database: %w", err)
	}
	r, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[appRow])
	if errors.Is(err, pgx.ErrNoRows) {
		return appRow{}, kernel.NotFound("app database")
	}
	if err != nil {
		return appRow{}, fmt.Errorf("pgconn: read the app database: %w", err)
	}
	return r, nil
}

// forAppChange locks the row of a database that is not being dropped.
func forAppChange(ctx context.Context, tx pgx.Tx, id uuid.UUID) (appRow, error) {
	r, err := readApp(ctx, tx, id, "FOR UPDATE")
	if err == nil && r.State == "dropping" {
		return appRow{}, kernel.NotFound("app database")
	}
	return r, err
}

func view(r appRow, l Login) api.AppDatabase {
	out := api.AppDatabase{
		ID: r.ID, Name: r.Slug, Database: l.Database, Role: l.Role, Note: r.Note,
		State: string(l.State), DisabledReason: l.DisabledReason, Error: l.LastError, NeedsPassword: l.NeedsPassword,
		ConnectionLimit: l.ConnLimit, MeasuredAt: r.MeasuredAt, ReadOnly: r.ReadOnly,
		CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy, RotatedAt: l.RotatedAt, LastSeenAt: l.LastSeenAt,
		Missing: r.Missing, RestoreState: r.RestoreState, RestoreError: r.RestoreError, RestoreAt: r.RestoreAt,
	}
	if r.Limit != nil {
		out.SizeLimitBytes = *r.Limit
	}
	if r.Size != nil {
		out.SizeBytes = *r.Size
	}
	switch r.State {
	case "disabled":
		out.State = "to_be_deleted"
		if r.DisabledAt != nil {
			at := r.DisabledAt.Add(appKeep)
			out.DeleteAfter = &at
		}
	case "dropping":
		out.State = "dropping"
	}
	return out
}

func (a *AppDatabases) read(ctx context.Context, q db.Querier, id uuid.UUID) (api.AppDatabase, error) {
	r, err := readApp(ctx, q, id, "")
	if err != nil {
		return api.AppDatabase{}, err
	}
	l, err := a.s.Logins.Get(ctx, q, r.LoginID)
	if err != nil {
		return api.AppDatabase{}, err
	}
	return view(r, l), nil
}

// List returns every app database, by name.
func (a *AppDatabases) List(ctx context.Context) (api.AppDatabaseList, error) {
	out := api.AppDatabaseList{Databases: []api.AppDatabase{}, Extensions: []api.PostgresExtension{}}
	av := a.s.Logins.Available(ctx)
	out.Available, out.Reason = av.OK, av.Reason
	maxN, err := a.s.Logins.settings.Int(ctx, KeyAppMax)
	if err != nil {
		return out, err
	}
	out.Max = int(maxN)
	ids, err := collect[uuid.UUID](ctx, a.s.pool, `SELECT id FROM deskdb.app_databases ORDER BY slug`)
	if err != nil {
		return out, err
	}
	for _, id := range ids {
		d, err := a.read(ctx, a.s.pool, id)
		if kernel.AsNotFound(err) {
			continue // dropped meanwhile
		}
		if err != nil {
			return out, err
		}
		out.Databases = append(out.Databases, d)
	}
	if out.Extensions, err = a.Extensions(ctx); err != nil {
		return out, err
	}
	out.Endpoint, err = a.endpoint(ctx)
	return out, err
}

// Extensions lists what the owner of an app database may create in it: the
// trusted extensions of the server. pg_stat_statements, dblink and
// postgres_fdw are never offered.
func (a *AppDatabases) Extensions(ctx context.Context) ([]api.PostgresExtension, error) {
	rows, err := a.s.pool.Query(ctx, `
		SELECT e.name::text, v.version, COALESCE(e.comment, '')
		FROM pg_available_extensions e
		JOIN pg_available_extension_versions v ON v.name = e.name AND v.version = e.default_version
		WHERE v.trusted AND e.name NOT IN ('pg_stat_statements', 'dblink', 'postgres_fdw')
		ORDER BY 1`)
	if err != nil {
		return nil, fmt.Errorf("pgconn: list the extensions: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[api.PostgresExtension])
	if err != nil {
		return nil, fmt.Errorf("pgconn: list the extensions: %w", err)
	}
	return append([]api.PostgresExtension{}, out...), nil
}

func (a *AppDatabases) list(ctx context.Context, _ *auth.Empty, _ auth.Actor) (*appDatabaseList, error) {
	out, err := a.List(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &appDatabaseList{Body: out}, nil
}

// inTx runs a change in one transaction of the server.
func (a *AppDatabases) inTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	if err := pgx.BeginFunc(ctx, a.s.pool, fn); err != nil {
		return httpx.Err(err)
	}
	return nil
}

func (a *AppDatabases) secret(ctx context.Context, id uuid.UUID, password string) (*appDatabaseSecret, error) {
	d, err := a.read(ctx, a.s.pool, id)
	if err != nil {
		return nil, httpx.Err(err)
	}
	url, err := a.s.Logins.ConnectionURL(ctx, Login{Kind: KindApp, Role: d.Role, Database: d.Database}, password)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &appDatabaseSecret{Body: api.AppDatabaseSecret{Database: d, Password: password, ConnectionURL: url}}, nil
}

func (a *AppDatabases) answer(ctx context.Context, id uuid.UUID) (*appDatabaseOut, error) {
	d, err := a.read(ctx, a.s.pool, id)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &appDatabaseOut{Body: d}, nil
}

// minSizeLimit is the smallest size limit; an empty database is larger.
const minSizeLimit = 1 << 20

func sizeLimit(v int64) (*int64, error) {
	if v == 0 {
		return nil, nil
	}
	if v < minSizeLimit {
		return nil, &kernel.InvalidError{Reason: "Enter a size limit of at least 1 MB, or 0 for none.", Field: "sizeLimitBytes"}
	}
	return &v, nil
}

func (a *AppDatabases) create(ctx context.Context, in *createAppDatabaseInput, actor auth.Actor) (*appDatabaseSecret, error) {
	if err := auth.RequireRecent(actor); err != nil {
		return nil, httpx.Err(err)
	}
	database, err := DatabaseName(in.Body.Name)
	if err != nil {
		return nil, httpx.Err(&kernel.InvalidError{Reason: err.Error(), Field: "name"})
	}
	limit, err := sizeLimit(in.Body.SizeLimitBytes)
	if err != nil {
		return nil, httpx.Err(err)
	}
	maxN, err := a.s.Logins.settings.Int(ctx, KeyAppMax)
	if err != nil {
		return nil, httpx.Err(err)
	}
	id := kernel.NewID()
	var password string
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		// One at a time, so that two requests do not both take the last place.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('deskdb.app_databases', 0))`); err != nil {
			return err
		}
		var n int
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM deskdb.app_databases),
			EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, database).Scan(&n, &taken); err != nil {
			return err
		}
		if taken {
			return kernel.Conflict("The PostgreSQL server has a database with this name already.")
		}
		if maxN > 0 && int64(n) >= maxN {
			return kernel.Conflict(fmt.Sprintf("This instance may have %d app databases. Drop one, or raise the setting %s.", maxN, KeyAppMax))
		}
		l, pw, err := a.s.Logins.Create(ctx, tx, NewLogin{Kind: KindApp, Database: database})
		if err != nil {
			return err
		}
		password = pw
		if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.app_databases (id, slug, login_id, note, size_limit_bytes, created_by)
			VALUES ($1, $2, $3, $4, $5, $6)`, id, in.Body.Name, l.ID, in.Body.Note, limit, actor.UserID); err != nil {
			return fmt.Errorf("pgconn: record the app database: %w", err)
		}
		return recordApp(ctx, tx, audit.AppDatabaseCreate, &actor.UserID, id, in.Body.Name,
			map[string]any{"sizeLimitBytes": in.Body.SizeLimitBytes, "connectionLimit": l.ConnLimit})
	})
	if err != nil {
		return nil, err
	}
	return a.secret(ctx, id, password)
}

func (a *AppDatabases) update(ctx context.Context, in *updateAppDatabaseInput, actor auth.Actor) (*appDatabaseOut, error) {
	err := a.inTx(ctx, func(tx pgx.Tx) error {
		r, err := forAppChange(ctx, tx, in.ID)
		if err != nil {
			return err
		}
		l, err := a.s.Logins.Get(ctx, tx, r.LoginID)
		if err != nil {
			return err
		}
		limits := map[string]any{}
		if v := in.Body.SizeLimitBytes; v != nil {
			limit, err := sizeLimit(*v)
			if err != nil {
				return err
			}
			var old int64
			if r.Limit != nil {
				old = *r.Limit
			}
			if old != *v {
				limits["sizeLimitBytes"] = *v
				if _, err := tx.Exec(ctx, `UPDATE deskdb.app_databases SET size_limit_bytes = $2 WHERE id = $1`, in.ID, limit); err != nil {
					return err
				}
				// Read-only may end now, or begin.
				if _, err := a.job.Enqueue(ctx, tx, struct{}{}); err != nil {
					return err
				}
			}
		}
		if v := in.Body.ConnectionLimit; v != nil && *v != l.ConnLimit {
			limits["connectionLimit"] = *v
			if err := a.s.Logins.SetConnLimit(ctx, tx, r.LoginID, *v); err != nil {
				return err
			}
		}
		if v := in.Body.Note; v != nil && *v != r.Note {
			if _, err := tx.Exec(ctx, `UPDATE deskdb.app_databases SET note = $2 WHERE id = $1`, in.ID, *v); err != nil {
				return err
			}
			if len(limits) == 0 {
				return recordApp(ctx, tx, audit.AppDatabaseUpdate, &actor.UserID, in.ID, r.Slug, nil)
			}
		}
		if len(limits) == 0 {
			return nil
		}
		return recordApp(ctx, tx, audit.AppDatabaseLimitChange, &actor.UserID, in.ID, r.Slug, limits)
	})
	if err != nil {
		return nil, err
	}
	return a.answer(ctx, in.ID)
}

func (a *AppDatabases) rotate(ctx context.Context, in *appDatabaseInput, actor auth.Actor) (*appDatabaseSecret, error) {
	if err := auth.RequireRecent(actor); err != nil {
		return nil, httpx.Err(err)
	}
	var password string
	err := a.inTx(ctx, func(tx pgx.Tx) error {
		r, err := forAppChange(ctx, tx, in.ID)
		if err != nil {
			return err
		}
		if r.State == "disabled" {
			return kernel.Conflict("This database is to be deleted. Restore it first.")
		}
		if err := refuseMissing(ctx, tx, r.LoginID); err != nil {
			return err
		}
		if password, err = a.s.Logins.Rotate(ctx, tx, r.LoginID); err != nil {
			return err
		}
		l, err := a.s.Logins.Get(ctx, tx, r.LoginID)
		if err != nil {
			return err
		}
		// Restored while it had no password: it can be switched on now.
		if l.State == StateDisabled && l.DisabledReason == reasonToBeDeleted {
			if err := a.s.Logins.Enable(ctx, tx, r.LoginID); err != nil {
				return err
			}
		}
		return recordApp(ctx, tx, audit.AppDatabaseRotate, &actor.UserID, in.ID, r.Slug, nil)
	})
	if err != nil {
		return nil, err
	}
	return a.secret(ctx, in.ID, password)
}

func (a *AppDatabases) disable(ctx context.Context, in *appDatabaseInput, actor auth.Actor) (*appDatabaseOut, error) {
	if err := auth.RequireRecent(actor); err != nil {
		return nil, httpx.Err(err)
	}
	err := a.inTx(ctx, func(tx pgx.Tx) error {
		r, err := forAppChange(ctx, tx, in.ID)
		if err != nil || r.State == "disabled" {
			return err // asking again does not start the seven days again
		}
		if err := a.s.Logins.Disable(ctx, tx, r.LoginID, reasonToBeDeleted); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.app_databases SET state = 'disabled', disabled_at = now() WHERE id = $1`, in.ID); err != nil {
			return err
		}
		return recordApp(ctx, tx, audit.AppDatabaseDisable, &actor.UserID, in.ID, r.Slug, nil)
	})
	if err != nil {
		return nil, err
	}
	return a.answer(ctx, in.ID)
}

func (a *AppDatabases) restore(ctx context.Context, in *appDatabaseInput, actor auth.Actor) (*appDatabaseOut, error) {
	err := a.inTx(ctx, func(tx pgx.Tx) error {
		r, err := forAppChange(ctx, tx, in.ID)
		if err != nil {
			return err
		}
		l, err := a.s.Logins.Get(ctx, tx, r.LoginID)
		if err != nil {
			return err
		}
		off := l.State == StateDisabled || l.State == StateFailed
		if r.State == "active" && !off {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.app_databases SET state = 'active', disabled_at = NULL WHERE id = $1`, in.ID); err != nil {
			return err
		}
		// Without a password (after a restore of DeskDB) Rotate switches it on.
		waits := r.State == "disabled" && l.NeedsPassword
		if off && !waits {
			if err := refuseMissing(ctx, tx, r.LoginID); err != nil {
				return err
			}
			if err := a.s.Logins.Enable(ctx, tx, r.LoginID); err != nil {
				return err
			}
		}
		return recordApp(ctx, tx, audit.AppDatabaseRestore, &actor.UserID, in.ID, r.Slug, nil)
	})
	if err != nil {
		return nil, err
	}
	return a.answer(ctx, in.ID)
}

func (a *AppDatabases) dropNow(ctx context.Context, in *dropAppDatabaseInput, actor auth.Actor) (*appDatabaseOut, error) {
	if err := auth.RequireRecent(actor); err != nil {
		return nil, httpx.Err(err)
	}
	var out api.AppDatabase
	err := a.inTx(ctx, func(tx pgx.Tx) error {
		r, err := readApp(ctx, tx, in.ID, "FOR UPDATE")
		if err != nil {
			return err
		}
		if in.Body.ConfirmDatabase != "app_"+r.Slug {
			return &kernel.InvalidError{Reason: "Type the database's name, app_" + r.Slug + ", to drop it.", Field: "confirmDatabase"}
		}
		// Also for one whose last backup keeps failing.
		if in.Body.SkipBackup && !r.NoFinalBackup {
			if err := a.skipFinalBackup(ctx, tx, r); err != nil {
				return err
			}
			// A drop that waited was recorded with a last backup.
			if r.State == "dropping" {
				if err := recordApp(ctx, tx, audit.AppDatabaseDrop, &actor.UserID, in.ID, r.Slug,
					map[string]any{"finalBackup": false}); err != nil {
					return err
				}
			}
		}
		if r.State != "dropping" {
			if err := a.drop(ctx, tx, in.ID, r.LoginID, r.Slug, &actor.UserID, in.Body.SkipBackup); err != nil {
				return err
			}
		}
		out, err = a.read(ctx, tx, in.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &appDatabaseOut{Body: out}, nil
}
