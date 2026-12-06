package backup

// Further backup targets (M5-S07): the list in deskdb.backup_targets, what the
// Backups section does with it, and how a run writes to every enabled target.
//
// The primary target stays in the backup settings (a directory, or one S3
// bucket; DESKDB_BACKUP_* can force it). A run streams to the primary target
// and to each enabled target of the list at once. The primary copy is what
// makes the run succeed; a failed further copy is recorded on the run
// (deskdb.backup_run_targets), shown in the history, and raises the
// "backup.offsite_failed" alert until a later run copies everywhere.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/secrets"
)

// Protection values stored with a copy.
const (
	ProtectionNone       = "none"
	ProtectionVersioning = "versioning"
	ProtectionLock       = "object_lock"
	ProtectionBoth       = "versioning_object_lock"
	ProtectionUnknown    = "unknown"
)

func protectionName(p targets.Protection) string {
	switch {
	case !p.Known:
		return ProtectionUnknown
	case p.Versioning && p.ObjectLock:
		return ProtectionBoth
	case p.Versioning:
		return ProtectionVersioning
	case p.ObjectLock:
		return ProtectionLock
	}
	return ProtectionNone
}

// protectionOf asks an S3 target how it protects archives; other kinds say
// nothing ("").
func protectionOf(ctx context.Context, tg targets.Target) string {
	pr, ok := tg.(targets.Protector)
	if !ok {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	p, err := pr.Protection(ctx)
	if err != nil {
		return ProtectionUnknown
	}
	return protectionName(p)
}

// BackupTarget is a further backup target as the admin panel shows it.
type BackupTarget struct {
	ID      uuid.UUID `json:"id"`
	Name    string    `json:"name"`
	Kind    string    `json:"kind" enum:"local,s3,sftp,webdav"`
	Enabled bool      `json:"enabled"`
	// Values holds the fields that are not secret.
	Values map[string]string `json:"values" nullable:"false"`
	// SecretsSet names the secret fields that have a value. The values are
	// never returned.
	SecretsSet []string  `json:"secretsSet" nullable:"false"`
	Location   string    `json:"location" doc:"Where archives go, for people. Never holds a secret."`
	CreatedAt  time.Time `json:"createdAt"`
	// The outcome of the latest run that tried this target.
	LastStatus    string     `json:"lastStatus,omitempty" enum:",succeeded,failed"`
	LastAt        *time.Time `json:"lastAt,omitempty"`
	LastError     string     `json:"lastError,omitempty"`
	LastSuccessAt *time.Time `json:"lastSuccessAt,omitempty"`
	Protection    string     `json:"protection,omitempty" enum:",unknown,none,versioning,object_lock,versioning_object_lock" doc:"S3: whether the bucket kept old versions or had Object Lock on at the latest successful copy."`
	// Problem is set when the stored credentials cannot be opened (the secret key changed).
	Problem string `json:"problem,omitempty"`
}

// BackupTargetInput is the form of a target.
type BackupTargetInput struct {
	Name    string `json:"name" minLength:"1" maxLength:"100" doc:"A name that tells the targets apart, such as Office NAS."`
	Kind    string `json:"kind" enum:"local,s3,sftp,webdav"`
	Enabled bool   `json:"enabled"`
	// Values holds the fields of the kind (see targets). A secret field that is
	// absent keeps the stored value; an empty one removes it.
	Values map[string]string `json:"values" nullable:"false" doc:"The fields of the kind, by name. Absent secret fields keep their stored value; an empty secret field removes it."`
}

// TargetKind describes a kind of target and its fields, for the wizard.
type TargetKind struct {
	Kind   string            `json:"kind" enum:"local,s3,sftp,webdav"`
	Remote bool              `json:"remote" doc:"True when archives leave this server's disks, which counts as an off-site copy."`
	Fields []TargetKindField `json:"fields" nullable:"false"`
}

// TargetKindField is one field of a kind.
type TargetKindField struct {
	Name      string `json:"name"`
	Secret    bool   `json:"secret"`
	Required  bool   `json:"required"`
	Multiline bool   `json:"multiline"`
}

// TargetKinds lists the kinds the wizard offers.
func TargetKinds() []TargetKind {
	var out []TargetKind
	for _, k := range targets.Kinds() {
		tk := TargetKind{Kind: k.Kind, Remote: k.Remote, Fields: []TargetKindField{}}
		for _, f := range k.Fields {
			tk.Fields = append(tk.Fields, TargetKindField{Name: f.Name, Secret: f.Secret, Required: f.Required, Multiline: f.Multiline})
		}
		out = append(out, tk)
	}
	return out
}

func targetSecretContext(id uuid.UUID) string { return "deskdb.backup_target." + id.String() }

// storedTarget is a row of backup_targets.
type storedTarget struct {
	id        uuid.UUID
	name      string
	kind      string
	enabled   bool
	values    map[string]string // non-secret
	sealed    []byte
	createdAt time.Time
}

func (s *Scheduler) readTargets(ctx context.Context) ([]storedTarget, error) {
	rows, err := s.o.Pool.Query(ctx, `
		SELECT id, name, kind, enabled, config, secrets, created_at FROM deskdb.backup_targets ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("backup: list targets: %w", err)
	}
	defer rows.Close()
	var out []storedTarget
	for rows.Next() {
		var t storedTarget
		var cfg []byte
		if err := rows.Scan(&t.id, &t.name, &t.kind, &t.enabled, &cfg, &t.sealed, &t.createdAt); err != nil {
			return nil, fmt.Errorf("backup: read target: %w", err)
		}
		if err := json.Unmarshal(cfg, &t.values); err != nil {
			return nil, fmt.Errorf("backup: read the settings of target %s: %w", t.name, err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Scheduler) readTarget(ctx context.Context, id uuid.UUID) (storedTarget, error) {
	all, err := s.readTargets(ctx)
	if err != nil {
		return storedTarget{}, err
	}
	for _, t := range all {
		if t.id == id {
			return t, nil
		}
	}
	return storedTarget{}, kernel.NotFound("backup target")
}

// openSecrets returns the secret values of a stored target.
func (s *Scheduler) openSecrets(t storedTarget) (map[string]string, error) {
	out := map[string]string{}
	if len(t.sealed) == 0 {
		return out, nil
	}
	plain, err := s.o.Secrets.Open(t.sealed, targetSecretContext(t.id))
	if err != nil {
		return nil, fmt.Errorf("the stored credentials of %s cannot be opened (did the secret key change?): %w", t.name, err)
	}
	if err := json.Unmarshal(plain, &out); err != nil {
		return nil, fmt.Errorf("the stored credentials of %s are damaged: %w", t.name, err)
	}
	return out, nil
}

// build makes the target of a stored row.
func (s *Scheduler) build(ctx context.Context, t storedTarget) (targets.Target, error) {
	values := map[string]string{}
	for k, v := range t.values {
		values[k] = v
	}
	sec, err := s.openSecrets(t)
	if err != nil {
		return nil, err
	}
	for k, v := range sec {
		values[k] = v
	}
	return targets.Build(ctx, t.kind, values, targets.Options{S3PartSize: s.o.PartSize})
}

func secretNames(kind string) map[string]bool {
	out := map[string]bool{}
	if info, ok := targets.KindOf(kind); ok {
		for _, f := range info.Fields {
			if f.Secret {
				out[f.Name] = true
			}
		}
	}
	return out
}

// Targets lists the further targets with the outcome of their latest copy.
func (s *Scheduler) Targets(ctx context.Context) ([]BackupTarget, error) {
	stored, err := s.readTargets(ctx)
	if err != nil {
		return nil, err
	}
	out := []BackupTarget{}
	for _, t := range stored {
		bt := BackupTarget{
			ID: t.id, Name: t.name, Kind: t.kind, Enabled: t.enabled, Values: t.values, SecretsSet: []string{}, CreatedAt: t.createdAt,
		}
		if bt.Values == nil {
			bt.Values = map[string]string{}
		}
		sec, err := s.openSecrets(t)
		if err != nil {
			bt.Problem = err.Error()
		}
		for name := range sec {
			if sec[name] != "" {
				bt.SecretsSet = append(bt.SecretsSet, name)
			}
		}
		sortStrings(bt.SecretsSet)
		if tg, err := s.build(ctx, t); err == nil {
			bt.Location = strings.TrimRight(tg.Location(""), "/")
		} else if bt.Problem == "" {
			bt.Problem = err.Error()
		}
		err = s.o.Pool.QueryRow(ctx, `
			SELECT status, finished_at, error, protection FROM deskdb.backup_run_targets
			WHERE target_id = $1 ORDER BY finished_at DESC, id DESC LIMIT 1`, t.id).Scan(&bt.LastStatus, &bt.LastAt, &bt.LastError, &bt.Protection)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		err = s.o.Pool.QueryRow(ctx, `
			SELECT finished_at, protection FROM deskdb.backup_run_targets
			WHERE target_id = $1 AND status = 'succeeded' ORDER BY finished_at DESC, id DESC LIMIT 1`, t.id).Scan(&bt.LastSuccessAt, &bt.Protection)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		out = append(out, bt)
	}
	return out, nil
}

func sortStrings(a []string) {
	for i := 1; i < len(a); i++ {
		for j := i; j > 0 && a[j] < a[j-1]; j-- {
			a[j], a[j-1] = a[j-1], a[j]
		}
	}
}

// split separates the values of a form into the plain ones and the secret ones.
func split(kind string, values map[string]string) (plain, secret map[string]string) {
	secretOf := secretNames(kind)
	plain, secret = map[string]string{}, map[string]string{}
	for k, v := range values {
		if secretOf[k] {
			secret[k] = v
		} else {
			plain[k] = strings.TrimSpace(v)
		}
	}
	return plain, secret
}

// resolve merges a form with what is stored, for creating, updating and
// testing: the secrets the form does not mention are kept.
func (s *Scheduler) resolve(existing *storedTarget, in BackupTargetInput) (plain, secret map[string]string, err error) {
	if _, ok := targets.KindOf(in.Kind); !ok {
		return nil, nil, kernel.Invalid("Choose a kind of target.")
	}
	plain, secret = split(in.Kind, in.Values)
	if existing != nil {
		if existing.kind != in.Kind {
			return nil, nil, kernel.Invalid("The kind of a target cannot be changed; add a new target instead.")
		}
		old, err := s.openSecrets(*existing)
		if err != nil {
			old = map[string]string{} // unreadable: the form must bring them again
		}
		for name, v := range old {
			if _, given := secret[name]; !given {
				secret[name] = v
			}
		}
	}
	for name, v := range secret {
		if v == "" {
			delete(secret, name)
		}
	}
	// Private keys are pasted; a trailing newline is part of the format.
	for name, v := range secret {
		if name != "privateKey" {
			secret[name] = strings.TrimRight(v, "\r\n ")
		}
	}
	return plain, secret, nil
}

func merged(plain, secret map[string]string) map[string]string {
	all := map[string]string{}
	for k, v := range plain {
		all[k] = v
	}
	for k, v := range secret {
		all[k] = v
	}
	return all
}

func invalidFromTargets(err error) error {
	var fe *targets.FieldError
	if errors.As(err, &fe) {
		return kernel.Invalid(fe.Error())
	}
	return kernel.Invalid(err.Error())
}

func (s *Scheduler) sealSecrets(id uuid.UUID, secret map[string]string) ([]byte, error) {
	if len(secret) == 0 {
		return nil, nil
	}
	if !s.CanStoreSecrets() {
		return nil, kernel.Conflict("A secret can only be stored with a secret key on the server: set DESKDB_SECRET_KEY.")
	}
	raw, err := json.Marshal(secret)
	if err != nil {
		return nil, err
	}
	sealed, err := s.o.Secrets.Seal(raw, targetSecretContext(id))
	if err != nil {
		if errors.Is(err, secrets.ErrNoKey) {
			return nil, kernel.Conflict("A secret can only be stored with a secret key on the server: set DESKDB_SECRET_KEY.")
		}
		return nil, err
	}
	return sealed, nil
}

func cleanName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 100 {
		return "", kernel.Invalid("Give the target a name of up to 100 characters.")
	}
	return name, nil
}

// CreateTarget adds a target to the list.
func (s *Scheduler) CreateTarget(ctx context.Context, actor uuid.UUID, in BackupTargetInput) (BackupTarget, error) {
	name, err := cleanName(in.Name)
	if err != nil {
		return BackupTarget{}, err
	}
	plain, secret, err := s.resolve(nil, in)
	if err != nil {
		return BackupTarget{}, err
	}
	if err := targets.Validate(in.Kind, merged(plain, secret)); err != nil {
		return BackupTarget{}, invalidFromTargets(err)
	}
	id := uuid.Must(uuid.NewV7())
	sealed, err := s.sealSecrets(id, secret)
	if err != nil {
		return BackupTarget{}, err
	}
	cfg, _ := json.Marshal(plain)
	err = pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.backup_targets (id, name, kind, enabled, config, secrets, created_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, id, name, in.Kind, in.Enabled, cfg, sealed, actor); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			ActorID: &actor, Action: audit.AdminBackupTargetCreate, ObjectType: "backup_target", ObjectID: id.String(),
			Details: map[string]any{"name": name, "kind": in.Kind},
		})
	})
	if err != nil {
		return BackupTarget{}, nameTaken(err)
	}
	return s.targetByID(ctx, id)
}

func nameTaken(err error) error {
	if strings.Contains(err.Error(), "backup_targets_name_idx") {
		return kernel.Conflict("Another target has this name.")
	}
	return err
}

func (s *Scheduler) targetByID(ctx context.Context, id uuid.UUID) (BackupTarget, error) {
	all, err := s.Targets(ctx)
	if err != nil {
		return BackupTarget{}, err
	}
	for _, t := range all {
		if t.ID == id {
			return t, nil
		}
	}
	return BackupTarget{}, kernel.NotFound("backup target")
}

// UpdateTarget changes a target. Secret fields the form leaves out keep their value.
func (s *Scheduler) UpdateTarget(ctx context.Context, actor, id uuid.UUID, in BackupTargetInput) (BackupTarget, error) {
	name, err := cleanName(in.Name)
	if err != nil {
		return BackupTarget{}, err
	}
	cur, err := s.readTarget(ctx, id)
	if err != nil {
		return BackupTarget{}, err
	}
	plain, secret, err := s.resolve(&cur, in)
	if err != nil {
		return BackupTarget{}, err
	}
	if err := targets.Validate(in.Kind, merged(plain, secret)); err != nil {
		return BackupTarget{}, invalidFromTargets(err)
	}
	sealed, err := s.sealSecrets(id, secret)
	if err != nil {
		return BackupTarget{}, err
	}
	var changed []string
	for name := range secretNames(in.Kind) {
		if _, given := in.Values[name]; given {
			changed = append(changed, name)
		}
	}
	sortStrings(changed)
	cfg, _ := json.Marshal(plain)
	err = pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.backup_targets SET name = $2, enabled = $3, config = $4, secrets = $5, updated_at = now() WHERE id = $1`,
			id, name, in.Enabled, cfg, sealed); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			ActorID: &actor, Action: audit.AdminBackupTargetUpdate, ObjectType: "backup_target", ObjectID: id.String(),
			Details: map[string]any{"name": name, "kind": in.Kind, "enabled": in.Enabled, "secretsChanged": changed},
		})
	})
	if err != nil {
		return BackupTarget{}, nameTaken(err)
	}
	return s.targetByID(ctx, id)
}

// DeleteTarget removes a target from the list. Archives on it stay where they are.
func (s *Scheduler) DeleteTarget(ctx context.Context, actor, id uuid.UUID) error {
	cur, err := s.readTarget(ctx, id)
	if err != nil {
		return err
	}
	err = pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.backup_targets WHERE id = $1`, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			ActorID: &actor, Action: audit.AdminBackupTargetDelete, ObjectType: "backup_target", ObjectID: id.String(),
			Details: map[string]any{"name": cur.name, "kind": cur.kind},
		})
	})
	if err != nil {
		return err
	}
	// A failure alert about a target that is gone has nothing left to say.
	s.settleOffsiteAlert(ctx)
	return nil
}

// TargetTestInput asks to test a form, with the stored secrets of target ID
// when it is set.
type TargetTestInput struct {
	ID     *uuid.UUID        `json:"id,omitempty" doc:"The target being edited: secret fields left out of the form are taken from it."`
	Target BackupTargetInput `json:"target"`
}

// HostKeyInfo is the host key an SFTP server presented.
type HostKeyInfo struct {
	Fingerprint string `json:"fingerprint" doc:"As ssh-keygen -lf prints it, SHA256:..."`
	KeyType     string `json:"keyType"`
	Pinned      string `json:"pinned,omitempty" doc:"The fingerprint that is pinned, when it differs."`
}

// TargetTestResult is what "Test" found.
type TargetTestResult struct {
	OK bool `json:"ok"`
	// Step is the step that failed.
	Step string `json:"step,omitempty" enum:",settings,connect,write,read,delete"`
	// Field names the form field that is wrong, for step "settings".
	Field string `json:"field,omitempty"`
	// Error is the exact failure.
	Error string `json:"error,omitempty"`
	// HostKey is set for an SFTP server whose key is not pinned (yet), or not the pinned one.
	HostKey    *HostKeyInfo `json:"hostKey,omitempty"`
	Protection string       `json:"protection,omitempty" enum:",unknown,none,versioning,object_lock,versioning_object_lock"`
}

// TestTarget writes a small object to the target of a form, reads it back and
// deletes it, and reports the exact failure. It changes nothing in the list.
func (s *Scheduler) TestTarget(ctx context.Context, actor uuid.UUID, in TargetTestInput) (TargetTestResult, error) {
	var existing *storedTarget
	if in.ID != nil {
		cur, err := s.readTarget(ctx, *in.ID)
		if err != nil {
			return TargetTestResult{}, err
		}
		existing = &cur
	}
	plain, secret, err := s.resolve(existing, in.Target)
	if err != nil {
		return TargetTestResult{}, err
	}
	res := s.runTest(ctx, in.Target.Kind, merged(plain, secret))
	step := res.Step
	_ = audit.Record(ctx, s.o.Pool, audit.Entry{
		ActorID: &actor, Action: audit.AdminBackupTargetTest, ObjectType: "backup_target", ObjectID: idOrEmpty(in.ID),
		Details: map[string]any{"kind": in.Target.Kind, "ok": res.OK, "step": step},
	})
	return res, nil
}

func idOrEmpty(id *uuid.UUID) string {
	if id == nil {
		return ""
	}
	return id.String()
}

func (s *Scheduler) runTest(ctx context.Context, kind string, values map[string]string) TargetTestResult {
	// An SFTP target without a pinned key cannot connect. The test then only
	// learns the key the server presents, sends no credentials, and shows it.
	if kind == targets.KindSFTP && strings.TrimSpace(values["hostKey"]) == "" {
		if values["host"] == "" {
			return TargetTestResult{Step: "settings", Field: "host", Error: "host is required"}
		}
		port := 0
		if p := values["port"]; p != "" {
			if _, err := fmt.Sscanf(p, "%d", &port); err != nil || port < 1 || port > 65535 {
				return TargetTestResult{Step: "settings", Field: "port", Error: "port must be a number between 1 and 65535"}
			}
		}
		fp, kt, err := targets.PresentedHostKey(ctx, values["host"], port, 20*time.Second)
		if err != nil {
			return TargetTestResult{Step: "connect", Error: err.Error()}
		}
		return TargetTestResult{Step: "connect", Field: "hostKey", HostKey: &HostKeyInfo{Fingerprint: fp, KeyType: kt},
			Error: "No host key is pinned yet. The server presents " + fp + " (" + kt + "). Compare it with the fingerprint on the server (ssh-keygen -lf), then pin it."}
	}
	tg, err := targets.Build(ctx, kind, values, targets.Options{S3PartSize: s.o.PartSize})
	if err != nil {
		var fe *targets.FieldError
		if errors.As(err, &fe) {
			return TargetTestResult{Step: "settings", Field: fe.Field, Error: fe.Error()}
		}
		return TargetTestResult{Step: "settings", Error: err.Error()}
	}
	res := TargetTestResult{}
	if err := targets.Probe(ctx, tg); err != nil {
		var pe *targets.ProbeError
		if errors.As(err, &pe) {
			res.Step = pe.Step
			res.Error = pe.Err.Error()
		} else {
			res.Step, res.Error = "connect", err.Error()
		}
		var hk *targets.HostKeyError
		if errors.As(err, &hk) {
			res.Field = "hostKey"
			res.HostKey = &HostKeyInfo{Fingerprint: hk.Presented, KeyType: hk.KeyType, Pinned: hk.Pinned}
		}
		return res
	}
	res.OK = true
	res.Protection = protectionOf(ctx, tg)
	return res
}

// ---- runs ----

// RunCopy is what a run did on one further target.
type RunCopy struct {
	TargetID   *uuid.UUID `json:"targetId,omitempty"`
	Label      string     `json:"label" doc:"The target's name when the run happened."`
	Kind       string     `json:"kind" enum:"local,s3,sftp,webdav"`
	Status     string     `json:"status" enum:"succeeded,failed"`
	Name       string     `json:"name,omitempty"`
	Location   string     `json:"location,omitempty"`
	SizeBytes  *int64     `json:"sizeBytes,omitempty"`
	SHA256     string     `json:"sha256,omitempty"`
	Error      string     `json:"error,omitempty"`
	Warning    string     `json:"warning,omitempty"`
	Protection string     `json:"protection,omitempty" enum:",unknown,none,versioning,object_lock,versioning_object_lock"`
	FinishedAt time.Time  `json:"finishedAt"`
	PrunedAt   *time.Time `json:"prunedAt,omitempty"`
	MissingAt  *time.Time `json:"missingAt,omitempty"`
	// Verify is what reading this copy back after the backup found (M5-S06).
	Verify *VerifyInfo `json:"verify,omitempty"`
}

// loadCopies fills Copies of the runs.
func (s *Scheduler) loadCopies(ctx context.Context, runs []BackupRun) error {
	if len(runs) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(runs))
	at := map[uuid.UUID]int{}
	for i := range runs {
		ids[i] = runs[i].ID
		at[runs[i].ID] = i
		runs[i].Copies = []RunCopy{}
	}
	rows, err := s.o.Pool.Query(ctx, `
		SELECT run_id, target_id, label, kind, status, name, location, size_bytes, sha256, error, warning, protection,
			finished_at, pruned_at, missing_at
		FROM deskdb.backup_run_targets WHERE run_id = ANY($1) ORDER BY finished_at, id`, ids)
	if err != nil {
		return fmt.Errorf("backup: list copies: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var run uuid.UUID
		var c RunCopy
		if err := rows.Scan(&run, &c.TargetID, &c.Label, &c.Kind, &c.Status, &c.Name, &c.Location, &c.SizeBytes, &c.SHA256,
			&c.Error, &c.Warning, &c.Protection, &c.FinishedAt, &c.PrunedAt, &c.MissingAt); err != nil {
			return fmt.Errorf("backup: read copy: %w", err)
		}
		runs[at[run]].Copies = append(runs[at[run]].Copies, c)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	return s.loadVerifications(ctx, runs) // M5-S06
}

// extra is a further target during one run.
type extra struct {
	row  storedTarget
	tg   targets.Target
	up   targets.Upload
	err  error // why the copy failed, nil while it is going well
	done bool  // committed or aborted
}

// openExtras starts an upload to every enabled further target. A target that
// cannot be reached is recorded as failed and left out of the run.
func (s *Scheduler) openExtras(ctx context.Context, name string) ([]*extra, error) {
	stored, err := s.readTargets(ctx)
	if err != nil {
		return nil, err
	}
	var out []*extra
	for _, t := range stored {
		if !t.enabled {
			continue
		}
		e := &extra{row: t}
		out = append(out, e)
		if e.tg, e.err = s.build(ctx, t); e.err != nil {
			e.done = true
			continue
		}
		if e.up, e.err = e.tg.Create(ctx, name); e.err != nil {
			e.done = true
		}
	}
	return out, nil
}

// fanout writes what the engine produces to the primary upload and to every
// further upload. A further upload that fails is dropped and aborted; the
// others go on. Only an error of the primary upload stops the stream.
type fanout struct {
	ctx     context.Context
	primary targets.Upload
	extras  []*extra
}

func (f *fanout) Write(p []byte) (int, error) {
	n, err := f.primary.Write(p)
	if err != nil {
		return n, err
	}
	for _, e := range f.extras {
		if e.done {
			continue
		}
		if _, werr := e.up.Write(p); werr != nil {
			e.err, e.done = werr, true
			e.up.Abort(f.ctx)
		}
	}
	return n, nil
}

func (f *fanout) abortExtras() {
	for _, e := range f.extras {
		if !e.done {
			e.done = true
			e.up.Abort(f.ctx)
		}
	}
}

// commitExtras finishes the further uploads and records what happened to
// each. It returns the failures, as "name: error" lines.
func (s *Scheduler) commitExtras(ctx context.Context, run BackupRun, name string, extras []*extra) []string {
	ctx = context.WithoutCancel(ctx)
	var failed []string
	for _, e := range extras {
		var rec targets.Receipt
		if !e.done {
			rec, e.err = e.up.Commit(ctx)
			e.done = true
		}
		location := ""
		if e.tg != nil {
			location = e.tg.Location(name)
		}
		if e.err != nil {
			msg := clip(e.err.Error(), 2000)
			failed = append(failed, e.row.name+": "+msg)
			s.log.Warn("a further backup target failed", "run", run.ID, "target", e.row.name, "err", e.err)
			if _, err := s.o.Pool.Exec(ctx, `
				INSERT INTO deskdb.backup_run_targets (run_id, target_id, label, kind, status, name, location, error)
				VALUES ($1, $2, $3, $4, 'failed', $5, $6, $7)`, run.ID, e.row.id, e.row.name, e.row.kind, name, location, msg); err != nil {
				s.log.Error("could not record a failed copy", "run", run.ID, "err", err)
			}
			continue
		}
		if _, err := s.o.Pool.Exec(ctx, `
			INSERT INTO deskdb.backup_run_targets (run_id, target_id, label, kind, status, name, location, size_bytes, sha256, warning, protection)
			VALUES ($1, $2, $3, $4, 'succeeded', $5, $6, $7, $8, $9, $10)`,
			run.ID, e.row.id, e.row.name, e.row.kind, name, location, rec.Size, rec.SHA256,
			warningFor(rec, Trailer{}), protectionOf(ctx, e.tg)); err != nil {
			s.log.Error("could not record a copy", "run", run.ID, "err", err)
		}
	}
	return failed
}

// pruneExtras applies the retention to every further target that was usable
// in this run. Failures become the run's warning.
func (s *Scheduler) pruneExtras(ctx context.Context, extras []*extra, r Retention) []string {
	var warnings []string
	for _, e := range extras {
		if e.tg == nil {
			continue
		}
		if err := s.prune(ctx, e.tg, r, "deskdb.backup_run_targets",
			`COALESCE((SELECT v.status FROM deskdb.backup_copy_verifications v WHERE v.run_id = t.run_id AND v.target_id = t.target_id), '')`,
			"target_id = $1", e.row.id); err != nil {
			s.log.Warn("pruning a further backup target failed", "target", e.row.name, "err", err)
			warnings = append(warnings, "Pruning "+e.row.name+" failed: "+err.Error())
		}
	}
	return warnings
}

func (s *Scheduler) raiseOffsite(ctx context.Context, failed []string) {
	if s.o.Alerts == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	if err := s.o.Alerts.Raise(ctx, KeyOffsiteFailed, alerts.SeverityWarning, map[string]any{
		"count": len(failed), "targets": strings.Join(failed, "\n"),
	}); err != nil {
		s.log.Error("could not alert admins about a failed off-site copy", "err", err)
	}
}

// settleOffsiteAlert clears the off-site alert when no target's latest copy failed.
func (s *Scheduler) settleOffsiteAlert(ctx context.Context) {
	if s.o.Alerts == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	var failing int
	err := s.o.Pool.QueryRow(ctx, `
		SELECT count(*) FROM deskdb.backup_targets t WHERE t.enabled AND (
			SELECT status FROM deskdb.backup_run_targets r WHERE r.target_id = t.id ORDER BY finished_at DESC, id DESC LIMIT 1) = 'failed'`).Scan(&failing)
	if err != nil || failing > 0 {
		return
	}
	if err := s.o.Alerts.Clear(ctx, KeyOffsiteFailed); err != nil {
		s.log.Error("could not clear the off-site backup alert", "err", err)
	}
}

// KeyOffsiteFailed is the alert raised while a further target's latest copy failed.
const KeyOffsiteFailed = "backup.offsite_failed"

func init() {
	alerts.Define(alerts.Def{
		Key: KeyOffsiteFailed, Path: "/admin/backups",
		EN: alerts.Text{
			Title: "An off-site backup copy failed",
			Body:  "The backup was stored on this server, but the copy to {count} other target(s) failed:\n{targets}\nUntil a backup reaches them again, a disk loss here loses the backups too.",
		},
		DE: alerts.Text{
			Title: "Eine Off-Site-Kopie des Backups ist fehlgeschlagen",
			Body:  "Das Backup wurde auf diesem Server gespeichert, aber die Kopie auf {count} weitere(s) Ziel(e) ist fehlgeschlagen:\n{targets}\nSolange kein Backup sie wieder erreicht, gehen bei einem Datenträgerausfall hier auch die Backups verloren.",
		},
	})
}
