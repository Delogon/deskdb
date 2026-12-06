package ai

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbound"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/settings"
	"github.com/Delogon/deskdb/internal/tlsseen"
)

// ClassAI is the name under which the key exchange of calls to the provider
// is recorded (tlsseen). The integration lists it in tlsseen.Classes.
const ClassAI = tlsseen.ClassAI

// secretContext binds the sealed API key to its purpose.
const secretContext = "deskdb.ai_secret"

// Raiser is the part of the instance alerts the layer uses.
type Raiser interface {
	Raise(ctx context.Context, key string, sev alerts.Severity, args map[string]any) error
	Clear(ctx context.Context, key string) error
}

// PersonalFields tells which of some fields are personal data. A19 provides
// the implementation; until then no field is personal.
type PersonalFields interface {
	// Personal returns those of fieldIDs that are personal (flagged, in a
	// flagged table, or computed from a personal field).
	Personal(ctx context.Context, fieldIDs []uuid.UUID) (personal []uuid.UUID, err error)
	// PersonalFieldsHiddenFrom returns those of fieldIDs that are personal
	// and that the actor does not get in clear (hidden or reduced).
	PersonalFieldsHiddenFrom(ctx context.Context, actor auth.Actor, fieldIDs []uuid.UUID) ([]uuid.UUID, error)
}

type noPersonalFields struct{}

func (noPersonalFields) Personal(context.Context, []uuid.UUID) ([]uuid.UUID, error) { return nil, nil }

func (noPersonalFields) PersonalFieldsHiddenFrom(context.Context, auth.Actor, []uuid.UUID) ([]uuid.UUID, error) {
	return nil, nil
}

// Options are what New needs.
type Options struct {
	Pool     *pgxpool.Pool
	Settings *settings.Store
	// Secrets seals the API key. Nil: a key cannot be stored.
	Secrets *secrets.Keyring
	Authz   *authz.Service
	// Alerts raises the admin alert when a budget is spent. May be nil.
	Alerts Raiser
	// Public reaches public addresses only (plus the operator's allow-list).
	// Private additionally reaches private and loopback addresses; it is used
	// only for the one host an admin confirmed. When Private is nil, no
	// private host can be confirmed.
	Public, Private *outbound.Client
	// Now returns the current time. Nil: time.Now.
	Now func() time.Time
}

// Service is the AI layer: settings, the provider, usage and budgets.
type Service struct {
	pool     *pgxpool.Pool
	settings *settings.Store
	secrets  *secrets.Keyring
	authz    *authz.Service
	alerts   Raiser
	pub, prv *outbound.Client
	now      func() time.Time

	noSchema atomic.Bool
	wait     time.Duration

	mu       sync.Mutex
	personal PersonalFields
	notifier OwnerNotifier
	raised   map[string]bool
}

// New creates the service. It makes no request.
func New(o Options) *Service {
	s := &Service{
		pool: o.Pool, settings: o.Settings, secrets: o.Secrets, authz: o.Authz, alerts: o.Alerts,
		pub: o.Public, prv: o.Private, now: o.Now, wait: retryWait,
		personal: noPersonalFields{}, raised: map[string]bool{},
	}
	if s.now == nil {
		s.now = time.Now
	}
	return s
}

// privateRanges are the networks a confirmed host may be in. Link-local
// addresses are left out, so that a confirmed name cannot be turned towards a
// cloud metadata service.
var privateRanges = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"), netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fc00::/7"), netip.MustParsePrefix("::1/128"),
}

// NewClients builds the two outbound clients from the instance's outbound
// configuration: the guarded one, and one that also reaches private
// networks (used only for a host an admin confirmed).
func NewClients(base outbound.Config) (public, private *outbound.Client) {
	base.Timeout = DefaultTimeout
	base.MaxResponseBytes = MaxResponseBytes
	base.TLSClass = ClassAI
	public = outbound.New(base)
	base.Allow = append(append([]netip.Prefix(nil), base.Allow...), privateRanges...)
	private = outbound.New(base)
	return public, private
}

// SetPersonalFields sets what decides which fields are personal data (A19).
func (s *Service) SetPersonalFields(p PersonalFields) {
	if p == nil {
		p = noPersonalFields{}
	}
	s.mu.Lock()
	s.personal = p
	s.mu.Unlock()
}

func (s *Service) personalFields() PersonalFields {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.personal
}

// config is the provider setting as it is now.
type config struct {
	Endpoint, Model, EmbedModel, PrivateHost string
	Budget                                   int64
	Redact                                   bool
}

func (s *Service) config(ctx context.Context) (config, error) {
	var c config
	var err error
	if c.Endpoint, err = s.settings.String(ctx, KeyEndpoint); err != nil {
		return c, err
	}
	if c.Model, err = s.settings.String(ctx, KeyModel); err != nil {
		return c, err
	}
	if c.EmbedModel, err = s.settings.String(ctx, KeyEmbed); err != nil {
		return c, err
	}
	if c.PrivateHost, err = s.settings.String(ctx, KeyPrivateHost); err != nil {
		return c, err
	}
	if c.Budget, err = s.settings.Int(ctx, KeyBudget); err != nil {
		return c, err
	}
	c.Redact, err = s.settings.Bool(ctx, KeyRedact)
	return c, err
}

// storedKey returns the API key, or "" when none is stored.
func (s *Service) storedKey(ctx context.Context) (string, error) {
	var sealed []byte
	err := s.pool.QueryRow(ctx, `SELECT api_key FROM deskdb.ai_secret`).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("ai: read the API key: %w", err)
	}
	if s.secrets == nil {
		return "", fmt.Errorf("ai: the API key is stored but the server has no secret key")
	}
	plain, err := s.secrets.Open(sealed, secretContext)
	if err != nil {
		return "", fmt.Errorf("ai: open the API key: %w", err)
	}
	return string(plain), nil
}

// provider builds the provider for the settings now, or returns
// ErrNotConfigured. It makes no request.
func (s *Service) provider(ctx context.Context, c config, feature Feature) (*openAI, error) {
	if c.Endpoint == "" {
		return nil, problem(ErrNotConfigured, "AI is not set up on this instance. An instance admin can set a provider in the AI section of the admin panel.")
	}
	if feature == FeatureEmbedding {
		if c.EmbedModel == "" {
			return nil, problem(ErrNotConfigured, "No embedding model is set. An instance admin can set one in the AI section of the admin panel.")
		}
	} else if c.Model == "" {
		return nil, problem(ErrNotConfigured, "No chat model is set. An instance admin can set one in the AI section of the admin panel.")
	}
	return s.build(ctx, c)
}

func (s *Service) build(ctx context.Context, c config) (*openAI, error) {
	u, err := ParseEndpoint(c.Endpoint)
	if err != nil {
		return nil, problem(ErrNotConfigured, "The AI endpoint in the settings is not a valid address.")
	}
	key, err := s.storedKey(ctx)
	if err != nil {
		return nil, err
	}
	client := s.pub
	if s.prv != nil && c.PrivateHost != "" && strings.EqualFold(u.Hostname(), c.PrivateHost) {
		client = s.prv
	}
	if client == nil {
		return nil, problem(ErrNotConfigured, "AI is not set up on this instance.")
	}
	return &openAI{
		base: u, key: key, model: c.Model, embedModel: c.EmbedModel, client: client,
		noSchema: &s.noSchema, wait: s.wait,
	}, nil
}

// Configured reports whether a provider is set, without any request.
func (s *Service) Configured(ctx context.Context) (bool, error) {
	c, err := s.config(ctx)
	return c.Endpoint != "", err
}

// For returns a client for one feature in one workspace, or an error that
// says what is missing: no provider, workspace not opted in, budget spent.
// The actor must be a member of the workspace; the client acts as that
// person. It makes no request.
func (s *Service) For(ctx context.Context, actor auth.Actor, workspaceID uuid.UUID, feature Feature) (*Client, error) {
	return s.forBase(ctx, actor, workspaceID, uuid.Nil, feature)
}

// ForBase is For for a feature that works on something inside one base: the
// person's role in that base is checked, and an API token limited to some
// bases passes when it reaches this one (For refuses such a token, because it
// asks about the workspace as a whole).
func (s *Service) ForBase(ctx context.Context, actor auth.Actor, workspaceID, baseID uuid.UUID, feature Feature) (*Client, error) {
	return s.forBase(ctx, actor, workspaceID, baseID, feature)
}

func (s *Service) forBase(ctx context.Context, actor auth.Actor, workspaceID, baseID uuid.UUID, feature Feature) (*Client, error) {
	if !feature.Valid() {
		return nil, fmt.Errorf("ai: unknown feature %q", feature)
	}
	var err error
	if baseID == uuid.Nil {
		_, err = s.authz.Require(ctx, actor.UserID, workspaceID, authz.ActionRead)
	} else {
		_, err = s.authz.RequireIn(ctx, actor.UserID, workspaceID, baseID, authz.ActionRead)
	}
	if err != nil {
		return nil, err
	}
	c, err := s.config(ctx)
	if err != nil {
		return nil, err
	}
	p, err := s.provider(ctx, c, feature)
	if err != nil {
		return nil, err
	}
	ws, err := s.workspace(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if !ws.Enabled {
		return nil, problem(ErrNotEnabled, "AI is turned off for this workspace. An owner can turn it on in the workspace settings.")
	}
	cl := &Client{
		svc: s, provider: p, actor: actor, workspaceID: workspaceID, workspaceName: ws.Name, feature: feature,
		redact: c.Redact, personalAllowed: ws.PersonalData, budget: effectiveBudget(c.Budget, ws.Budget),
		host: p.base.Host, model: p.model,
	}
	if feature == FeatureEmbedding {
		cl.model = p.embedModel
	}
	if err := cl.checkBudget(ctx); err != nil {
		return nil, err
	}
	return cl, nil
}

// effectiveBudget is the lower of the instance budget and the workspace's
// own, ignoring the one that is unset (0).
func effectiveBudget(instance, workspace int64) int64 {
	switch {
	case instance <= 0:
		return max(workspace, 0)
	case workspace <= 0:
		return instance
	}
	return min(instance, workspace)
}

type workspaceRow struct {
	Name         string
	Enabled      bool
	Budget       int64
	PersonalData bool
}

func (s *Service) workspace(ctx context.Context, id uuid.UUID) (workspaceRow, error) {
	var w workspaceRow
	var budget *int64
	err := s.pool.QueryRow(ctx, `
		SELECT name, ai_enabled, ai_monthly_token_budget, ai_personal_data FROM deskdb.workspaces WHERE id = $1`, id).
		Scan(&w.Name, &w.Enabled, &budget, &w.PersonalData)
	if errors.Is(err, pgx.ErrNoRows) {
		return w, kernel.NotFound("workspace")
	}
	if err != nil {
		return w, fmt.Errorf("ai: read workspace: %w", err)
	}
	if budget != nil {
		w.Budget = *budget
	}
	return w, nil
}

// monthStart is the first day of the month of t (UTC).
func monthStart(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// MonthTokens returns the tokens a workspace used this month.
func (s *Service) MonthTokens(ctx context.Context, workspaceID uuid.UUID) (int64, error) {
	var n int64
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(input_tokens + output_tokens), 0)::bigint FROM deskdb.ai_usage
		WHERE workspace_id = $1 AND day >= $2::date`, workspaceID, monthStart(s.now())).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("ai: read usage: %w", err)
	}
	return n, nil
}

// Client is a feature's handle on the provider in one workspace, for one
// person. It records usage, enforces the budget and applies redaction.
// Build it with Service.For; it is cheap and not meant to be kept.
type Client struct {
	svc             *Service
	provider        Provider
	actor           auth.Actor
	workspaceID     uuid.UUID
	workspaceName   string
	feature         Feature
	redact          bool
	personalAllowed bool
	budget          int64
	host, model     string
	declared        []string
	fields          []uuid.UUID
	// keep holds personal values that redaction leaves alone (see KeepValues).
	keep []string
}

// Sends declares what a call of this client sends, for Describe and the
// preview in the UI, such as "field names and types of table Tasks; no record
// values". Call it before the first use. It returns a copy.
func (c *Client) Sends(items ...string) *Client {
	d := *c
	d.declared = append(append([]string(nil), c.declared...), items...)
	return &d
}

// WithFields names the fields a call draws values from, so the layer can
// refuse personal ones without knowing the feature. When the workspace does
// not allow personal data to go to the AI provider (ai_personal_data is off),
// a personal field is refused whoever asks. When it is on, a personal field
// is allowed for a person who sees it in clear and refused for one who does
// not (hidden or reduced for them): the option never widens what a person
// may see.
func (c *Client) WithFields(ctx context.Context, fieldIDs ...uuid.UUID) (*Client, error) {
	if len(fieldIDs) > 0 {
		if !c.personalAllowed {
			personal, err := c.svc.personalFields().Personal(ctx, fieldIDs)
			if err != nil {
				return nil, err
			}
			if len(personal) > 0 {
				return nil, problem(ErrPersonalData, "This would send personal data to the AI provider, which this workspace does not allow. "+
					"Leave out the personal fields, or ask an owner to allow personal data for AI.")
			}
		} else {
			hidden, err := c.svc.personalFields().PersonalFieldsHiddenFrom(ctx, c.actor, fieldIDs)
			if err != nil {
				return nil, err
			}
			if len(hidden) > 0 {
				return nil, problem(ErrPersonalData, "This would send personal data that you may not see to the AI provider. Leave out those fields.")
			}
		}
	}
	d := *c
	d.fields = append(append([]uuid.UUID(nil), c.fields...), fieldIDs...)
	return &d, nil
}

// Describe lists what a call will send and where, for the preview the UI of
// every feature shows before the first use.
func (c *Client) Describe() []string {
	out := append([]string(nil), c.declared...)
	if len(out) == 0 {
		out = append(out, "what the feature declares: nothing was declared")
	}
	to := "sent to " + c.host
	if c.model != "" {
		to += " (model " + c.model + ")"
	}
	out = append(out, to)
	if c.redact {
		out = append(out, "e-mail addresses, phone numbers, IBAN-like strings and digit runs of nine or more are replaced by placeholders before sending")
		if c.personalAllowed {
			out = append(out, "values of personal fields are not replaced: this workspace allows personal data for the AI provider")
		}
	} else {
		out = append(out, "text is sent as it is: redaction is off")
	}
	if c.personalAllowed {
		out = append(out, "values of personal fields may be sent, only for a person who may see them")
	} else {
		out = append(out, "values of personal fields are never sent; their names and types are")
	}
	return out
}

// Model is the model the client calls.
func (c *Client) Model() string { return c.model }

// checkBudget returns the budget problem when the month's tokens reached the
// budget, and keeps the admin alert in step.
func (c *Client) checkBudget(ctx context.Context) error {
	if c.budget <= 0 {
		return nil
	}
	used, err := c.svc.MonthTokens(ctx, c.workspaceID)
	if err != nil {
		return err
	}
	if used < c.budget {
		c.svc.clearAlert(ctx, c.workspaceID)
		return nil
	}
	month := c.svc.now().UTC().Month().String()
	c.svc.raiseAlert(ctx, c.workspaceID, map[string]any{
		"workspace": c.workspaceName, "month": month, "budget": c.budget, "used": used,
		"month_de": germanMonths[c.svc.now().UTC().Month()-1],
	})
	return problem(ErrBudget, fmt.Sprintf("This workspace has used its AI budget for %s.", month))
}

var germanMonths = [12]string{"Januar", "Februar", "März", "April", "Mai", "Juni", "Juli", "August", "September", "Oktober", "November", "Dezember"}

// KeyAlertBudget is the instance alert for a workspace that spent its budget.
const KeyAlertBudget = "ai.budget"

func (s *Service) raiseAlert(ctx context.Context, workspaceID uuid.UUID, args map[string]any) {
	if s.alerts == nil {
		return
	}
	s.mu.Lock()
	s.raised[workspaceID.String()] = true
	s.mu.Unlock()
	_ = s.alerts.Raise(ctx, KeyAlertBudget, alerts.SeverityWarning, args)
}

// clearAlert ends the alert once no workspace this process raised it for is
// over budget any more.
func (s *Service) clearAlert(ctx context.Context, workspaceID uuid.UUID) {
	if s.alerts == nil {
		return
	}
	s.mu.Lock()
	was := s.raised[workspaceID.String()]
	delete(s.raised, workspaceID.String())
	none := len(s.raised) == 0
	s.mu.Unlock()
	if was && none {
		_ = s.alerts.Clear(ctx, KeyAlertBudget)
	}
}

func init() {
	alerts.Define(alerts.Def{
		Key: KeyAlertBudget, Path: "/admin/ai",
		EN: alerts.Text{
			Title: "A workspace has used its AI budget",
			Body:  "The workspace {workspace} has used its AI token budget for {month}. Its AI features answer with a problem until next month, or until the budget is raised ({used} of {budget} tokens).",
		},
		DE: alerts.Text{
			Title: "Ein Arbeitsbereich hat sein KI-Budget aufgebraucht",
			Body:  "Der Arbeitsbereich {workspace} hat sein KI-Token-Budget für {month} aufgebraucht. Seine KI-Funktionen melden bis zum nächsten Monat ein Problem, oder bis das Budget erhöht wird ({used} von {budget} Tokens).",
		},
	})
}

// Chat sends the conversation to the model as the requesting person. The
// budget is checked first; the usage is recorded afterwards, also for an
// answer that turned out unusable.
func (c *Client) Chat(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	if err := c.checkBudget(ctx); err != nil {
		return ChatResponse{}, err
	}
	var r *Redactor
	if c.redact {
		r = c.newRedactor()
		msgs := make([]Message, len(req.Messages))
		for i, m := range req.Messages {
			msgs[i] = Message{Role: m.Role, Content: r.Text(m.Content)}
		}
		req.Messages = msgs
	}
	resp, err := c.provider.Chat(ctx, req)
	if resp.Usage != (Usage{}) {
		if rerr := c.record(ctx, resp.Usage); rerr != nil && err == nil {
			err = rerr
		}
	}
	if err != nil {
		return ChatResponse{}, err
	}
	if r != nil {
		resp.Content = r.Restore(resp.Content)
	}
	return resp, nil
}

// Embed returns one vector per text. Texts are redacted like chat messages
// when redaction is on (the vector then describes the placeholder).
func (c *Client) Embed(ctx context.Context, req EmbedRequest) (EmbedResponse, error) {
	if err := c.checkBudget(ctx); err != nil {
		return EmbedResponse{}, err
	}
	if c.redact {
		r := c.newRedactor()
		texts := make([]string, len(req.Texts))
		for i, t := range req.Texts {
			texts[i] = r.Text(t)
		}
		req.Texts = texts
	}
	resp, err := c.provider.Embed(ctx, req)
	if resp.Usage != (Usage{}) {
		if rerr := c.record(ctx, resp.Usage); rerr != nil && err == nil {
			err = rerr
		}
	}
	return resp, err
}

// record adds one request to today's usage row.
func (c *Client) record(ctx context.Context, u Usage) error {
	_, err := c.svc.pool.Exec(ctx, `
		INSERT INTO deskdb.ai_usage (workspace_id, user_id, feature, day, requests, input_tokens, output_tokens)
		VALUES ($1, $2, $3, $4::date, 1, $5, $6)
		ON CONFLICT (workspace_id, user_id, feature, day) DO UPDATE SET
			requests = deskdb.ai_usage.requests + 1,
			input_tokens = deskdb.ai_usage.input_tokens + EXCLUDED.input_tokens,
			output_tokens = deskdb.ai_usage.output_tokens + EXCLUDED.output_tokens`,
		c.workspaceID, c.actor.UserID, string(c.feature), c.svc.now().UTC(), int64(u.InputTokens), int64(u.OutputTokens))
	if err != nil {
		return fmt.Errorf("ai: record usage: %w", err)
	}
	// Raise the alert now rather than at the next call, so the admin hears
	// when the budget is spent.
	if c.budget > 0 {
		_ = c.checkBudget(ctx)
	}
	return nil
}

// hostOf returns the host name of an endpoint, or "".
func hostOf(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// hostPortOf returns scheme, host and port (the default one when none is
// given) of an endpoint, lower case.
func hostPortOf(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[strings.ToLower(u.Scheme)]
	}
	// The scheme counts too: a key entered for https is not sent over http.
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Hostname()) + ":" + port
}
