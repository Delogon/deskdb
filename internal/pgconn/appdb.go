package pgconn

// PC04: app databases. An app database is a KindApp login plus a row of
// deskdb.app_databases. The server writes what the admin wants
// (appdb_http.go); maintain creates and drops the database (this file, the
// Provisioner of KindApp) and measures it (appdb_health.go).

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/pgconn/hba"
)

// KindAppDB is the job that looks after app databases: deletions that are
// due, sizes, and the include file of pg_hba.conf. Only maintain claims it.
const KindAppDB = "pgconn.appdb"

const (
	appSchedule = "pgconn-appdb"
	appSpec     = "@every 5m"
	// appKeep is how long a database that is to be deleted is kept.
	appKeep = 7 * 24 * time.Hour
)

// appTimeouts are the database defaults of a new app database, those of
// DeskDB's own database (docs/UPGRADING.md). Its owner may change them.
var appTimeouts = [][2]string{
	{"statement_timeout", "10min"},
	{"lock_timeout", "1min"},
	{"idle_in_transaction_session_timeout", "5min"},
}

// AppBackups stores and reads the archives of app databases
// (backupops.AppArchives). The methods that write run in maintain.
type AppBackups interface {
	// FinalBackup stores an archive of one database that is about to be
	// dropped. An error keeps the database, and it is tried again.
	FinalBackup(ctx context.Context, database string) error
	// AppArchives lists the archives that hold the database and are still
	// stored, the newest first.
	AppArchives(ctx context.Context, database string) ([]api.AppDatabaseArchive, error)
	// RestoreApp puts the database of an archive in the place of the one on
	// the server.
	RestoreApp(ctx context.Context, archive uuid.UUID, database string) error
}

// AppDatabases is the app databases of an instance, in both processes.
type AppDatabases struct {
	s   *Service
	log *slog.Logger
	job jobs.Kind[struct{}]
	hba *hba.File // nil without DESKDB_PGCONN_HBA_FILE

	// PC05 (appdb_backup.go)
	backups  AppBackups
	apps     *Apps
	final    jobs.Kind[applyArgs]
	restored jobs.Kind[restoreArgs]

	// PortPublished and CAFile say what the install set up for the network
	// endpoint (DESKDB_POSTGRES_PORT, DESKDB_POSTGRES_CA_FILE).
	PortPublished bool
	CAFile        string

	// hbaLoaded is the include file that this process last had PostgreSQL
	// load, so that the check does not reload every five minutes.
	hbaMu     sync.Mutex
	hbaLoaded []byte

	diskMu      sync.Mutex
	diskLow     bool
	diskWritten time.Time
}

// NewAppDatabases registers the provisioner of KindApp and the job, so call
// it before the queue starts. hbaFile is DESKDB_PGCONN_HBA_FILE, or empty.
func NewAppDatabases(s *Service, queue *jobs.Queue, hbaFile string) (*AppDatabases, error) {
	a := &AppDatabases{s: s, log: s.Manager.log}
	if hbaFile != "" {
		a.hba = &hba.File{Path: hbaFile, DataDB: s.pool.Config().ConnConfig.Database}
	}
	// It goes on while the disk guard has the instance read-only: that is
	// when it has to make the app databases read-only.
	a.job = jobs.Register(queue, KindAppDB, jobs.KindOptions{
		MaxAttempts: 1, Timeout: 5 * time.Minute, MaxConcurrent: 1, ReadOnly: jobs.ReadOnlyKeep,
	}, a.run)
	if err := a.job.Every(appSchedule, appSpec, struct{}{}); err != nil {
		return nil, err
	}
	a.registerBackups(queue)
	s.RegisterProvisioner(KindApp, a)
	return a, nil
}

// Start queues a run now, for the start of the maintenance process.
func (a *AppDatabases) Start(ctx context.Context) error {
	_, err := a.job.Enqueue(ctx, a.s.pool, struct{}{})
	return err
}

// databaseOwner returns the role that owns a database, or "" when there is no
// database of that name.
func databaseOwner(ctx context.Context, owner *pgxpool.Pool, name string) (string, error) {
	var role string
	err := owner.QueryRow(ctx, `SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname = $1`, name).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("pgconn: look for the database: %w", err)
	}
	return role, nil
}

// Provision implements Provisioner: it leaves the database l.Database, owned
// by the login and closed to everybody else.
func (a *AppDatabases) Provision(ctx context.Context, owner *pgxpool.Pool, l Login) error {
	have, err := databaseOwner(ctx, owner, l.Database)
	if err != nil {
		return err
	}
	if have != "" && have != l.Role {
		return jobs.Permanent(fmt.Errorf("pgconn: there is a database %s already, which the login does not own", l.Database))
	}
	if have == "" {
		// Never an empty one in the place of one with data.
		if missing, err := missingDatabase(ctx, owner, l.ID); err != nil {
			return err
		} else if missing {
			return jobs.Permanent(fmt.Errorf("pgconn: the database %s was made before and is not on the server; restore it from a backup, or start with an empty one", l.Database))
		}
	}
	d, role := sqlbuilder.Ident(l.Database), sqlbuilder.Ident(l.Role)
	err = AsLogin(ctx, owner, l, func(ctx context.Context, conn *pgx.Conn) error {
		if have == "" {
			// template0: nothing that somebody added to template1 comes along,
			// and a session on template1 does not block it.
			if _, err := conn.Exec(ctx, "CREATE DATABASE "+d+" OWNER "+role+" TEMPLATE template0"); err != nil {
				return fmt.Errorf("pgconn: create the database: %w", err)
			}
		}
		var open bool
		var set []string
		if err := conn.QueryRow(ctx, `
			SELECT has_database_privilege('public', d.oid, 'CONNECT, TEMPORARY, CREATE'),
			       COALESCE((SELECT array_agg(split_part(c, '=', 1)) FROM pg_db_role_setting s, unnest(s.setconfig) c
			                 WHERE s.setdatabase = d.oid AND s.setrole = 0), '{}')
			FROM pg_database d WHERE d.datname = $1`, l.Database).Scan(&open, &set); err != nil {
			return fmt.Errorf("pgconn: read the database: %w", err)
		}
		if open {
			if _, err := conn.Exec(ctx, "REVOKE ALL ON DATABASE "+d+" FROM PUBLIC"); err != nil {
				return fmt.Errorf("pgconn: close the database: %w", err)
			}
		}
		for _, kv := range appTimeouts {
			if slices.Contains(set, kv[0]) {
				continue
			}
			if _, err := conn.Exec(ctx, "ALTER DATABASE "+d+" SET "+kv[0]+" = "+sqlbuilder.Literal(kv[1])); err != nil {
				return fmt.Errorf("pgconn: set %s: %w", kv[0], err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if _, err := owner.Exec(ctx, `UPDATE deskdb.app_databases SET provisioned_at = COALESCE(provisioned_at, now()) WHERE login_id = $1`, l.ID); err != nil {
		return fmt.Errorf("pgconn: record the database: %w", err)
	}
	// The line of pg_hba.conf that lets the program in.
	return a.syncHBA(ctx, owner, false)
}

// Deprovision implements Provisioner: it takes the line out of pg_hba.conf,
// has the database backed up and drops it. A database that the login does not own
// is left alone.
func (a *AppDatabases) Deprovision(ctx context.Context, owner *pgxpool.Pool, l Login) error {
	if err := a.syncHBA(ctx, owner, false); err != nil {
		// A line for a database that is gone lets nobody in.
		a.log.Warn("pgconn: the include file of pg_hba.conf could not be written", "err", err)
	}
	have, err := databaseOwner(ctx, owner, l.Database)
	if err != nil || have != l.Role {
		return err
	}
	if waits, err := a.awaitBackup(ctx, l); err != nil {
		return err
	} else if waits {
		return errAwaitsBackup
	}
	// A backup that is at work in it ends: nobody else may end its session.
	if err := a.s.Manager.withConn(ctx, func(conn *pgx.Conn) error { return a.s.Manager.endTempSessions(ctx, conn, l.Database) }); err != nil {
		return err
	}
	return AsLogin(ctx, owner, l, func(ctx context.Context, conn *pgx.Conn) error {
		if _, err := conn.Exec(ctx, "DROP DATABASE "+sqlbuilder.Ident(l.Database)+" WITH (FORCE)"); err != nil {
			return fmt.Errorf("pgconn: drop the database: %w", err)
		}
		return nil
	})
}

// syncHBA writes the include file of pg_hba.conf, a line for every app login
// that is not being dropped, and has PostgreSQL load it. Without a file it
// does nothing. With ifChanged it also does nothing while the file is what
// this process last had loaded.
func (a *AppDatabases) syncHBA(ctx context.Context, owner *pgxpool.Pool, ifChanged bool) error {
	if a.hba == nil {
		return nil
	}
	a.hbaMu.Lock()
	defer a.hbaMu.Unlock()
	apps, err := hbaEntries(ctx, owner)
	if err != nil {
		return err
	}
	content, err := hba.Render(a.hba.DataDB, apps)
	if err != nil {
		return err
	}
	if ifChanged && bytes.Equal(content, a.hbaLoaded) {
		if have, err := os.ReadFile(a.hba.Path); err == nil && bytes.Equal(have, content) {
			return nil
		}
	}
	a.hbaLoaded = nil
	if err := a.hba.Sync(ctx, owner, func(context.Context) ([]hba.AppDatabase, error) { return apps, nil }); err != nil {
		return err
	}
	a.hbaLoaded = content
	return nil
}

// hbaEntries are the app logins that get a line. A row that this package did
// not write gets none.
func hbaEntries(ctx context.Context, owner *pgxpool.Pool) ([]hba.AppDatabase, error) {
	rows, err := owner.Query(ctx, `
		SELECT database_name, role_name FROM deskdb.pg_logins WHERE kind = 'app' AND state <> 'dropping'`)
	if err != nil {
		return nil, fmt.Errorf("pgconn: list the app logins: %w", err)
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[hba.AppDatabase])
	if err != nil {
		return nil, fmt.Errorf("pgconn: list the app logins: %w", err)
	}
	out := all[:0]
	for _, d := range all {
		if k, ok := KindOfRole(d.Role); ok && k == KindApp && ValidDatabase(d.Database) {
			out = append(out, d)
		}
	}
	return out, nil
}
