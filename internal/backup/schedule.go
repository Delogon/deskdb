package backup

// Scheduled backups (#83, docs/BACKUP.md): settings, the job that performs a
// run, retention, alerts and what the admin panel needs. The archive itself
// is the engine's; this file decides when, where and for how long.

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/recovery"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/settings"
)

// The settings of scheduled backups. Each can be forced by the environment
// variable beside it (kernel.BackupKeys).
const (
	KeySchedule    = "backup.schedule"
	KeyTarget      = "backup.target"
	KeyLocalDir    = "backup.local_dir"
	KeyS3Bucket    = "backup.s3_bucket"
	KeyS3Endpoint  = "backup.s3_endpoint"
	KeyS3Region    = "backup.s3_region"
	KeyS3Prefix    = "backup.s3_prefix"
	KeyKeepLast    = "backup.keep_last"
	KeyKeepDaily   = "backup.keep_daily"
	KeyKeepWeekly  = "backup.keep_weekly"
	KeyKeepMonthly = "backup.keep_monthly"
	KeyEncryption  = "backup.encryption"
)

// The sealed secrets, by name.
const (
	SecretS3AccessKeyID     = "s3_access_key_id"
	SecretS3SecretAccessKey = "s3_secret_access_key"
	SecretPassphrase        = "passphrase"
)

// Secrets lists the secret names.
var Secrets = []string{SecretS3AccessKeyID, SecretS3SecretAccessKey, SecretPassphrase}

// secretEnv is the variable that overrides each secret.
var secretEnv = map[string]string{
	SecretS3AccessKeyID:     "DESKDB_BACKUP_S3_ACCESS_KEY_ID",
	SecretS3SecretAccessKey: "DESKDB_BACKUP_S3_SECRET_ACCESS_KEY",
	SecretPassphrase:        "DESKDB_BACKUP_PASSPHRASE",
}

const (
	kindRun  = "backups.run"
	kindTick = "backups.tick"
	// MaxAttempts is how often a run is tried before admins are told.
	MaxAttempts = 3
	// archivePrefix starts the name of every archive this feature writes.
	archivePrefix = "deskdb-backup-"
)

var (
	bucketRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{1,62}$`)
	prefixRe = regexp.MustCompile(`^[A-Za-z0-9._/-]{0,200}$`)
)

func keepDef(key, env, desc string, def int64) settings.Def {
	return settings.Def{Key: key, Kind: settings.KindInt, Default: def, Min: 0, Max: 10000, Env: env, Description: desc}
}

// settingDefs declares the settings.
func settingDefs() []settings.Def {
	str := func(key, env, desc string, check func(string) error) settings.Def {
		d := settings.Def{Key: key, Kind: settings.KindString, Default: "", Env: env, Description: desc}
		if check != nil {
			d.Check = func(v any) (any, error) {
				s, _ := v.(string)
				return s, check(s)
			}
		}
		return d
	}
	defs := []settings.Def{
		str(KeySchedule, "DESKDB_BACKUP_SCHEDULE",
			"When to back up, as a cron expression in UTC or @daily. Not set: daily at a quiet local-night hour. Empty (or off in the environment): no scheduled backups.",
			func(s string) error {
				if s == "" {
					return nil
				}
				if _, err := jobs.ParseSchedule(s); err != nil {
					return kernel.Invalid("The schedule must be a cron expression of five fields, such as 15 3 * * *, or @daily, @weekly or @every 6h: " + err.Error())
				}
				return nil
			}),
		{Key: KeyTarget, Kind: settings.KindEnum, Default: targets.KindLocal, Choices: []string{targets.KindLocal, targets.KindS3},
			Env: "DESKDB_BACKUP_TARGET", Description: "Where archives go: a directory on the server (local) or an S3-compatible bucket (s3)."},
		str(KeyLocalDir, "DESKDB_BACKUP_DIR", "The directory for local archives. Empty: DESKDB_DATA_DIR/backups.",
			func(s string) error {
				if s != "" && !filepath.IsAbs(s) {
					return kernel.Invalid("The directory must be an absolute path.")
				}
				return nil
			}),
		str(KeyS3Bucket, "DESKDB_BACKUP_S3_BUCKET", "The bucket for S3 archives.", func(s string) error {
			if s != "" && !bucketRe.MatchString(s) {
				return kernel.Invalid("That is not a bucket name.")
			}
			return nil
		}),
		str(KeyS3Endpoint, "DESKDB_BACKUP_S3_ENDPOINT", "The S3 endpoint URL. Empty: AWS.", func(s string) error {
			if s == "" {
				return nil
			}
			p, err := url.Parse(s)
			if err != nil || !p.IsAbs() || p.Host == "" || (p.Scheme != "https" && p.Scheme != "http") ||
				p.User != nil || p.RawQuery != "" || p.Fragment != "" {
				return kernel.Invalid("The endpoint must be an HTTP or HTTPS URL without credentials or query parameters.")
			}
			if err := targets.CheckEndpointScheme(p); err != nil {
				return kernel.Invalid("The endpoint " + err.Error() + ".")
			}
			return nil
		}),
		str(KeyS3Region, "DESKDB_BACKUP_S3_REGION", "The S3 region.", nil),
		str(KeyS3Prefix, "DESKDB_BACKUP_S3_PREFIX", "A folder inside the bucket.", func(s string) error {
			if !prefixRe.MatchString(s) || strings.Contains(s, "..") {
				return kernel.Invalid("The prefix may contain letters, digits and . _ - /, and no ..")
			}
			return nil
		}),
		keepDef(KeyKeepLast, "DESKDB_BACKUP_KEEP_LAST", "Keep the newest this many archives.", 7),
		keepDef(KeyKeepDaily, "DESKDB_BACKUP_KEEP_DAILY", "Also keep the newest archive of each of the last this many days.", 7),
		keepDef(KeyKeepWeekly, "DESKDB_BACKUP_KEEP_WEEKLY", "Also keep the newest archive of each of the last this many weeks.", 4),
		keepDef(KeyKeepMonthly, "DESKDB_BACKUP_KEEP_MONTHLY", "Also keep the newest archive of each of the last this many months.", 0),
		{Key: KeyEncryption, Kind: settings.KindEnum, Default: crypt.EncryptionRecoveryKey,
			Choices: []string{crypt.EncryptionRecoveryKey, crypt.EncryptionPassphrase, crypt.EncryptionInstanceKey, crypt.EncryptionNone},
			Env:     "DESKDB_BACKUP_ENCRYPTION", Description: "Encrypt archives with the recovery key (the default), a passphrase or the instance's secret key, or not at all."},
	}
	// The backup settings are checked together (a target with its bucket and
	// keys, the encryption with its passphrase), so they are changed through
	// the Backups section only.
	for i := range defs {
		defs[i].Owner = "backups"
	}
	return defs
}

// DefineSettings declares the backup settings on the store.
func DefineSettings(s *settings.Store) {
	for _, d := range settingDefs() {
		s.Define(d)
	}
}

// Locks returns the settings the environment forces, from the DESKDB_BACKUP_*
// variables of the configuration. A value that does not fit its setting is an
// error, so a typo stops the server at start.
func Locks(env map[string]string) (map[string]settings.Lock, error) {
	locks := map[string]settings.Lock{}
	var errs []error
	for _, d := range settingDefs() {
		raw, ok := env[d.Env]
		if !ok {
			continue
		}
		// An empty variable counts as not set, so the way to switch scheduled
		// backups off by environment is the word "off" (M5-S04).
		if d.Key == KeySchedule && strings.EqualFold(strings.TrimSpace(raw), "off") {
			raw = ""
		}
		var v any = raw
		switch d.Kind {
		case settings.KindInt:
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || n < d.Min || n > d.Max {
				errs = append(errs, fmt.Errorf("%s: must be a number between %d and %d", d.Env, d.Min, d.Max))
				continue
			}
			v = n
		case settings.KindEnum:
			ok := false
			for _, c := range d.Choices {
				ok = ok || c == raw
			}
			if !ok {
				errs = append(errs, fmt.Errorf("%s: must be one of %s", d.Env, strings.Join(d.Choices, ", ")))
				continue
			}
		}
		if d.Check != nil {
			checked, err := d.Check(v)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", d.Env, err))
				continue
			}
			v = checked
		}
		locks[d.Key] = settings.Lock{Env: d.Env, Value: v}
	}
	return locks, errors.Join(errs...)
}

// Recorder is told how runs end; internal/metrics implements it.
type Recorder interface {
	RecordBackupSuccess(at time.Time, sizeBytes int64)
	RecordBackupFailure()
}

// SchedulerOptions are what NewScheduler needs.
type SchedulerOptions struct {
	Pool     *pgxpool.Pool
	Engine   *Engine
	Queue    *jobs.Queue
	Settings *settings.Store
	Secrets  *secrets.Keyring
	// Alerts raises "backup.failed" and pings the heartbeat URL (M5-S05).
	// Nil: failures are logged and counted only.
	Alerts alerts.Sink
	// Env is Config.Backup: the DESKDB_BACKUP_* variables that were set.
	Env     map[string]string
	DataDir string
	Metrics Recorder
	Log     *slog.Logger
	// Check reads archives back after every backup and runs the weekly
	// restore drill (M5-S06). Nil: no verification.
	Check *Checker
	// PartSize is the S3 multipart part size; zero means 16 MiB. Tests use a
	// small one.
	PartSize int
	// Now is the clock; zero means time.Now.
	Now func() time.Time
	// Location is the server time zone, from which the default schedule's
	// quiet hour is derived; nil means time.Local.
	Location *time.Location
}

// Scheduler runs backups on a schedule and on demand.
type Scheduler struct {
	o       SchedulerOptions
	run     jobs.Kind[runArgs]
	tick    jobs.Kind[struct{}]
	drill   jobs.Kind[struct{}] // M5-S06
	signing [32]byte
	log     *slog.Logger
}

type runArgs struct {
	RunID uuid.UUID `json:"runId"`
}

// NewScheduler declares the settings if the caller has not, registers the job
// kinds and the one-minute tick that starts scheduled runs. Call it before the
// queue starts.
func NewScheduler(o SchedulerOptions) (*Scheduler, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	s := &Scheduler{o: o, log: o.Log}
	if _, err := rand.Read(s.signing[:]); err != nil {
		return nil, fmt.Errorf("backup: random: %w", err)
	}
	DefineSettings(o.Settings)
	s.run = jobs.Register(o.Queue, kindRun, jobs.KindOptions{
		MaxAttempts: MaxAttempts, Timeout: 12 * time.Hour, Backoff: 2 * time.Minute, MaxBackoff: 10 * time.Minute,
		MaxConcurrent: 1, PausesHeavy: true, ReadOnly: jobs.ReadOnlyBackup,
	}, s.runJob)
	s.tick = jobs.Register(o.Queue, kindTick, jobs.KindOptions{MaxAttempts: 1, Timeout: time.Minute, Priority: 10, ReadOnly: jobs.ReadOnlyBackup},
		func(ctx context.Context, _ jobs.Job[struct{}]) error { return s.Tick(ctx) })
	if err := s.tick.Every("backups-tick", "@every 1m", struct{}{}); err != nil {
		return nil, err
	}
	if o.Check != nil { // M5-S06
		if err := s.registerVerify(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// SetPartSize changes the size of S3 multipart parts. Tests use small ones to
// exercise a multipart upload with a small archive.
func (s *Scheduler) SetPartSize(n int) { s.o.PartSize = n }

// Config is the backup configuration in effect.
type Config struct {
	Schedule   string
	Target     string
	LocalDir   string // the directory in effect, never empty
	S3         targets.S3Config
	Retention  Retention
	Encryption string
}

func (s *Scheduler) defaultDir() string { return filepath.Join(s.o.DataDir, "backups") }

// DefaultDir is where local archives go while no directory is set.
func (s *Scheduler) DefaultDir() string { return s.defaultDir() }

// Config reads the settings.
func (s *Scheduler) Config(ctx context.Context) (Config, error) {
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
		c.Schedule, _, err = s.effectiveSchedule(ctx)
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
		c.LocalDir = s.defaultDir()
	}
	c.S3.PartSize = s.o.PartSize
	return c, nil
}

func secretContext(name string) string { return "deskdb.backup_secret." + name }

// Secret returns a secret: the environment's when set, else the stored one.
// The second result says whether it is set at all, and the third whether the
// environment sets it.
func (s *Scheduler) Secret(ctx context.Context, name string) (value string, set, fromEnv bool, err error) {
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
func (s *Scheduler) CanStoreSecrets() bool { return s.o.Secrets != nil && s.o.Secrets.Version() != 0 }

// SetSecret seals and stores a secret, or removes it when value is empty. The
// change is recorded in the audit log (never the value).
func (s *Scheduler) SetSecret(ctx context.Context, actor uuid.UUID, name, value string) error {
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

// keySource is what encrypts new archives under cfg.
func (s *Scheduler) keySource(ctx context.Context, cfg Config) (crypt.KeySource, error) {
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

// target builds the target of cfg. It makes no request.
func (s *Scheduler) target(ctx context.Context, cfg Config) (targets.Target, error) {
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

// archiveName names an archive: time and run keep it unique and sortable.
func archiveName(at time.Time, id uuid.UUID, encrypted bool) string {
	name := archivePrefix + at.UTC().Format("20060102T150405Z") + "-" + id.String()[:8] + ".tar.gz"
	if encrypted {
		name += ".enc"
	}
	return name
}
