package destinations

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/recovery"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/settings"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Where archives and PITR objects go, and with which key (#83, M5-S07,
// M5-S12): the backup settings and their environment locks, the sealed
// secrets, the further targets in deskdb.backup_targets and the PITR target
// layout. The scheduler, PITR, the commands and the scorecard read them
// through one Store.

// Options are what New needs.
type Options struct {
	Pool *pgxpool.Pool
	// Settings must have the backup settings defined (DefineSettings).
	Settings *settings.Store
	// Secrets opens and seals the stored credentials. Nil: none can be
	// opened or stored.
	Secrets *secrets.Keyring
	// Env is Config.Backup: the DESKDB_BACKUP_* variables that were set.
	Env     map[string]string
	DataDir string
	// PartSize is the S3 multipart part size; zero means 16 MiB.
	PartSize int
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Location is the server time zone, from which the default schedule's
	// quiet hour is derived; nil means time.Local.
	Location *time.Location
}

// Store reads and changes where backups go.
type Store struct {
	o Options
}

// New returns the store. It makes no query.
func New(o Options) *Store {
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Store{o: o}
}

// SetPartSize changes the size of S3 multipart parts. Tests use small ones to
// exercise a multipart upload with a small archive.
func (s *Store) SetPartSize(n int) { s.o.PartSize = n }

// Config is the backup configuration in effect.
type Config struct {
	Schedule   string
	Target     string
	LocalDir   string // the directory in effect, never empty
	S3         targets.S3Config
	Retention  Retention
	Encryption string
}

// DefaultDir is where local archives go while no directory is set.
func (s *Store) DefaultDir() string { return filepath.Join(s.o.DataDir, "backups") }

// Config reads the settings.
func (s *Store) Config(ctx context.Context) (Config, error) {
	var c Config
	var err error
	str := func(key string, dst *string) {
		if err == nil {
			*dst, err = s.o.Settings.String(ctx, key)
		}
	}
	num := func(key string, dst *int) {
		if err == nil {
			var n int64
			n, err = s.o.Settings.Int(ctx, key)
			*dst = int(n)
		}
	}
	if err == nil {
		c.Schedule, _, err = s.EffectiveSchedule(ctx)
	}
	str(KeyTarget, &c.Target)
	str(KeyLocalDir, &c.LocalDir)
	str(KeyS3Bucket, &c.S3.Bucket)
	str(KeyS3Endpoint, &c.S3.Endpoint)
	str(KeyS3Region, &c.S3.Region)
	str(KeyS3Prefix, &c.S3.Prefix)
	str(KeyEncryption, &c.Encryption)
	num(KeyKeepLast, &c.Retention.Last)
	num(KeyKeepDaily, &c.Retention.Daily)
	num(KeyKeepWeekly, &c.Retention.Weekly)
	num(KeyKeepMonthly, &c.Retention.Monthly)
	if err != nil {
		return Config{}, err
	}
	if c.LocalDir == "" {
		c.LocalDir = s.DefaultDir()
	}
	c.S3.PartSize = s.o.PartSize
	return c, nil
}

func secretContext(name string) string { return "deskdb.backup_secret." + name }

// Secret returns a secret: the environment's when set, else the stored one.
// The second result says whether it is set at all, and the third whether the
// environment sets it.
func (s *Store) Secret(ctx context.Context, name string) (value string, set, fromEnv bool, err error) {
	if v, ok := s.o.Env[secretEnv[name]]; ok && v != "" {
		return v, true, true, nil
	}
	var sealed []byte
	err = s.o.Pool.QueryRow(ctx, `SELECT value FROM deskdb.backup_secrets WHERE name = $1`, name).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, false, nil
	}
	if err != nil {
		return "", false, false, fmt.Errorf("backup: read secret %s: %w", name, err)
	}
	plain, err := s.o.Secrets.Open(sealed, secretContext(name))
	if err != nil {
		return "", false, false, fmt.Errorf("backup: open secret %s: %w", name, err)
	}
	return string(plain), true, false, nil
}

// SecretEnv is the variable that sets a secret.
func SecretEnv(name string) string { return secretEnv[name] }

// CanStoreSecrets is false when the server has no secret key.
func (s *Store) CanStoreSecrets() bool { return s.o.Secrets != nil && s.o.Secrets.Version() != 0 }

// SetSecret seals and stores a secret, or removes it when value is empty. The
// change is recorded in the audit log (never the value).
func (s *Store) SetSecret(ctx context.Context, actor uuid.UUID, name, value string) error {
	if _, ok := secretEnv[name]; !ok {
		return kernel.Invalid("unknown secret " + name)
	}
	if v, ok := s.o.Env[secretEnv[name]]; ok && v != "" {
		return kernel.Conflict(secretEnv[name] + " is set by the environment and cannot be changed here.")
	}
	var sealed []byte
	if value != "" {
		var err error
		if sealed, err = s.o.Secrets.Seal([]byte(value), secretContext(name)); err != nil {
			if errors.Is(err, secrets.ErrNoKey) {
				return kernel.Conflict("A secret can only be stored with a secret key on the server: set DESKDB_SECRET_KEY.")
			}
			return err
		}
	}
	return pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
		if value == "" {
			if _, err := tx.Exec(ctx, `DELETE FROM deskdb.backup_secrets WHERE name = $1`, name); err != nil {
				return fmt.Errorf("backup: remove secret: %w", err)
			}
		} else if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.backup_secrets (name, value, updated_by) VALUES ($1, $2, $3)
			ON CONFLICT (name) DO UPDATE SET value = $2, updated_by = $3, updated_at = now()`,
			name, sealed, actor); err != nil {
			return fmt.Errorf("backup: store secret: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			ActorID: &actor, Action: audit.AdminBackupSecretUpdate, ObjectType: "setting", ObjectID: "backup." + name,
			Details: map[string]any{"name": name, "cleared": value == ""},
		})
	})
}

// KeySource is what encrypts new archives under cfg.
func (s *Store) KeySource(ctx context.Context, cfg Config) (crypt.KeySource, error) {
	switch cfg.Encryption {
	case crypt.EncryptionPassphrase:
		p, set, _, err := s.Secret(ctx, SecretPassphrase)
		if err != nil {
			return crypt.KeySource{}, err
		}
		if !set {
			return crypt.KeySource{}, kernel.Conflict("Archives are set to be encrypted with a passphrase, but no passphrase is stored.")
		}
		return crypt.KeySource{Passphrase: p}, nil
	case crypt.EncryptionRecoveryKey:
		if !s.CanStoreSecrets() {
			return crypt.KeySource{}, kernel.Conflict("Archives are set to be encrypted with the recovery key, but the server has no secret key to open it with: set DESKDB_SECRET_KEY.")
		}
		rk, err := recovery.Ensure(ctx, s.o.Pool, s.o.Secrets)
		if err != nil {
			return crypt.KeySource{}, fmt.Errorf("backup: the recovery key: %w", err)
		}
		return crypt.KeySource{RecoveryKeys: []*recovery.Key{rk}}, nil
	case crypt.EncryptionInstanceKey:
		if !s.CanStoreSecrets() {
			return crypt.KeySource{}, kernel.Conflict("Archives are set to be encrypted with the instance's secret key, but the server has none: set DESKDB_SECRET_KEY.")
		}
		return crypt.KeySource{Keyring: s.o.Secrets}, nil
	}
	return crypt.KeySource{}, nil
}

// Target builds the primary target of cfg. It makes no request.
func (s *Store) Target(ctx context.Context, cfg Config) (targets.Target, error) {
	if cfg.Target == targets.KindS3 {
		if cfg.S3.Bucket == "" {
			return nil, kernel.Conflict("No S3 bucket is set for backups.")
		}
		c := cfg.S3
		var err error
		if c.AccessKeyID, _, _, err = s.Secret(ctx, SecretS3AccessKeyID); err != nil {
			return nil, err
		}
		if c.SecretAccessKey, _, _, err = s.Secret(ctx, SecretS3SecretAccessKey); err != nil {
			return nil, err
		}
		if (c.AccessKeyID == "") != (c.SecretAccessKey == "") {
			return nil, kernel.Conflict("The S3 access key id and secret access key must be set together.")
		}
		return targets.NewS3(ctx, c)
	}
	return &targets.Local{Dir: cfg.LocalDir}, nil
}

// ReadKeys is every key that can open an archive of this instance: the
// header of an archive says which one it needs.
func (s *Store) ReadKeys(ctx context.Context) crypt.KeySource {
	var ks crypt.KeySource
	if p, set, _, err := s.Secret(ctx, SecretPassphrase); err == nil && set {
		ks.Passphrase = p
	}
	if s.CanStoreSecrets() {
		ks.Keyring = s.o.Secrets
		if keys, err := recovery.All(ctx, s.o.Pool, s.o.Secrets); err == nil {
			ks.RecoveryKeys = keys
		}
	}
	return ks
}
