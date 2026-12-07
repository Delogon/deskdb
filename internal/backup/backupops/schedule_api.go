package backupops

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/kernel"
)

// BackupSettings is the backup form as the admin panel shows it. Secrets are never
// in it: only whether each is set.
type BackupSettings struct {
	Schedule             string `json:"schedule" doc:"A cron expression in UTC, @daily or @every 6h. Empty: no scheduled backups. While none was ever saved, this is the default schedule."`
	Target               string `json:"target" enum:"local,s3"`
	LocalDir             string `json:"localDir" doc:"Absolute path of the directory for local archives. Empty: DESKDB_DATA_DIR/backups."`
	S3Bucket             string `json:"s3Bucket"`
	S3Endpoint           string `json:"s3Endpoint" doc:"Empty for AWS."`
	S3Region             string `json:"s3Region"`
	S3Prefix             string `json:"s3Prefix"`
	KeepLast             int    `json:"keepLast" minimum:"0" maximum:"10000"`
	KeepDaily            int    `json:"keepDaily" minimum:"0" maximum:"10000"`
	KeepWeekly           int    `json:"keepWeekly" minimum:"0" maximum:"10000"`
	KeepMonthly          int    `json:"keepMonthly" minimum:"0" maximum:"10000"`
	Encryption           string `json:"encryption" enum:"recovery_key,passphrase,instance_key,none"`
	S3AccessKeyIDSet     bool   `json:"s3AccessKeyIdSet"`
	S3SecretAccessKeySet bool   `json:"s3SecretAccessKeySet"`
	PassphraseSet        bool   `json:"passphraseSet"`
}

// BackupOverview is everything the Backups section shows.
type BackupOverview struct {
	Settings BackupSettings `json:"settings"`
	// Locked maps a field of Settings (or a secret: s3AccessKeyId,
	// s3SecretAccessKey, passphrase) to the environment variable that sets it.
	Locked          map[string]string `json:"locked" nullable:"false"`
	DefaultDir      string            `json:"defaultDir" doc:"Where local archives go while no directory is set."`
	CanStoreSecrets bool              `json:"canStoreSecrets" doc:"False when the server has no secret key, so credentials and a passphrase cannot be stored."`
	NextRunAt       *time.Time        `json:"nextRunAt,omitempty" doc:"When the schedule starts the next backup."`
	// DefaultSchedule is set while no schedule was ever saved or forced: the
	// schedule in Settings is then the default (daily at a quiet local-night hour).
	DefaultSchedule *destinations.DefaultScheduleInfo `json:"defaultSchedule,omitempty" doc:"Set while the default schedule is in force: nothing was saved or set by the environment. Upgraded says the instance came from a version without it."`
	Runs            []BackupRun                       `json:"runs" nullable:"false"`
	// Targets are the further targets every run also writes to (M5-S07).
	// The primary target is in Settings.
	Targets []BackupTarget `json:"targets" nullable:"false"`
	// TargetKinds are the kinds of target the wizard offers, with their fields.
	TargetKinds []destinations.TargetKind `json:"targetKinds" nullable:"false"`
}

// settingField maps each setting to its field in Settings.
var settingField = map[string]string{
	destinations.KeySchedule: "schedule", destinations.KeyTarget: "target", destinations.KeyLocalDir: "localDir", destinations.KeyS3Bucket: "s3Bucket",
	destinations.KeyS3Endpoint: "s3Endpoint", destinations.KeyS3Region: "s3Region", destinations.KeyS3Prefix: "s3Prefix", destinations.KeyKeepLast: "keepLast",
	destinations.KeyKeepDaily: "keepDaily", destinations.KeyKeepWeekly: "keepWeekly", destinations.KeyKeepMonthly: "keepMonthly", destinations.KeyEncryption: "encryption",
}

var secretField = map[string]string{
	destinations.SecretS3AccessKeyID: "s3AccessKeyId", destinations.SecretS3SecretAccessKey: "s3SecretAccessKey", destinations.SecretPassphrase: "passphrase",
}

// Overview reads the form, the locks and the latest runs.
func (s *Scheduler) Overview(ctx context.Context) (BackupOverview, error) {
	out := BackupOverview{Locked: map[string]string{}, DefaultDir: s.dest.DefaultDir(), CanStoreSecrets: s.dest.CanStoreSecrets()}
	for key, field := range settingField {
		v, err := s.o.Settings.Get(ctx, key)
		if err != nil {
			return BackupOverview{}, err
		}
		if v.Locked {
			out.Locked[field] = v.Env
		}
	}
	for _, name := range destinations.Secrets {
		_, set, fromEnv, err := s.dest.Secret(ctx, name)
		if err != nil {
			// A stored secret that no longer opens (the key changed) counts as
			// not usable; the form must still load so that it can be replaced.
			s.log.Warn("a stored backup secret cannot be read", "name", name, "err", err)
			set = false
		}
		switch name {
		case destinations.SecretS3AccessKeyID:
			out.Settings.S3AccessKeyIDSet = set
		case destinations.SecretS3SecretAccessKey:
			out.Settings.S3SecretAccessKeySet = set
		case destinations.SecretPassphrase:
			out.Settings.PassphraseSet = set
		}
		if fromEnv {
			out.Locked[secretField[name]] = destinations.SecretEnv(name)
		}
	}
	cfg, err := s.dest.Config(ctx)
	if err != nil {
		return BackupOverview{}, err
	}
	st := &out.Settings
	st.Schedule, st.Target = cfg.Schedule, cfg.Target
	if _, out.DefaultSchedule, err = s.dest.EffectiveSchedule(ctx); err != nil {
		return BackupOverview{}, err
	}
	st.S3Bucket, st.S3Endpoint, st.S3Region, st.S3Prefix = cfg.S3.Bucket, cfg.S3.Endpoint, cfg.S3.Region, cfg.S3.Prefix
	st.KeepLast, st.KeepDaily, st.KeepWeekly, st.KeepMonthly = cfg.Retention.Last, cfg.Retention.Daily, cfg.Retention.Weekly, cfg.Retention.Monthly
	st.Encryption = cfg.Encryption
	if st.LocalDir, err = s.o.Settings.String(ctx, destinations.KeyLocalDir); err != nil {
		return BackupOverview{}, err
	}
	if out.NextRunAt, err = s.NextRun(ctx, cfg); err != nil {
		return BackupOverview{}, err
	}
	if out.Runs, err = s.Runs(ctx, 50); err != nil {
		return BackupOverview{}, err
	}
	if out.Targets, err = s.Targets(ctx); err != nil {
		return BackupOverview{}, err
	}
	out.TargetKinds = destinations.TargetKinds()
	return out, nil
}

// BackupSettingsUpdate is the form the admin submits.
type BackupSettingsUpdate struct {
	Schedule    string `json:"schedule" maxLength:"100" doc:"A cron expression in UTC, @daily or @every 6h. Empty: no scheduled backups."`
	Target      string `json:"target" enum:"local,s3"`
	LocalDir    string `json:"localDir" maxLength:"1024" doc:"Absolute path of the directory for local archives. Empty: DESKDB_DATA_DIR/backups."`
	S3Bucket    string `json:"s3Bucket" maxLength:"63"`
	S3Endpoint  string `json:"s3Endpoint" maxLength:"512" doc:"Empty for AWS."`
	S3Region    string `json:"s3Region" maxLength:"64"`
	S3Prefix    string `json:"s3Prefix" maxLength:"200"`
	KeepLast    int    `json:"keepLast" minimum:"0" maximum:"10000"`
	KeepDaily   int    `json:"keepDaily" minimum:"0" maximum:"10000"`
	KeepWeekly  int    `json:"keepWeekly" minimum:"0" maximum:"10000"`
	KeepMonthly int    `json:"keepMonthly" minimum:"0" maximum:"10000"`
	Encryption  string `json:"encryption" enum:"recovery_key,passphrase,instance_key,none"`
	// The secrets: absent keeps the stored one; an empty string removes it.
	S3AccessKeyID     *string `json:"s3AccessKeyId,omitempty" maxLength:"256"`
	S3SecretAccessKey *string `json:"s3SecretAccessKey,omitempty" maxLength:"1024"`
	Passphrase        *string `json:"passphrase,omitempty" maxLength:"1024"`
}

// Update changes the settings. Values the environment forces must be
// submitted as they are.
func (s *Scheduler) Update(ctx context.Context, actor uuid.UUID, u BackupSettingsUpdate) (BackupOverview, error) {
	cur, err := s.Overview(ctx)
	if err != nil {
		return BackupOverview{}, err
	}
	changes := map[string]any{
		destinations.KeySchedule: strings.TrimSpace(u.Schedule), destinations.KeyTarget: u.Target, destinations.KeyLocalDir: strings.TrimSpace(u.LocalDir),
		destinations.KeyS3Bucket: strings.TrimSpace(u.S3Bucket), destinations.KeyS3Endpoint: strings.TrimSpace(u.S3Endpoint),
		destinations.KeyS3Region: strings.TrimSpace(u.S3Region), destinations.KeyS3Prefix: strings.Trim(strings.TrimSpace(u.S3Prefix), "/"),
		destinations.KeyKeepLast: int64(u.KeepLast), destinations.KeyKeepDaily: int64(u.KeepDaily), destinations.KeyKeepWeekly: int64(u.KeepWeekly),
		destinations.KeyKeepMonthly: int64(u.KeepMonthly), destinations.KeyEncryption: u.Encryption,
	}
	// The S3 keys belong to the endpoint they were entered for. Pointing the
	// backups at another endpoint without entering the keys again removes the
	// stored ones, so they are never sent to a server they were not given to.
	if newEndpoint := changes[destinations.KeyS3Endpoint].(string); newEndpoint != cur.Settings.S3Endpoint {
		empty := ""
		if _, locked := cur.Locked[secretField[destinations.SecretS3AccessKeyID]]; !locked && u.S3AccessKeyID == nil {
			u.S3AccessKeyID = &empty
		}
		if _, locked := cur.Locked[secretField[destinations.SecretS3SecretAccessKey]]; !locked && u.S3SecretAccessKey == nil {
			u.S3SecretAccessKey = &empty
		}
	}
	// What is forced is not changed here; submitting a different value is a
	// mistake worth saying so.
	for key := range changes {
		v, err := s.o.Settings.Get(ctx, key)
		if err != nil {
			return BackupOverview{}, err
		}
		if !v.Locked {
			continue
		}
		if fmt.Sprint(changes[key]) != fmt.Sprint(v.Value) {
			return BackupOverview{}, kernel.Conflict(fmt.Sprintf("%s is set by the environment (%s) and cannot be changed here.", key, v.Env))
		}
		delete(changes, key)
	}

	// The settings after the change must work together.
	after := cur.Settings
	pick := func(key string, dst *string) {
		if v, ok := changes[key]; ok {
			*dst = v.(string)
		}
	}
	pick(destinations.KeyTarget, &after.Target)
	pick(destinations.KeyS3Bucket, &after.S3Bucket)
	pick(destinations.KeyEncryption, &after.Encryption)
	secretAfter := func(set bool, in *string, name string) bool {
		if _, locked := cur.Locked[secretField[name]]; locked || in == nil {
			return set
		}
		return *in != ""
	}
	passphraseSet := secretAfter(cur.Settings.PassphraseSet, u.Passphrase, destinations.SecretPassphrase)
	if after.Target == targets.KindS3 && after.S3Bucket == "" {
		return BackupOverview{}, kernel.Invalid("Enter the bucket for S3 backups.")
	}
	if after.Encryption == crypt.EncryptionPassphrase && !passphraseSet {
		return BackupOverview{}, kernel.Invalid("Enter a passphrase to encrypt backups with one.")
	}
	if after.Encryption == crypt.EncryptionRecoveryKey && !s.dest.CanStoreSecrets() {
		return BackupOverview{}, kernel.Conflict("The server has no secret key (DESKDB_SECRET_KEY), so archives cannot be encrypted with the recovery key.")
	}
	if after.Encryption == crypt.EncryptionInstanceKey && !s.dest.CanStoreSecrets() {
		return BackupOverview{}, kernel.Conflict("The server has no secret key (DESKDB_SECRET_KEY), so archives cannot be encrypted with it.")
	}
	idSet := secretAfter(cur.Settings.S3AccessKeyIDSet, u.S3AccessKeyID, destinations.SecretS3AccessKeyID)
	keySet := secretAfter(cur.Settings.S3SecretAccessKeySet, u.S3SecretAccessKey, destinations.SecretS3SecretAccessKey)
	if after.Target == targets.KindS3 && idSet != keySet {
		return BackupOverview{}, kernel.Invalid("Enter the access key id and the secret access key together, or neither to use the server's AWS credentials.")
	}
	for name, in := range map[string]*string{
		destinations.SecretS3AccessKeyID: u.S3AccessKeyID, destinations.SecretS3SecretAccessKey: u.S3SecretAccessKey, destinations.SecretPassphrase: u.Passphrase,
	} {
		if in == nil {
			continue
		}
		if _, locked := cur.Locked[secretField[name]]; locked {
			return BackupOverview{}, kernel.Conflict(destinations.SecretEnv(name) + " is set by the environment and cannot be changed here.")
		}
		if *in != "" && !s.dest.CanStoreSecrets() {
			return BackupOverview{}, kernel.Conflict("A secret can only be stored with a secret key on the server: set DESKDB_SECRET_KEY.")
		}
	}

	if err := s.o.Settings.Update(ctx, actor, changes); err != nil {
		return BackupOverview{}, err
	}
	for _, name := range destinations.Secrets {
		var in *string
		switch name {
		case destinations.SecretS3AccessKeyID:
			in = u.S3AccessKeyID
		case destinations.SecretS3SecretAccessKey:
			in = u.S3SecretAccessKey
		default:
			in = u.Passphrase
		}
		if in == nil {
			continue
		}
		if err := s.dest.SetSecret(ctx, actor, name, *in); err != nil {
			return BackupOverview{}, err
		}
	}
	if sched, ok := changes[destinations.KeySchedule]; ok && sched != cur.Settings.Schedule {
		if err := s.ResetSchedule(ctx); err != nil {
			return BackupOverview{}, err
		}
	}
	return s.Overview(ctx)
}

// downloadTTL is how long a download link works.
const downloadTTL = 2 * time.Minute

func (s *Scheduler) signature(actor, run uuid.UUID, expires int64) string {
	mac := hmac.New(sha256.New, s.signing[:])
	_, _ = fmt.Fprintf(mac, "backup-download/%s/%s/%d", actor, run, expires)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// DownloadLink signs a short-lived link for a local archive. It reports the
// expiry and the signature; the admin route that serves the file checks both
// again, and that the caller is an admin with a session.
func (s *Scheduler) DownloadLink(ctx context.Context, actor, runID uuid.UUID) (expires time.Time, signature string, err error) {
	run, err := s.RunByID(ctx, runID)
	if err != nil {
		return time.Time{}, "", err
	}
	if !run.Downloadable {
		return time.Time{}, "", kernel.Conflict("Only an archive that is stored in the server's backup directory can be downloaded.")
	}
	expires = s.o.Now().Add(downloadTTL)
	return expires, s.signature(actor, runID, expires.Unix()), nil
}

// OpenDownload opens a local archive for a link made by DownloadLink for the
// same admin.
func (s *Scheduler) OpenDownload(ctx context.Context, actor, runID uuid.UUID, expires int64, signature string) (io.ReadCloser, BackupRun, int64, error) {
	if s.o.Now().Unix() >= expires || !hmac.Equal([]byte(signature), []byte(s.signature(actor, runID, expires))) {
		return nil, BackupRun{}, 0, kernel.NotFound("download link")
	}
	run, err := s.RunByID(ctx, runID)
	if err != nil {
		return nil, BackupRun{}, 0, err
	}
	if !run.Downloadable {
		return nil, BackupRun{}, 0, kernel.NotFound("backup archive")
	}
	local := &targets.Local{Dir: filepath.Dir(run.Location)}
	r, size, err := local.Open(ctx, run.Name)
	if err != nil {
		if err == targets.ErrNotFound {
			return nil, BackupRun{}, 0, kernel.NotFound("backup archive")
		}
		return nil, BackupRun{}, 0, err
	}
	return r, run, size, nil
}

// RestoreCommand is the exact command line that restores an archive. Restore
// itself is always a CLI step: it needs the server stopped.
func (s *Scheduler) RestoreCommand(ctx context.Context, run BackupRun) (string, error) {
	if run.Status != StatusSucceeded || run.Name == "" {
		return "", kernel.Conflict("Only a finished backup can be restored.")
	}
	file := run.Location
	var lines []string
	if run.Target == targets.KindS3 {
		cfg, err := s.dest.Config(ctx)
		if err != nil {
			return "", err
		}
		cp := "aws s3 cp"
		if cfg.S3.Endpoint != "" {
			cp += " --endpoint-url " + shellQuote(cfg.S3.Endpoint)
		}
		lines = append(lines, cp+" "+shellQuote(run.Location)+" "+shellQuote("./"+run.Name))
		file = "./" + run.Name
	}
	restore := "deskdb restore"
	switch run.Encryption {
	case crypt.EncryptionPassphrase:
		restore += " --passphrase-file /path/to/passphrase.txt"
	case crypt.EncryptionRecoveryKey:
		// The kit is all a new machine needs. On the instance that wrote the
		// archive the option can be left out.
		restore += " --kit /path/to/deskdb-recovery-kit.txt"
	}
	lines = append(lines, restore+" "+shellQuote(file))
	return strings.Join(lines, "\n"), nil
}

func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789@%+=:,./-_") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
