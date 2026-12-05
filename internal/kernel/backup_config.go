package kernel

import (
	"net/url"
	"strconv"
)

// BackupKeys are the environment variables of scheduled backups (#83,
// docs/BACKUP.md). Each overrides the admin panel's setting of the same
// meaning; the three secrets have no setting that shows them.
var BackupKeys = []string{
	"DESKDB_BACKUP_SCHEDULE", "DESKDB_BACKUP_TARGET", "DESKDB_BACKUP_DIR",
	"DESKDB_BACKUP_S3_BUCKET", "DESKDB_BACKUP_S3_ENDPOINT", "DESKDB_BACKUP_S3_REGION",
	"DESKDB_BACKUP_S3_PREFIX", "DESKDB_BACKUP_S3_ACCESS_KEY_ID", "DESKDB_BACKUP_S3_SECRET_ACCESS_KEY",
	"DESKDB_BACKUP_KEEP_LAST", "DESKDB_BACKUP_KEEP_DAILY", "DESKDB_BACKUP_KEEP_WEEKLY",
	"DESKDB_BACKUP_KEEP_MONTHLY", "DESKDB_BACKUP_ENCRYPTION", "DESKDB_BACKUP_PASSPHRASE",
}

// readBackupConfig keeps the backup variables that are set and checks the
// ones with a fixed shape. The schedule is checked when the app starts,
// because only the job queue knows its syntax.
func readBackupConfig(cfg *Config, get func(string) (string, bool), bad func(string, string)) {
	for _, key := range BackupKeys {
		v, ok := get(key)
		if !ok {
			continue
		}
		if cfg.Backup == nil {
			cfg.Backup = map[string]string{}
		}
		cfg.Backup[key] = v
		switch key {
		case "DESKDB_BACKUP_TARGET":
			if v != "local" && v != "s3" {
				bad(key, "must be local or s3")
			}
		case "DESKDB_BACKUP_ENCRYPTION":
			if v != "none" && v != "passphrase" && v != "instance_key" && v != "recovery_key" {
				bad(key, "must be recovery_key, passphrase, instance_key or none")
			}
		case "DESKDB_BACKUP_KEEP_LAST", "DESKDB_BACKUP_KEEP_DAILY", "DESKDB_BACKUP_KEEP_WEEKLY", "DESKDB_BACKUP_KEEP_MONTHLY":
			if n, err := strconv.Atoi(v); err != nil || n < 0 || n > 10000 {
				bad(key, "must be a number between 0 and 10000")
			}
		case "DESKDB_BACKUP_S3_ENDPOINT":
			if v == "" {
				continue
			}
			p, err := url.Parse(v)
			if err != nil || !p.IsAbs() || p.Host == "" ||
				(p.Scheme != "https" && p.Scheme != "http") || p.User != nil || p.RawQuery != "" || p.Fragment != "" {
				bad(key, "must be an HTTP or HTTPS URL without credentials or query parameters")
			}
		}
	}
}
