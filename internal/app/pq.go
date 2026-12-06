package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/pqsign"
	"github.com/Delogon/deskdb/internal/settings"
	"github.com/Delogon/deskdb/internal/tlsseen"
)

// M5-S15: post-quantum status and policy. The recorder of the key exchange
// each outbound connection negotiated stores what it saw in the database; the
// require-hybrid settings are read, cached, during a handshake; and the
// instance's hybrid signing key signs backups and audit anchors.

// wirePostQuantum starts the recorder, applies the policy settings and
// installs the signer. It needs the settings store and the audit chain.
func (a *App) wirePostQuantum(opts Options, log *slog.Logger) error {
	ctx, cancel := context.WithCancel(context.Background())
	a.unsubscribe = append(a.unsubscribe, cancel)
	rec := tlsseen.Default
	rec.Start(ctx, tlsseen.PGStore{DB: opts.Pool}, log)
	for _, class := range tlsseen.Classes {
		if class == tlsseen.ClassDatabase {
			continue // DESKDB_DATABASE_REQUIRE_HYBRID, read before the pool opens
		}
		key := tlsseen.SettingKey(class)
		rec.SetRequire(class, func() bool {
			// A handshake must not wait on the database: the settings cache
			// answers, and a read that fails leaves the policy as it was.
			rctx, done := context.WithTimeout(context.Background(), 2*time.Second)
			defer done()
			on, err := a.Settings.Bool(rctx, key)
			return err == nil && on
		})
	}
	if opts.Secrets == nil {
		log.Warn("no secret key: backups and audit anchors are not signed")
		return nil
	}
	a.Signing = pqsign.NewStore(opts.Pool, opts.Secrets)
	if err := a.Signing.Ensure(context.Background()); err != nil {
		return err
	}
	a.AuditChain.SetSigner(a.Signing)
	return nil
}

// defineEncryptionSettings is called where the settings are defined.
func (a *App) defineEncryptionSettings() { settings.DefineEncryption(a.Settings) }

// signer is the archive signer, or an untyped nil without a signing key.
func (a *App) signer() backup.ArchiveSigner {
	if a.Signing == nil {
		return nil
	}
	return a.Signing
}

// trustedSigningKeys are the keys an archive of this instance may carry.
func (a *App) trustedSigningKeys(ctx context.Context) []string {
	if a.Signing == nil {
		return nil
	}
	return a.Signing.TrustedKeyIDs(ctx)
}
