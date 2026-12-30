package pgconn

// PC07: the outside connection limits together must fit into what
// max_connections leaves after DeskDB's own needs. Otherwise the sessions of
// programs could keep DeskDB itself out.

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/kernel"
)

// ownConnections are the sessions DeskDB opens beside its two pools: the
// server lock, a read-only SQL query and the dump of a backup.
const ownConnections = 3

// Budget is how max_connections is shared.
type Budget struct {
	// Max is max_connections.
	Max int
	// Server and Maintain are the two processes' pools, Own the sessions
	// beside them, Reserved those PostgreSQL keeps for superusers and
	// pg_use_reserved_connections.
	Server, Maintain, Own, Reserved int
	// Used is the sum of the limits of the logins that are or will be open.
	Used int
}

// Needed is what DeskDB and PostgreSQL keep for themselves. Replication
// connections are not part of it: they have max_wal_senders of their own.
func (b Budget) Needed() int { return b.Server + b.Maintain + b.Own + b.Reserved }

// Room is how many outside sessions fit in total.
func (b Budget) Room() int { return max(0, b.Max-b.Needed()) }

// refuse returns the refusal when add more outside sessions do not fit.
func (b Budget) refuse(add int) error {
	if add <= 0 || b.Used+add <= b.Room() {
		return nil
	}
	return kernel.Conflict(fmt.Sprintf(
		"PostgreSQL has no room for %d more connections. max_connections is %d. DeskDB needs %d of them "+
			"(server %d, maintenance %d, other %d, reserved %d), so outside connections may have %d together, "+
			"and %d are given out already. Raise max_connections, or lower or remove another connection.",
		add, b.Max, b.Needed(), b.Server, b.Maintain, b.Own, b.Reserved, b.Room(), b.Used))
}

// reserve refuses when add more outside sessions do not fit. It holds a lock
// until tx ends, so that two requests do not both take the last places. A
// login that is changed must be counted in neither Used nor add twice: pass
// the increase.
func (s *Logins) reserve(ctx context.Context, tx pgx.Tx, add int) error {
	if add <= 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('deskdb.pgconn_budget', 0))`); err != nil {
		return fmt.Errorf("pgconn: count the connections: %w", err)
	}
	b := Budget{Server: int(s.pool.Config().MaxConns), Maintain: kernel.MaintainPoolSize, Own: ownConnections}
	if err := tx.QueryRow(ctx, `
		SELECT current_setting('max_connections')::int,
		       current_setting('superuser_reserved_connections')::int
		         + COALESCE(current_setting('reserved_connections', true)::int, 0),
		       (SELECT COALESCE(sum(conn_limit), 0) FROM deskdb.pg_logins WHERE state IN ('pending', 'active'))`).
		Scan(&b.Max, &b.Reserved, &b.Used); err != nil {
		return fmt.Errorf("pgconn: count the connections: %w", err)
	}
	return b.refuse(add)
}
