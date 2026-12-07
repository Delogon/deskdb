package destinations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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

// ProtectionOf asks an S3 target how it protects archives; other kinds say
// nothing ("").
func ProtectionOf(ctx context.Context, tg targets.Target) string {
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

// Stored is a row of deskdb.backup_targets: a further target.
type Stored struct {
	ID        uuid.UUID
	Name      string
	Kind      string
	Enabled   bool
	Values    map[string]string // non-secret
	CreatedAt time.Time
	sealed    []byte
}

// StoredTargets lists the further targets, oldest first.
func (s *Store) StoredTargets(ctx context.Context) ([]Stored, error) {
	rows, err := s.o.Pool.Query(ctx, `
		SELECT id, name, kind, enabled, config, secrets, created_at FROM deskdb.backup_targets ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("backup: list targets: %w", err)
	}
	defer rows.Close()
	var out []Stored
	for rows.Next() {
		var t Stored
		var cfg []byte
		if err := rows.Scan(&t.ID, &t.Name, &t.Kind, &t.Enabled, &cfg, &t.sealed, &t.CreatedAt); err != nil {
			return nil, fmt.Errorf("backup: read target: %w", err)
		}
		if err := json.Unmarshal(cfg, &t.Values); err != nil {
			return nil, fmt.Errorf("backup: read the settings of target %s: %w", t.Name, err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) readTarget(ctx context.Context, id uuid.UUID) (Stored, error) {
	all, err := s.StoredTargets(ctx)
	if err != nil {
		return Stored{}, err
	}
	for _, t := range all {
		if t.ID == id {
			return t, nil
		}
	}
	return Stored{}, kernel.NotFound("backup target")
}

// OpenSecrets returns the secret values of a stored target.
func (s *Store) OpenSecrets(t Stored) (map[string]string, error) {
	out := map[string]string{}
	if len(t.sealed) == 0 {
		return out, nil
	}
	plain, err := s.o.Secrets.Open(t.sealed, targetSecretContext(t.ID))
	if err != nil {
		return nil, fmt.Errorf("the stored credentials of %s cannot be opened (did the secret key change?): %w", t.Name, err)
	}
	if err := json.Unmarshal(plain, &out); err != nil {
		return nil, fmt.Errorf("the stored credentials of %s are damaged: %w", t.Name, err)
	}
	return out, nil
}

// Build makes the target of a stored row. It makes no request.
func (s *Store) Build(ctx context.Context, t Stored) (targets.Target, error) {
	values := map[string]string{}
	for k, v := range t.Values {
		values[k] = v
	}
	sec, err := s.OpenSecrets(t)
	if err != nil {
		return nil, err
	}
	for k, v := range sec {
		values[k] = v
	}
	return targets.Build(ctx, t.Kind, values, targets.Options{S3PartSize: s.o.PartSize})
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
func (s *Store) resolve(existing *Stored, in BackupTargetInput) (plain, secret map[string]string, err error) {
	if _, ok := targets.KindOf(in.Kind); !ok {
		return nil, nil, kernel.Invalid("Choose a kind of target.")
	}
	plain, secret = split(in.Kind, in.Values)
	if existing != nil {
		if existing.Kind != in.Kind {
			return nil, nil, kernel.Invalid("The kind of a target cannot be changed; add a new target instead.")
		}
		old, err := s.OpenSecrets(*existing)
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

func (s *Store) sealSecrets(id uuid.UUID, secret map[string]string) ([]byte, error) {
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

// CreateTarget adds a target to the list and returns its id.
func (s *Store) CreateTarget(ctx context.Context, actor uuid.UUID, in BackupTargetInput) (uuid.UUID, error) {
	name, err := cleanName(in.Name)
	if err != nil {
		return uuid.Nil, err
	}
	plain, secret, err := s.resolve(nil, in)
	if err != nil {
		return uuid.Nil, err
	}
	if err := targets.Validate(in.Kind, merged(plain, secret)); err != nil {
		return uuid.Nil, invalidFromTargets(err)
	}
	id := uuid.Must(uuid.NewV7())
	sealed, err := s.sealSecrets(id, secret)
	if err != nil {
		return uuid.Nil, err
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
		return uuid.Nil, nameTaken(err)
	}
	return id, nil
}

func nameTaken(err error) error {
	if strings.Contains(err.Error(), "backup_targets_name_idx") {
		return kernel.Conflict("Another target has this name.")
	}
	return err
}

// UpdateTarget changes a target. Secret fields the form leaves out keep their value.
func (s *Store) UpdateTarget(ctx context.Context, actor, id uuid.UUID, in BackupTargetInput) error {
	name, err := cleanName(in.Name)
	if err != nil {
		return err
	}
	cur, err := s.readTarget(ctx, id)
	if err != nil {
		return err
	}
	plain, secret, err := s.resolve(&cur, in)
	if err != nil {
		return err
	}
	if err := targets.Validate(in.Kind, merged(plain, secret)); err != nil {
		return invalidFromTargets(err)
	}
	sealed, err := s.sealSecrets(id, secret)
	if err != nil {
		return err
	}
	var changed []string
	for name := range secretNames(in.Kind) {
		if _, given := in.Values[name]; given {
			changed = append(changed, name)
		}
	}
	slices.Sort(changed)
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
		return nameTaken(err)
	}
	return nil
}

// DeleteTarget removes a target from the list. Archives on it stay where they are.
func (s *Store) DeleteTarget(ctx context.Context, actor, id uuid.UUID) error {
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
			Details: map[string]any{"name": cur.Name, "kind": cur.Kind},
		})
	})
	return err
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
func (s *Store) TestTarget(ctx context.Context, actor uuid.UUID, in TargetTestInput) (TargetTestResult, error) {
	var existing *Stored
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

func (s *Store) runTest(ctx context.Context, kind string, values map[string]string) TargetTestResult {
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
	res.Protection = ProtectionOf(ctx, tg)
	return res
}
