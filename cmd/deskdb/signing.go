package main

// M5-S15: the instance's hybrid signing key in the command line: signing the
// archives `deskdb backup` writes, and judging the signature of an archive
// that `deskdb restore` or `deskdb backup verify` reads.

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/pqsign"
	"github.com/Delogon/deskdb/internal/recovery"
	"github.com/Delogon/deskdb/internal/secrets"
)

// cliSigner returns the signer of the instance, or nil when it cannot sign
// (no secret key, a database from before the signing keys existed). The first
// call on a database makes the key, as the server does at start.
func cliSigner(ctx context.Context, cfg *kernel.Config, pool *pgxpool.Pool, log *slog.Logger) crypt.ArchiveSigner {
	keyring, err := secrets.LoadDefault(cfg.SecretKey, cfg.SecretKeyFile, cfg.DataDir)
	if err != nil || keyring == nil {
		return nil
	}
	var present bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('deskdb.signing_keys') IS NOT NULL`).Scan(&present); err != nil || !present {
		return nil
	}
	s := pqsign.NewStore(pool, keyring)
	if err := s.Ensure(ctx); err != nil {
		log.Warn("the archive is written without a signature: the signing key cannot be used", "error", err)
		return nil
	}
	return s
}

// kitSigningKeyIDs reads the signing key out of a recovery kit file: the ids
// of the keys an archive may be signed by. A kit written before signing
// existed has none (nil, no error).
func kitSigningKeyIDs(path string) ([]string, error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	kit, err := recovery.ParseKit(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if kit.SigningKey == "" {
		return nil, nil
	}
	pub, err := pqsign.ParsePublicKeys(kit.SigningKey)
	if err != nil {
		return nil, fmt.Errorf("%s: the signing key: %w", path, err)
	}
	return []string{pub.ID()}, nil
}

// trustedSigningKeys are the keys an archive may be signed by: the kit's, and
// without a kit with a signing key the ones of the database the command runs
// against. fromKit says the first kind.
func trustedSigningKeys(ctx context.Context, cfg *kernel.Config, kitFile string) (ids []string, fromKit bool, err error) {
	if ids, err := kitSigningKeyIDs(kitFile); err != nil || len(ids) > 0 {
		return ids, err == nil, err
	}
	pool, err := db.Open(ctx, cfg.AdminDatabaseURL(), 1)
	if err != nil {
		return nil, false, nil //nolint:nilerr // no database to compare with: the signature is checked for integrity only
	}
	defer pool.Close()
	return pqsign.KeyIDs(ctx, pool), false, nil
}
