// Package automations runs a base's automations: when a trigger fires and
// the conditions hold, the actions run, one after the other, as the
// automation's owner.
//
// Triggers and actions are registries (ARCHITECTURE.md 5.1). A trigger that
// fires on record writes is told about every write in the transaction that
// makes it, through the records module's write hook, and creates a queued run
// in that same transaction; a scheduled trigger is fired by a recurring job.
// Every run is carried out by a job of the queue (docs/JOBS.md). Runs keep
// what fired them and what each step did. docs/AUTOMATIONS.md describes the
// whole engine.
package automations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/mail"
	"github.com/Delogon/deskdb/internal/naming"
	"github.com/Delogon/deskdb/internal/notifications"
	"github.com/Delogon/deskdb/internal/outbound"
	"github.com/Delogon/deskdb/internal/ratelimit"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/tables"
)

// Limits of one automation and one run.
const (
	// MaxActions bounds the steps of one run.
	MaxActions = 25
	// MaxLoopLimit bounds how often an automation's own writes may fire it
	// again in one chain of runs.
	MaxLoopLimit = 5
	// MaxChain bounds a chain of runs, each started by a write of the one
	// before, whatever automations it passes through.
	MaxChain = 8
	// maxRunsPerWrite bounds the runs one write may start, so a large import
	// does not queue an unbounded number of them.
	maxRunsPerWrite = 10_000
	// DefaultChainBudget is Options.ChainBudget when it is not set.
	DefaultChainBudget = 1000
	// DefaultEmailHourly is Options.EmailHourly when it is not set.
	DefaultEmailHourly = 200
)

// Bases reads a base without checking who asks.
type Bases interface {
	Load(ctx context.Context, baseID uuid.UUID) (api.Base, error)
}

// Views reads a view as a member sees it.
type Views interface {
	Get(ctx context.Context, actor auth.Actor, id uuid.UUID) (api.View, error)
}

// Options tunes the engine. Zero values select the defaults.
type Options struct {
	// RunTimeout bounds one run. Default 60s.
	RunTimeout time.Duration
	// KeepRuns is how long the run history is kept. Default 30 days.
	KeepRuns time.Duration
	// AlertAfter is how many runs in a row must fail before the owner is
	// told. Default 3.
	AlertAfter int
	// ChainBudget is how many runs one chain, started by a change nobody's
	// automation made, may start in all. Default 1000.
	ChainBudget int
	// EmailHourly is how many e-mails to addresses outside the workspace
	// the automations of one workspace may send in an hour. Default 200.
	EmailHourly int
	Log         *slog.Logger
}

// Service stores automations and runs them.
type Service struct {
	pool    *pgxpool.Pool
	authz   *authz.Service
	bases   Bases
	tables  *tables.Service
	records *records.Service
	views   Views
	opts    Options
	log     *slog.Logger

	triggers map[string]Trigger
	actions  map[string]Action

	runKind jobs.Kind[runArgs]

	// What Connect adds: the ways out of the base.
	mail     *mail.Service
	notifier *notifications.Service
	outbound *outbound.Client
	keyring  *secrets.Keyring
	origin   string
	hooks    *ratelimit.Limiter

	// What SetPages adds: the buttons of pages.
	pages   Pages
	presses *ratelimit.Limiter
}

// New creates the service, registers the built-in triggers and actions, and
// registers its jobs on the queue. Call it before the queue starts.
func New(pool *pgxpool.Pool, az *authz.Service, bases Bases, tablesSvc *tables.Service, recordsSvc *records.Service, views Views, queue *jobs.Queue, opts Options) (*Service, error) {
	if opts.RunTimeout <= 0 {
		opts.RunTimeout = time.Minute
	}
	if opts.KeepRuns <= 0 {
		opts.KeepRuns = 30 * 24 * time.Hour
	}
	if opts.AlertAfter <= 0 {
		opts.AlertAfter = 3
	}
	if opts.ChainBudget <= 0 {
		opts.ChainBudget = DefaultChainBudget
	}
	if opts.EmailHourly <= 0 {
		opts.EmailHourly = DefaultEmailHourly
	}
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}
	s := &Service{
		pool: pool, authz: az, bases: bases, tables: tablesSvc, records: recordsSvc, views: views,
		opts: opts, log: opts.Log,
		triggers: map[string]Trigger{}, actions: map[string]Action{},
		hooks:   ratelimit.New(hookRequestsPerMinute, hookRequestsPerMinute/2),
		presses: ratelimit.New(pressesPerMinute, pressesPerMinute),
	}
	registerBuiltins(s)

	s.runKind = jobs.Register(queue, "automations.run", jobs.KindOptions{
		// Actions are not retried: a run that failed says so in its history.
		// The attempts left cover a worker that died, and the next attempt
		// records that the run was interrupted.
		MaxAttempts: 3,
		Timeout:     opts.RunTimeout + 30*time.Second,
	}, s.runJob)
	schedule := jobs.Register(queue, "automations.schedule", jobs.KindOptions{MaxAttempts: 1, Timeout: time.Minute},
		func(ctx context.Context, _ jobs.Job[struct{}]) error { return s.FireSchedules(ctx) })
	if err := schedule.Every("automations-schedule", "* * * * *", struct{}{}); err != nil {
		return nil, err
	}
	prune := jobs.Register(queue, "automations.prune", jobs.KindOptions{MaxAttempts: 3, ReadOnly: jobs.ReadOnlyKeep},
		func(ctx context.Context, _ jobs.Job[struct{}]) error {
			_, err := s.PruneRuns(ctx)
			return err
		})
	if err := prune.Every("automations-prune", "20 4 * * *", struct{}{}); err != nil {
		return nil, err
	}
	return s, nil
}

// Outside is what the actions that reach outside the base, and the webhook
// trigger, need. Every field is required.
type Outside struct {
	Mail          *mail.Service
	Notifications *notifications.Service
	// Outbound is the guarded HTTP client url.call goes through.
	Outbound *outbound.Client
	// Secrets seals webhook trigger tokens and secret headers. Without it
	// they cannot be saved; the other types work.
	Secrets *secrets.Keyring
	// PublicOrigin is where the server is reached, for webhook trigger URLs.
	PublicOrigin string
}

// Connect registers the triggers and actions that reach outside the base:
// webhook.received, email.send, url.call and user.notify, and turns on
// failure alerts. Call it once, while the app is built, after the
// notification service exists.
func (s *Service) Connect(o Outside) {
	s.mail, s.notifier, s.outbound, s.keyring = o.Mail, o.Notifications, o.Outbound, o.Secrets
	s.origin = strings.TrimRight(o.PublicOrigin, "/")
	s.RegisterTrigger(TriggerWebhookReceived, webhookTrigger{})
	s.RegisterAction(ActionEmailSend, emailAction{})
	s.RegisterAction(ActionURLCall, urlAction{})
	s.RegisterAction(ActionUserNotify, notifyAction{})
}

// RegisterTrigger adds a type of trigger. Call it while the app is built.
// It panics on a duplicate type, a programming error.
func (s *Service) RegisterTrigger(typ string, t Trigger) {
	if _, dup := s.triggers[typ]; dup {
		panic("automations: trigger " + typ + " is registered twice")
	}
	s.triggers[typ] = t
}

// RegisterAction adds a type of action. Call it while the app is built. It
// panics on a duplicate type, a programming error.
func (s *Service) RegisterAction(typ string, a Action) {
	if _, dup := s.actions[typ]; dup {
		panic("automations: action " + typ + " is registered twice")
	}
	s.actions[typ] = a
}

// ------------------------------------------------------------- storage

// stored is an automation as the table holds it.
type stored struct {
	api.Automation
	WorkspaceID uuid.UUID
	// sealed holds the secret values (secrets.go); hookHash finds the
	// automation from its webhook URL.
	sealed   []byte
	hookHash []byte
}

const columns = `id, workspace_id, base_id, name, enabled, owner_id, trigger, conditions, actions,
	loop_limit, next_run_at, created_at, updated_at, secrets, hook_token_hash, include_personal_data`

func scan(row pgx.Row) (stored, error) {
	var a stored
	var trigger, actions []byte
	var conditions []byte
	err := row.Scan(&a.ID, &a.WorkspaceID, &a.BaseID, &a.Name, &a.Enabled, &a.OwnerID, &trigger, &conditions,
		&actions, &a.LoopLimit, &a.NextRunAt, &a.CreatedAt, &a.UpdatedAt, &a.sealed, &a.hookHash, &a.IncludePersonalData)
	if errors.Is(err, pgx.ErrNoRows) {
		return stored{}, kernel.NotFound("automation")
	}
	if err != nil {
		return stored{}, fmt.Errorf("automations: read: %w", err)
	}
	if err := json.Unmarshal(trigger, &a.Trigger); err != nil {
		return stored{}, fmt.Errorf("automations: read trigger: %w", err)
	}
	if len(conditions) > 0 && string(conditions) != "null" {
		a.Conditions = &api.Filter{}
		if err := json.Unmarshal(conditions, a.Conditions); err != nil {
			return stored{}, fmt.Errorf("automations: read conditions: %w", err)
		}
	}
	if err := json.Unmarshal(actions, &a.Actions); err != nil {
		return stored{}, fmt.Errorf("automations: read actions: %w", err)
	}
	if a.Actions == nil {
		a.Actions = []api.AutomationAction{}
	}
	a.CreatedAt, a.UpdatedAt = a.CreatedAt.UTC(), a.UpdatedAt.UTC()
	if a.NextRunAt != nil {
		next := a.NextRunAt.UTC()
		a.NextRunAt = &next
	}
	return a, nil
}

func load(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, id uuid.UUID, lock bool) (stored, error) {
	sql := `SELECT ` + columns + ` FROM deskdb.automations WHERE id = $1`
	if lock {
		sql += ` FOR UPDATE`
	}
	return scan(q.QueryRow(ctx, sql, id))
}

// base returns a live base for a member whose role allows managing
// automations.
func (s *Service) base(ctx context.Context, actor auth.Actor, baseID uuid.UUID) (api.Base, error) {
	b, err := s.bases.Load(ctx, baseID)
	if err != nil {
		return api.Base{}, err
	}
	// The member's role in this base decides, not their workspace role.
	if err := s.authz.CheckIn(ctx, actor.UserID, b.WorkspaceID, b.ID, authz.ActionAutomationManage); err != nil {
		return api.Base{}, err
	}
	return b, nil
}

// List returns a base's automations, oldest first.
func (s *Service) List(ctx context.Context, actor auth.Actor, baseID uuid.UUID) ([]api.Automation, error) {
	b, err := s.base(ctx, actor, baseID)
	if err != nil {
		return nil, err
	}
	v, err := s.seeingFor(ctx, actor, b.WorkspaceID, b.ID)
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+columns+` FROM deskdb.automations
		WHERE base_id = $1 ORDER BY created_at, id`, baseID)
	if err != nil {
		return nil, fmt.Errorf("automations: list: %w", err)
	}
	defer rows.Close()
	found := []stored{}
	for rows.Next() {
		a, err := scan(rows)
		if err != nil {
			return nil, err
		}
		found = append(found, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]api.Automation, 0, len(found))
	for _, a := range found {
		if v.hides(a.Automation) {
			continue
		}
		p, err := s.present(a)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// Get returns one automation.
func (s *Service) Get(ctx context.Context, actor auth.Actor, id uuid.UUID) (api.Automation, error) {
	a, err := s.authorized(ctx, s.pool, actor, id, false)
	if err != nil {
		return api.Automation{}, err
	}
	return s.present(a)
}

// authorized loads an automation of a live base for a member whose role
// allows managing automations. A stranger is told it does not exist.
func (s *Service) authorized(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, actor auth.Actor, id uuid.UUID, lock bool) (stored, error) {
	a, err := load(ctx, q, id, lock)
	if err != nil {
		return stored{}, err
	}
	b, err := s.base(ctx, actor, a.BaseID)
	if err != nil {
		return stored{}, err
	}
	// An automation that names a table or field hidden from the member does
	// not exist for them.
	v, err := s.seeingFor(ctx, actor, b.WorkspaceID, b.ID)
	if err != nil {
		return stored{}, err
	}
	if v.hides(a.Automation) {
		return stored{}, kernel.NotFound("automation")
	}
	return a, nil
}

// Create stores a new automation, owned by the actor.
func (s *Service) Create(ctx context.Context, actor auth.Actor, baseID uuid.UUID, in api.AutomationInput) (api.Automation, error) {
	b, err := s.base(ctx, actor, baseID)
	if err != nil {
		return api.Automation{}, err
	}
	name, err := naming.Clean(in.Name)
	if err != nil {
		return api.Automation{}, err
	}
	a := stored{WorkspaceID: b.WorkspaceID, Automation: api.Automation{
		ID: kernel.NewID(), BaseID: baseID, Name: name, Enabled: in.Enabled, OwnerID: &actor.UserID,
		Trigger: in.Trigger, Conditions: normalConditions(in.Conditions), Actions: in.Actions, LoopLimit: in.LoopLimit,
		IncludePersonalData: in.IncludePersonalData,
	}}
	if a.Actions == nil {
		a.Actions = []api.AutomationAction{}
	}
	if err := s.validate(ctx, actor, &a, false); err != nil {
		return api.Automation{}, err
	}
	if err := s.sealSecrets(&a, nil, nil, false); err != nil {
		return api.Automation{}, err
	}
	s.schedule(&a, time.Now())

	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.insert(ctx, tx, actor, a); err != nil {
			return err
		}
		if err := s.audit(ctx, tx, actor, a, audit.AutomationCreate, nil); err != nil {
			return err
		}
		if a.IncludePersonalData {
			if err := s.audit(ctx, tx, actor, a, audit.PersonalPayloadSet, map[string]any{"include": true}); err != nil {
				return err
			}
		}
		if a.Enabled {
			return s.audit(ctx, tx, actor, a, audit.AutomationEnable, nil)
		}
		return nil
	})
	if err != nil {
		return api.Automation{}, err
	}
	return s.Get(ctx, actor, a.ID)
}

func (s *Service) insert(ctx context.Context, tx pgx.Tx, actor auth.Actor, a stored) error {
	trigger, conditions, actions, err := encode(a.Automation)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO deskdb.automations (id, workspace_id, base_id, name, enabled, owner_id, trigger_type,
			trigger_table_id, trigger, conditions, actions, loop_limit, next_run_at, created_by, secrets,
			hook_token_hash, include_personal_data)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $6, $14, $15, $16)`,
		a.ID, a.WorkspaceID, a.BaseID, a.Name, a.Enabled, actor.UserID, a.Trigger.Type,
		s.watchedTable(a.Trigger), trigger, conditions, actions, a.LoopLimit, a.NextRunAt, a.sealed, a.hookHash,
		a.IncludePersonalData)
	if err != nil {
		return fmt.Errorf("automations: create: %w", err)
	}
	return nil
}

func encode(a api.Automation) (trigger, conditions, actions []byte, err error) {
	if trigger, err = json.Marshal(a.Trigger); err != nil {
		return nil, nil, nil, err
	}
	if a.Conditions != nil {
		if conditions, err = json.Marshal(a.Conditions); err != nil {
			return nil, nil, nil, err
		}
	}
	if actions, err = json.Marshal(a.Actions); err != nil {
		return nil, nil, nil, err
	}
	return trigger, conditions, actions, nil
}

// normalConditions treats an empty group as no conditions at all.
func normalConditions(f *api.Filter) *api.Filter {
	if f == nil || ((f.Operator == "and" || f.Operator == "or") && len(f.Args) == 0) {
		return nil
	}
	return f
}

// watchedTable is the table whose writes may fire the trigger.
func (s *Service) watchedTable(t api.AutomationTrigger) *uuid.UUID {
	if _, ok := s.triggers[t.Type].(WriteTrigger); ok {
		return t.TableID
	}
	return nil
}

// schedule sets when a scheduled trigger fires next, or clears it.
func (s *Service) schedule(a *stored, now time.Time) {
	a.NextRunAt = nil
	st, ok := s.triggers[a.Trigger.Type].(ScheduleTrigger)
	if !ok || !a.Enabled {
		return
	}
	if next, err := st.Next(a.Trigger, now); err == nil {
		next = next.UTC()
		a.NextRunAt = &next
	}
}

// Update changes an automation. Whoever changes what it does, or turns it on,
// becomes its owner, so it never acts with more rights than the last person
// who set it up.
func (s *Service) Update(ctx context.Context, actor auth.Actor, id uuid.UUID, patch api.AutomationPatch) (api.Automation, error) {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		a, err := s.authorized(ctx, tx, actor, id, true)
		if err != nil {
			return err
		}
		wasEnabled := a.Enabled
		before := slices.Clone(a.Actions)
		configured := false
		if patch.Name != nil {
			if a.Name, err = naming.Clean(*patch.Name); err != nil {
				return err
			}
		}
		if patch.Trigger != nil {
			a.Trigger, configured = *patch.Trigger, true
		}
		if patch.Conditions != nil {
			a.Conditions, configured = normalConditions(patch.Conditions), true
		}
		if patch.Actions != nil {
			a.Actions, configured = *patch.Actions, true
			if a.Actions == nil {
				a.Actions = []api.AutomationAction{}
			}
		}
		if patch.LoopLimit != nil {
			a.LoopLimit, configured = *patch.LoopLimit, true
		}
		includeBefore := a.IncludePersonalData
		if patch.IncludePersonalData != nil && *patch.IncludePersonalData != a.IncludePersonalData {
			a.IncludePersonalData, configured = *patch.IncludePersonalData, true
		}
		if patch.Enabled != nil {
			a.Enabled = *patch.Enabled
		}
		if configured || (a.Enabled && !wasEnabled) {
			a.OwnerID = &actor.UserID
		}
		// A rename or turning it off must work even when the base changed
		// under the automation; what it does is checked whenever that changes
		// or it is turned on.
		if configured || (a.Enabled && !wasEnabled) {
			if err := s.validate(ctx, actor, &a, false); err != nil {
				return err
			}
		}
		// A webhook trigger without a URL (a copy made by a snapshot fork,
		// which cannot carry the source's token) gets one when it is turned on.
		renew := a.Enabled && !wasEnabled && a.Trigger.Type == TriggerWebhookReceived && len(a.hookHash) == 0
		if configured || renew {
			previous, err := s.openSecrets(a)
			if err != nil {
				return err
			}
			if err := s.sealSecrets(&a, previous, before, false); err != nil {
				return err
			}
		}
		if configured || a.Enabled != wasEnabled {
			s.schedule(&a, time.Now())
		}
		if err := s.store(ctx, tx, a); err != nil {
			return err
		}
		if configured || patch.Name != nil {
			if err := s.audit(ctx, tx, actor, a, audit.AutomationUpdate, nil); err != nil {
				return err
			}
		}
		if a.IncludePersonalData != includeBefore {
			if err := s.audit(ctx, tx, actor, a, audit.PersonalPayloadSet, map[string]any{"include": a.IncludePersonalData}); err != nil {
				return err
			}
		}
		switch {
		case a.Enabled && !wasEnabled:
			return s.audit(ctx, tx, actor, a, audit.AutomationEnable, nil)
		case !a.Enabled && wasEnabled:
			return s.audit(ctx, tx, actor, a, audit.AutomationDisable, nil)
		}
		return nil
	})
	if err != nil {
		return api.Automation{}, err
	}
	return s.Get(ctx, actor, id)
}

// RotateWebhook gives a webhook.received trigger a new URL and signing
// secret. The old URL stops working at once.
func (s *Service) RotateWebhook(ctx context.Context, actor auth.Actor, id uuid.UUID) (api.Automation, error) {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		a, err := s.authorized(ctx, tx, actor, id, true)
		if err != nil {
			return err
		}
		if a.Trigger.Type != TriggerWebhookReceived {
			return kernel.Invalid("Only a webhook trigger has a URL.")
		}
		previous, err := s.openSecrets(a)
		if err != nil {
			return err
		}
		if err := s.sealSecrets(&a, previous, a.Actions, true); err != nil {
			return err
		}
		if err := s.store(ctx, tx, a); err != nil {
			return err
		}
		return s.audit(ctx, tx, actor, a, audit.AutomationWebhookRotate, nil)
	})
	if err != nil {
		return api.Automation{}, err
	}
	return s.Get(ctx, actor, id)
}

// store writes a changed automation.
func (s *Service) store(ctx context.Context, tx pgx.Tx, a stored) error {
	trigger, conditions, actions, err := encode(a.Automation)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE deskdb.automations SET name = $2, enabled = $3, owner_id = $4, trigger_type = $5,
			trigger_table_id = $6, trigger = $7, conditions = $8, actions = $9, loop_limit = $10,
			next_run_at = $11, secrets = $12, hook_token_hash = $13, include_personal_data = $14, updated_at = now()
		WHERE id = $1`,
		a.ID, a.Name, a.Enabled, a.OwnerID, a.Trigger.Type, s.watchedTable(a.Trigger),
		trigger, conditions, actions, a.LoopLimit, a.NextRunAt, a.sealed, a.hookHash, a.IncludePersonalData); err != nil {
		return fmt.Errorf("automations: update: %w", err)
	}
	return nil
}

// Delete removes an automation and its run history. Queued runs are dropped.
func (s *Service) Delete(ctx context.Context, actor auth.Actor, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		a, err := s.authorized(ctx, tx, actor, id, true)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.automations WHERE id = $1`, id); err != nil {
			return fmt.Errorf("automations: delete: %w", err)
		}
		return s.audit(ctx, tx, actor, a, audit.AutomationDelete, nil)
	})
}

func (s *Service) audit(ctx context.Context, tx pgx.Tx, actor auth.Actor, a stored, action audit.Action, details map[string]any) error {
	if details == nil {
		details = map[string]any{}
	}
	details["name"] = a.Name
	details["baseId"] = a.BaseID
	details["trigger"] = a.Trigger.Type
	return audit.Record(ctx, tx, audit.Entry{
		WorkspaceID: &a.WorkspaceID, ActorID: &actor.UserID, Action: action,
		ObjectType: "automation", ObjectID: a.ID.String(),
		IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx), Details: details,
	})
}
