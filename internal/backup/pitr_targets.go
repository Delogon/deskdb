package backup

// M5-S12: where the WAL shipper and the base backups of point-in-time
// recovery store their objects (docs/PITR.md), and with which key.

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/recovery"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/settings"
)

// PITRPrimaryKey is the target key of the primary local directory's "pitr"
// folder (local-only mode) in the PITR catalogue.
const PITRPrimaryKey = "primary"

// PITRPrimaryS3Key is the target key of the primary target when it is S3. It
// differs from PITRPrimaryKey so that the catalogue never takes the objects
// of the local directory for those of the bucket after the primary target
// changes.
const PITRPrimaryS3Key = "primary-s3"

// PITRLocalSubdir is the directory, inside a local target's directory, that
// holds the PITR objects, apart from the dump archives.
const PITRLocalSubdir = "pitr"

// PITRTarget is one place PITR objects go to.
type PITRTarget struct {
	// Key is PITRPrimaryKey, PITRPrimaryS3Key or the further target's id.
	Key string
	// Label names it for people: "local", "S3 (primary)" or the target's name.
	Label string
	Kind  string
	// Target is nil when it could not be built; Err then says why.
	Target targets.Target
	Err    error
}

// PITRSetup is where and how PITR objects are stored now.
type PITRSetup struct {
	// Targets are the places every object must reach before a WAL file
	// leaves the spool. Never empty.
	Targets []PITRTarget
	// LocalOnly is true when the only target is a directory on this server,
	// the primary local target: no other target is enabled. The archive is
	// then capped in size, and protects from mistakes but not from losing
	// this disk.
	LocalOnly bool
	// LocalDir is the "pitr" folder of the primary local directory: the
	// local-only archive, or what is left of it once other targets took
	// over (retention still prunes it).
	LocalDir string
	// Encryption is EncryptionNone or EncryptionRecoveryKey: PITR objects are
	// encrypted with the recovery key whenever backups are encrypted at all,
	// because a passphrase's key derivation per WAL file would cost too much
	// memory and time.
	Encryption string
	// Key encrypts new objects when Encryption is not none.
	Key crypt.KeySource
	// RecoveryKeyID is the id of the recovery key in Key.
	RecoveryKeyID string
}

// PITRSetup reads where PITR objects go: every enabled further target, and
// the primary target when it is S3. Without any of those it is local-only
// mode: the primary local directory's "pitr" folder. Local directories get a
// "pitr" folder of their own in every mode, so that the dump archives stay
// apart.
func (s *Scheduler) PITRSetup(ctx context.Context) (PITRSetup, error) {
	out, err := s.PITRTargets(ctx)
	if err != nil {
		return PITRSetup{}, err
	}
	if out.Encryption == crypt.EncryptionNone {
		return out, nil
	}
	if !s.CanStoreSecrets() {
		return PITRSetup{}, errors.New("WAL files are encrypted with the recovery key, but the server has no secret key to open it with: set DESKDB_SECRET_KEY")
	}
	rk, err := recovery.Ensure(ctx, s.o.Pool, s.o.Secrets)
	if err != nil {
		return PITRSetup{}, fmt.Errorf("the recovery key: %w", err)
	}
	out.Key = crypt.KeySource{RecoveryKeys: []*recovery.Key{rk}}
	out.RecoveryKeyID = rk.ID()
	return out, nil
}

// PITRTargets is PITRSetup without the key: where the objects are, for a
// restore that reads them.
func (s *Scheduler) PITRTargets(ctx context.Context) (PITRSetup, error) {
	return s.pitrTargets(ctx, true)
}

// Offsite reports whether objects on the target leave this server: every
// kind but a local directory.
func (t PITRTarget) Offsite() bool { return t.Kind != targets.KindLocal }

func (s *Scheduler) pitrTargets(ctx context.Context, build bool) (PITRSetup, error) {
	cfg, err := s.Config(ctx)
	if err != nil {
		return PITRSetup{}, err
	}
	out := PITRSetup{Encryption: crypt.EncryptionRecoveryKey}
	if cfg.Encryption == crypt.EncryptionNone {
		out.Encryption = crypt.EncryptionNone
	}
	if cfg.Target == targets.KindS3 {
		t := PITRTarget{Key: PITRPrimaryS3Key, Label: "S3 (primary)", Kind: targets.KindS3}
		if build {
			t.Target, t.Err = s.target(ctx, cfg)
		}
		out.Targets = append(out.Targets, t)
	}
	stored, err := s.readTargets(ctx)
	if err != nil {
		return PITRSetup{}, err
	}
	for _, st := range stored {
		if !st.enabled {
			continue
		}
		t := PITRTarget{Key: st.id.String(), Label: st.name, Kind: st.kind}
		if !build {
			out.Targets = append(out.Targets, t)
			continue
		}
		t.Target, t.Err = s.build(ctx, st)
		if l, ok := t.Target.(*targets.Local); ok {
			t.Target = &targets.Local{Dir: filepath.Join(l.Dir, PITRLocalSubdir)}
		}
		out.Targets = append(out.Targets, t)
	}
	out.LocalDir = filepath.Join(cfg.LocalDir, PITRLocalSubdir)
	if len(out.Targets) == 0 {
		out.LocalOnly = true
		out.Targets = []PITRTarget{{
			Key: PITRPrimaryKey, Label: "local", Kind: targets.KindLocal,
			Target: &targets.Local{Dir: out.LocalDir},
		}}
	}
	return out, nil
}

// PITRSourceOptions are what ReadPITRSetup needs outside a running server.
type PITRSourceOptions struct {
	Pool     *pgxpool.Pool
	Settings *settings.Store
	Secrets  *secrets.Keyring
	// Env is Config.Backup.
	Env     map[string]string
	DataDir string
}

// ReadPITRTargets is PITRTargets for a command that has no scheduler, such
// as `deskdb restore --to` while the server is stopped.
func ReadPITRTargets(ctx context.Context, o PITRSourceOptions) (PITRSetup, error) {
	if !slices.ContainsFunc(o.Settings.Defs(), func(d settings.Def) bool { return d.Key == KeyTarget }) {
		DefineSettings(o.Settings)
	}
	s := &Scheduler{o: SchedulerOptions{Pool: o.Pool, Settings: o.Settings, Secrets: o.Secrets, Env: o.Env, DataDir: o.DataDir,
		Now: time.Now}}
	return s.PITRTargets(ctx)
}

// DescribePITRTargets is ReadPITRTargets without opening the targets: their
// keys, labels and kinds only, for the scorecard. Target is nil in every
// entry but the local-only directory.
func DescribePITRTargets(ctx context.Context, o PITRSourceOptions) (PITRSetup, error) {
	if !slices.ContainsFunc(o.Settings.Defs(), func(d settings.Def) bool { return d.Key == KeyTarget }) {
		DefineSettings(o.Settings)
	}
	s := &Scheduler{o: SchedulerOptions{Pool: o.Pool, Settings: o.Settings, Env: o.Env, DataDir: o.DataDir, Now: time.Now}}
	return s.pitrTargets(ctx, false)
}

// EnvPITRTarget is the primary target as the environment sets it
// (DESKDB_BACKUP_TARGET, DESKDB_BACKUP_DIR, DESKDB_BACKUP_S3_*), for a
// restore after the database is lost with its settings: an S3 bucket, or the
// "pitr" folder of the local backup directory.
func EnvPITRTarget(ctx context.Context, env map[string]string, dataDir string) (PITRTarget, error) {
	if env["DESKDB_BACKUP_TARGET"] == targets.KindS3 {
		c := targets.S3Config{
			Bucket: env["DESKDB_BACKUP_S3_BUCKET"], Endpoint: env["DESKDB_BACKUP_S3_ENDPOINT"],
			Region: env["DESKDB_BACKUP_S3_REGION"], Prefix: env["DESKDB_BACKUP_S3_PREFIX"],
			AccessKeyID: env[secretEnv[SecretS3AccessKeyID]], SecretAccessKey: env[secretEnv[SecretS3SecretAccessKey]],
		}
		if c.Bucket == "" {
			return PITRTarget{}, errors.New("DESKDB_BACKUP_TARGET is s3, but DESKDB_BACKUP_S3_BUCKET is not set")
		}
		tg, err := targets.NewS3(ctx, c)
		return PITRTarget{Key: PITRPrimaryS3Key, Label: "S3 (primary)", Kind: targets.KindS3, Target: tg, Err: err}, err
	}
	dir := env["DESKDB_BACKUP_DIR"]
	if dir == "" {
		dir = filepath.Join(dataDir, "backups")
	}
	return PITRTarget{Key: PITRPrimaryKey, Label: "local", Kind: targets.KindLocal,
		Target: &targets.Local{Dir: filepath.Join(dir, PITRLocalSubdir)}}, nil
}
