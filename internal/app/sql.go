package app

import (
	"context"
	"time"

	"github.com/Delogon/deskdb/internal/mcp"
	"github.com/Delogon/deskdb/internal/sqlaccess"
)

// wireSQL builds read-only SQL for agents (docs/SQL.md): the views
// are dropped before a schema change that would break them and when a base
// is purged, the MCP tool deskdb_run_sql gets the service, and the setting
// of a base has its endpoints. Without
// DESKDB_SQL_DATABASE_URL the service exists and answers that SQL is not set
// up. It runs after wireMCP. The leases of an earlier run go, and the
// self-check runs, in startSQL.
func (a *App) wireSQL() {
	a.SQL = sqlaccess.New(sqlaccess.Options{
		Pool:     a.pool,
		URL:      a.cfg.SQLDatabaseURL,
		Profile:  a.cfg.Profile,
		Personal: a.Tables.Personal,
		MaxResponseBytes: func(ctx context.Context) int {
			n, err := a.Settings.Int(ctx, mcp.KeyMaxResponseBytes)
			if err != nil || n < 1 {
				return mcp.DefaultMaxResponseBytes
			}
			return int(n)
		},
		Log: a.log,
	})
	a.Tables.OnStorageChange(a.SQL.BeforeStorageChange)
	a.Bases.OnPurge(a.SQL.BeforePurge)
	if a.MCP != nil {
		a.MCP.SetSQL(a.SQL)
	}
	// The one deskdb_sql connection closes with the server.
	a.closers = append(a.closers, a.SQL.Close)
}

// startSQL forgets the leases of an earlier run and runs the self-check once,
// so that a role with more privileges than designed is reported at startup.
func (a *App) startSQL(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := a.SQL.Start(ctx); err != nil {
		a.log.Warn("sqlaccess: start", "err", err)
	}
}
