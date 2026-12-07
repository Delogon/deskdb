package destinations

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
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
