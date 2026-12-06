// Package db owns the PostgreSQL connection and the schema migrations.
package db

import (
	"context"
	"crypto/tls"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/tlsseen"
)

// MinServerVersionNum is the oldest PostgreSQL this server runs on, as
// server_version_num reports it. Version 18 introduced uuidv7().
const MinServerVersionNum = 180000

// Querier reads rows. Both the pool and a transaction satisfy it, so a query
// helper can be used inside a transaction or on its own.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// Open creates the connection pool and verifies that the server is reachable
// and new enough. A size of 0 or less selects a small default.
func Open(ctx context.Context, url string, size int32) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("database url: %w", err)
	}
	if size < 1 {
		size = 5
	}
	cfg.MaxConns = size
	cfg.MinConns = 1
	if cfg.ConnConfig.RuntimeParams == nil {
		cfg.ConnConfig.RuntimeParams = map[string]string{}
	}
	cfg.ConnConfig.RuntimeParams["application_name"] = "deskdb"
	// No statement may run forever. Long-running work uses a connection of its
	// own and lifts the limit explicitly.
	cfg.ConnConfig.RuntimeParams["statement_timeout"] = "30000"
	cfg.ConnConfig.RuntimeParams["idle_in_transaction_session_timeout"] = "15000"
	cfg.ConnConfig.RuntimeParams["timezone"] = "UTC"

	watchTLS(cfg)
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create connection pool: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect to database: %w", err)
	}
	if err := CheckVersion(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}

// CheckVersion refuses to run on a PostgreSQL older than MinServerVersionNum.
func CheckVersion(ctx context.Context, db interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}) error {
	var raw string
	if err := db.QueryRow(ctx, "SHOW server_version_num").Scan(&raw); err != nil {
		return fmt.Errorf("read PostgreSQL version: %w", err)
	}
	num, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("unexpected PostgreSQL version %q", raw)
	}
	if num < MinServerVersionNum {
		return fmt.Errorf("PostgreSQL %d.%d is too old; version %d or newer is required",
			num/10000, num%10000/100, MinServerVersionNum/10000)
	}
	return nil
}

// watchTLS reports every connection of the pool to tlsseen (M5-S15): the key
// exchange group of a TLS link, or that the link is a Unix socket or plain
// TCP. When DESKDB_DATABASE_REQUIRE_HYBRID is on the handshake of a TLS link
// fails unless the group is a post-quantum hybrid; that check runs in
// VerifyConnection, so what the client offers is untouched. A link without TLS
// cannot satisfy the policy, so a connection that ends up without TLS is
// refused too (the pool's AfterConnect fails it) unless it is a Unix socket.
func watchTLS(cfg *pgxpool.Config) {
	host := cfg.ConnConfig.Host
	if cfg.ConnConfig.TLSConfig != nil {
		cfg.ConnConfig.TLSConfig = tlsseen.ConfigFor(tlsseen.ClassDatabase, host, cfg.ConnConfig.TLSConfig)
	}
	for _, f := range cfg.ConnConfig.Fallbacks {
		if f.TLSConfig != nil {
			f.TLSConfig = tlsseen.ConfigFor(tlsseen.ClassDatabase, host, f.TLSConfig)
		}
	}
	prev := cfg.AfterConnect
	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		nc := conn.PgConn().Conn()
		if _, ok := nc.(*tls.Conn); !ok && tlsseen.Default.Required(tlsseen.ClassDatabase) {
			if a := nc.RemoteAddr(); a == nil || a.Network() != "unix" {
				return &tlsseen.RequireError{Class: tlsseen.ClassDatabase, Destination: host, Group: "none (the connection is not encrypted)"}
			}
		}
		tlsseen.Default.Conn(tlsseen.ClassDatabase, host, nc)
		if prev != nil {
			return prev(ctx, conn)
		}
		return nil
	}
}
