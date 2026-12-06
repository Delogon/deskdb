// Package settings keeps the instance's settings: key/value pairs in
// deskdb.instance_settings that the admin panel changes at run time.
//
// Every setting is declared with a Def: its key, type, default and the
// environment variable, if any, that takes precedence over the stored value.
// A value is validated against its Def before it is stored, and read back
// through typed accessors (String, Int, Bool, Strings) that fall back to the
// default. Reads go through a small cache that every write invalidates.
//
// A module adds a setting by calling Store.Define with a Def at wiring time;
// the admin API then lists, validates and audits it with no further code.
package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Kind is the type of a setting's value.
type Kind string

// The kinds of value a setting can hold.
const (
	KindString  Kind = "string"
	KindInt     Kind = "int"
	KindBool    Kind = "bool"
	KindEnum    Kind = "enum"
	KindStrings Kind = "strings"
)

// Def declares one setting.
type Def struct {
	// Key names the setting, such as "registration.mode".
	Key  string
	Kind Kind
	// Default is the value while nothing is stored: a string, int64, bool or
	// []string matching Kind.
	Default any
	// Choices are the allowed values of a KindEnum setting.
	Choices []string
	// Min and Max bound a KindInt setting; Max 0 means no upper bound.
	Min, Max int64
	// Check, when set, validates a value after the kind's own checks and may
	// return it normalised.
	Check func(v any) (any, error)
	// Env names the environment variable that takes precedence, for display.
	Env string
	// Description is shown next to the setting.
	Description string
	// Owner names the admin section that changes this setting, such as
	// "email". A setting with an owner is changed only through that section,
	// which checks its fields together (the mail host with its password, a
	// backup passphrase with the encryption). The generic settings endpoint
	// neither lists nor changes it.
	Owner string
}

// Lock is a value the environment forces. Env names its variable.
type Lock struct {
	Env   string
	Value any
}

// Value is a setting as the admin API reports it.
type Value struct {
	Key string
	// Value is the effective value: the lock, else the stored value, else
	// the default.
	Value   any
	Default any
	// Stored reports whether a value is stored (it may be hidden by a lock).
	Stored bool
	Locked bool
	Env    string
	Def    Def
}

// cacheTTL bounds how stale a read can be when another process wrote.
const cacheTTL = 15 * time.Second

// Store reads and writes the settings.
type Store struct {
	pool  *pgxpool.Pool
	locks map[string]Lock

	mu       sync.RWMutex
	defs     map[string]Def
	cache    map[string]any
	loadedAt time.Time
	// gen counts invalidations: a load that began before one must not put
	// what it read into the cache, or a write would be undone until cacheTTL.
	gen uint64
	now func() time.Time
}

// New creates the store. locks holds the values the environment forces.
func New(pool *pgxpool.Pool, locks map[string]Lock) *Store {
	return &Store{pool: pool, locks: maps.Clone(locks), defs: map[string]Def{}, now: time.Now}
}

// Define declares a setting. It panics on a malformed or repeated Def, which
// is a programming error found at start-up.
func (s *Store) Define(d Def) {
	if d.Key == "" || d.Default == nil {
		panic("settings: a setting needs a key and a default")
	}
	if _, err := s.parse(d, d.Default); err != nil {
		panic(fmt.Sprintf("settings: the default of %s is invalid: %v", d.Key, err))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, dup := s.defs[d.Key]; dup {
		panic("settings: " + d.Key + " is defined twice")
	}
	s.defs[d.Key] = d
}

// Defs lists the declared settings by key.
func (s *Store) Defs() []Def {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Def, 0, len(s.defs))
	for _, d := range s.defs {
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b Def) int { return strings.Compare(a.Key, b.Key) })
	return out
}

// Owner returns the section that owns a setting, or "" when the generic
// settings endpoint may change it. An unknown key has no owner.
func (s *Store) Owner(key string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.defs[key].Owner
}

func (s *Store) def(key string) (Def, error) {
	s.mu.RLock()
	d, ok := s.defs[key]
	s.mu.RUnlock()
	if !ok {
		return Def{}, kernel.NotFound("setting")
	}
	return d, nil
}

// parse validates a raw JSON-decoded value against the Def and returns it in
// its canonical Go form: string, int64, bool or []string.
func (s *Store) parse(d Def, raw any) (any, error) {
	var out any
	switch d.Kind {
	case KindString:
		str, ok := raw.(string)
		if !ok {
			return nil, kernel.Invalid("This setting is text.")
		}
		out = strings.TrimSpace(str)
	case KindEnum:
		str, ok := raw.(string)
		if !ok || !slices.Contains(d.Choices, str) {
			return nil, kernel.Invalid("Choose one of: " + strings.Join(d.Choices, ", ") + ".")
		}
		out = str
	case KindBool:
		b, ok := raw.(bool)
		if !ok {
			return nil, kernel.Invalid("This setting is on or off.")
		}
		out = b
	case KindInt:
		n, ok := asInt(raw)
		if !ok {
			return nil, kernel.Invalid("This setting is a whole number.")
		}
		if n < d.Min || (d.Max != 0 && n > d.Max) {
			if d.Max != 0 {
				return nil, kernel.Invalid(fmt.Sprintf("Enter a number from %d to %d.", d.Min, d.Max))
			}
			return nil, kernel.Invalid(fmt.Sprintf("Enter a number of at least %d.", d.Min))
		}
		out = n
	case KindStrings:
		list, ok := asStrings(raw)
		if !ok {
			return nil, kernel.Invalid("This setting is a list of text values.")
		}
		out = list
	default:
		return nil, fmt.Errorf("settings: %s has the unknown kind %q", d.Key, d.Kind)
	}
	if d.Check != nil {
		return d.Check(out)
	}
	return out, nil
}

func asInt(raw any) (int64, bool) {
	switch v := raw.(type) {
	case int64:
		return v, true
	case int:
		return int64(v), true
	case float64:
		if v == float64(int64(v)) {
			return int64(v), true
		}
	case json.Number:
		n, err := v.Int64()
		return n, err == nil
	}
	return 0, false
}

func asStrings(raw any) ([]string, bool) {
	switch v := raw.(type) {
	case []string:
		return slices.Clone(v), true
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			str, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, str)
		}
		return out, true
	}
	return nil, false
}

// load refreshes the cache when it is empty or older than cacheTTL.
func (s *Store) load(ctx context.Context) (map[string]any, error) {
	s.mu.RLock()
	if s.cache != nil && s.now().Sub(s.loadedAt) < cacheTTL {
		c := s.cache
		s.mu.RUnlock()
		return c, nil
	}
	gen := s.gen
	s.mu.RUnlock()

	rows, err := s.pool.Query(ctx, `SELECT key, value FROM deskdb.instance_settings`)
	if err != nil {
		return nil, fmt.Errorf("settings: read: %w", err)
	}
	defer rows.Close()
	fresh := map[string]any{}
	for rows.Next() {
		var key string
		var raw []byte
		if err := rows.Scan(&key, &raw); err != nil {
			return nil, fmt.Errorf("settings: scan: %w", err)
		}
		d, err := s.def(key)
		if err != nil {
			continue // a setting that a newer or older version knew
		}
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			continue
		}
		if parsed, err := s.parse(d, v); err == nil {
			fresh[key] = parsed
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("settings: read: %w", err)
	}
	s.mu.Lock()
	if s.gen == gen {
		s.cache, s.loadedAt = fresh, s.now()
	}
	s.mu.Unlock()
	return fresh, nil
}

// invalidate drops the cache; the next read loads again.
func (s *Store) invalidate() {
	s.mu.Lock()
	s.cache = nil
	s.gen++
	s.mu.Unlock()
}

// Reload drops the cache, so the next read sees what the database holds now.
// Writes through Update do it themselves; this is for a change made outside,
// such as a restore or a test.
func (s *Store) Reload() { s.invalidate() }

// Get returns the setting with its effective value.
func (s *Store) Get(ctx context.Context, key string) (Value, error) {
	d, err := s.def(key)
	if err != nil {
		return Value{}, err
	}
	stored, err := s.load(ctx)
	if err != nil {
		return Value{}, err
	}
	v := Value{Key: key, Value: d.Default, Default: d.Default, Env: d.Env, Def: d}
	if sv, ok := stored[key]; ok {
		v.Value, v.Stored = sv, true
	}
	if l, ok := s.locks[key]; ok {
		v.Value, v.Locked = l.Value, true
		if l.Env != "" {
			v.Env = l.Env
		}
	}
	return v, nil
}

// All returns every declared setting, by key.
func (s *Store) All(ctx context.Context) ([]Value, error) {
	defs := s.Defs()
	out := make([]Value, 0, len(defs))
	for _, d := range defs {
		v, err := s.Get(ctx, d.Key)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// The typed accessors panic when the key is not of the kind asked for: that
// is a programming error.

// String returns a KindString or KindEnum setting.
func (s *Store) String(ctx context.Context, key string) (string, error) {
	v, err := s.Get(ctx, key)
	if err != nil {
		return "", err
	}
	str, ok := v.Value.(string)
	if !ok {
		panic("settings: " + key + " is not a string")
	}
	return str, nil
}

// Int returns a KindInt setting.
func (s *Store) Int(ctx context.Context, key string) (int64, error) {
	v, err := s.Get(ctx, key)
	if err != nil {
		return 0, err
	}
	n, ok := asInt(v.Value)
	if !ok {
		panic("settings: " + key + " is not a number")
	}
	return n, nil
}

// Bool returns a KindBool setting.
func (s *Store) Bool(ctx context.Context, key string) (bool, error) {
	v, err := s.Get(ctx, key)
	if err != nil {
		return false, err
	}
	b, ok := v.Value.(bool)
	if !ok {
		panic("settings: " + key + " is not a boolean")
	}
	return b, nil
}

// Strings returns a KindStrings setting.
func (s *Store) Strings(ctx context.Context, key string) ([]string, error) {
	v, err := s.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	list, ok := asStrings(v.Value)
	if !ok {
		panic("settings: " + key + " is not a list")
	}
	return list, nil
}

// Update validates and stores several settings at once, all or none, and
// records one admin.setting_update event for each. A setting that the
// environment sets cannot be changed.
func (s *Store) Update(ctx context.Context, actorID uuid.UUID, changes map[string]any) error {
	if len(changes) == 0 {
		return nil
	}
	parsed := make(map[string]any, len(changes))
	for key, raw := range changes {
		d, err := s.def(key)
		if err != nil {
			return err
		}
		if l, locked := s.locks[key]; locked {
			env := l.Env
			if env == "" {
				env = d.Env
			}
			return kernel.Conflict(fmt.Sprintf("%s is set by the environment (%s) and cannot be changed here.", key, env))
		}
		v, err := s.parse(d, raw)
		if err != nil {
			var inv *kernel.InvalidError
			if errors.As(err, &inv) {
				return &kernel.InvalidError{Reason: key + ": " + inv.Reason, Field: key}
			}
			return err
		}
		parsed[key] = v
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, key := range slices.Sorted(maps.Keys(parsed)) {
			var before []byte
			err := tx.QueryRow(ctx, `SELECT value FROM deskdb.instance_settings WHERE key = $1 FOR UPDATE`, key).Scan(&before)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("settings: read %s: %w", key, err)
			}
			encoded, err := json.Marshal(parsed[key])
			if err != nil {
				return fmt.Errorf("settings: encode %s: %w", key, err)
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO deskdb.instance_settings (key, value, updated_by) VALUES ($1, $2, $3)
				ON CONFLICT (key) DO UPDATE SET value = $2, updated_by = $3, updated_at = now()`,
				key, encoded, actorID); err != nil {
				return fmt.Errorf("settings: write %s: %w", key, err)
			}
			details := map[string]any{"key": key, "to": parsed[key]}
			if before != nil {
				var old any
				if json.Unmarshal(before, &old) == nil {
					details["from"] = old
				}
			}
			if err := audit.Record(ctx, tx, audit.Entry{
				ActorID: &actorID, Action: audit.AdminSettingUpdate, ObjectType: "setting", ObjectID: key, Details: details,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	s.invalidate()
	return err
}

var domainPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

// CleanDomains normalises a list of e-mail domains: lower case, no leading
// "@", no duplicates. It is the Check of a domain-list setting.
func CleanDomains(v any) (any, error) {
	list, _ := v.([]string)
	out := make([]string, 0, len(list))
	for _, raw := range list {
		d := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "@"))
		if d == "" {
			continue
		}
		if len(d) > 253 || !domainPattern.MatchString(d) {
			return nil, kernel.Invalid(fmt.Sprintf("%q is not a domain name such as example.org.", raw))
		}
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out, nil
}
