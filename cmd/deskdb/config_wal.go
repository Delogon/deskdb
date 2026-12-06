package main

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/kernel"
)

// walCompressionFor resolves the --wal-compression flag of `deskdb config
// --postgres`. "auto" asks the server in DESKDB_DATABASE_URL which methods its
// build supports (zstd, lz4 and pglz are compile-time options) and takes the
// best; when no server can be reached, as in the all-in-one entrypoint before
// PostgreSQL has started, it uses the always-valid "on" (pglz) and says so on
// stderr. An explicit value is used as given.
func walCompressionFor(ctx context.Context, mode, databaseURL string, stderr io.Writer) (string, error) {
	if mode != "auto" {
		if !kernel.ValidWALCompression(mode) {
			return "", fmt.Errorf("config: --wal-compression must be auto, on, off, pglz, lz4 or zstd, not %q", mode)
		}
		return mode, nil
	}
	vals, err := serverWALCompressionValues(ctx, databaseURL)
	if err != nil {
		_ = err // the cause is only a connection problem; the message above says what to do
		_, _ = fmt.Fprintf(stderr, "config: the server in DESKDB_DATABASE_URL cannot be asked which wal_compression "+
			"methods it supports (not reachable); using %q. Pass --wal-compression=zstd|lz4|pglz to choose.\n",
			kernel.WALCompressionFallback)
		return kernel.WALCompressionFallback, nil
	}
	return kernel.BestWALCompression(vals), nil
}

func serverWALCompressionValues(ctx context.Context, databaseURL string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	conn, err := db.Connect(ctx, databaseURL)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	var vals []string
	if err := conn.QueryRow(ctx, `SELECT enumvals FROM pg_settings WHERE name = 'wal_compression'`).Scan(&vals); err != nil {
		return nil, err
	}
	return vals, nil
}
