package backup

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// serverLockKey is the advisory lock that a running server can hold in
// shared mode on a connection of its own (HoldServerLock). A restore takes it
// exclusively, which fails while any server holds it.
const serverLockKey int64 = 0x6465736B64623032

// ErrServerRunning means a DeskDB server is connected to the database. Stop
// it before restoring.
var ErrServerRunning = errors.New("a DeskDB server is running against this database; stop it before restoring")

// HoldServerLock marks the database as in use by a running server. Call the
// returned function at shutdown. The lock lives as long as the connection.
func HoldServerLock(ctx context.Context, pool *pgxpool.Pool) (release func(), err error) {
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig.Copy())
	if err != nil {
		return nil, fmt.Errorf("open server lock connection: %w", err)
	}
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock_shared($1)", serverLockKey); err != nil {
		_ = conn.Close(ctx)
		return nil, fmt.Errorf("take server lock: %w", err)
	}
	return func() { _ = conn.Close(context.WithoutCancel(ctx)) }, nil
}

// lockExclusive takes the restore side of the server lock on a connection of
// its own, or reports that a server holds it. The lock is released when the
// returned function closes the connection. pid is the backend of that
// connection.
func lockExclusive(ctx context.Context, pool *pgxpool.Pool) (release func(), pid uint32, err error) {
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig.Copy())
	if err != nil {
		return nil, 0, fmt.Errorf("open lock connection: %w", err)
	}
	var ok bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", serverLockKey).Scan(&ok); err != nil {
		_ = conn.Close(ctx)
		return nil, 0, fmt.Errorf("check for a running server: %w", err)
	}
	if !ok {
		_ = conn.Close(ctx)
		return nil, 0, ErrServerRunning
	}
	return func() { _ = conn.Close(context.WithoutCancel(ctx)) }, conn.PgConn().PID(), nil
}

// otherSessions counts the sessions that other DeskDB processes (a server,
// a migrate or setup command) have open on this database. A DeskDB process
// names its connections "deskdb". The sessions of this process, and any pid
// in extra, are not counted. Sessions of other roles are invisible to a role
// without pg_read_all_stats, which is why the advisory lock exists too.
func otherSessions(ctx context.Context, pool *pgxpool.Pool, extra ...uint32) (int, error) {
	own := make([]int32, 0, len(extra)+int(pool.Config().MaxConns))
	for _, p := range extra {
		own = append(own, int32(p)) //nolint:gosec // backend pids are small
	}
	var held []*pgxpool.Conn
	defer func() {
		for _, c := range held {
			c.Release()
		}
	}()
	for range pool.Config().MaxConns {
		c, err := pool.Acquire(ctx)
		if err != nil {
			return 0, fmt.Errorf("check for a running server: %w", err)
		}
		held = append(held, c)
		own = append(own, int32(c.Conn().PgConn().PID())) //nolint:gosec // backend pids are small
	}
	var n int
	err := held[0].QueryRow(ctx, `
		SELECT count(*) FROM pg_stat_activity
		WHERE datname = current_database() AND application_name = 'deskdb' AND pid <> ALL($1::int[])`, own).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("check for a running server: %w", err)
	}
	return n, nil
}

// ensureNoServer reports ErrServerRunning while another DeskDB process is
// connected to the database.
func ensureNoServer(ctx context.Context, pool *pgxpool.Pool, extra ...uint32) error {
	n, err := otherSessions(ctx, pool, extra...)
	if err != nil {
		return err
	}
	if n > 0 {
		return ErrServerRunning
	}
	return nil
}
