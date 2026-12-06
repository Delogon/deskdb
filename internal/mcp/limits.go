package mcp

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/ratelimit"
)

// MaxConcurrentCalls is how many calls of one token may run at once. Agents
// that fan out many parallel calls would otherwise take every database
// connection of a small server.
const MaxConcurrentCalls = 2

// ToolTimeout is how long a tool call may run. It is shorter than the 30
// seconds of the API: the deadline is on the context, and the database driver
// cancels the running statement when it passes.
const ToolTimeout = 15 * time.Second

// KeyAlertTokenRefused is the alert for a token that is refused again and
// again.
const KeyAlertTokenRefused = "mcp.token_refused"

func init() {
	alerts.Define(alerts.Def{
		Key: KeyAlertTokenRefused, Path: "/admin/agents",
		EN: alerts.Text{
			Title: "An API token is refused again and again at /mcp",
			Body:  "The API token {token} was refused {count} times within an hour (over its request limit, or calling tools it may not use). That is a sign of a confused or hostile agent. Check the audit log for this token and revoke it if it is not wanted.",
		},
		DE: alerts.Text{
			Title: "Ein API-Token wird bei /mcp immer wieder abgewiesen",
			Body:  "Der API-Token {token} wurde innerhalb einer Stunde {count} Mal abgewiesen (Anfragelimit überschritten oder Werkzeuge ohne Berechtigung). Das deutet auf einen verwirrten oder feindlichen Agenten hin. Prüfen Sie das Audit-Protokoll für diesen Token und widerrufen Sie ihn, wenn er nicht gewollt ist.",
		},
	})
}

// IntSettings reads integer instance settings; *settings.Store is the real one.
type IntSettings interface {
	Int(ctx context.Context, key string) (int64, error)
}

// LimitsOptions builds Limits.
type LimitsOptions struct {
	Settings IntSettings
	// Alerts receives the alert for a token that is refused too often. May be nil.
	Alerts alerts.Raiser
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// Limits keeps one agent from starving a small server: a request limit per
// token, at most MaxConcurrentCalls running calls per token and a deadline
// for a call. It also counts what each token does, for the token list. All
// state is in memory and starts empty after a restart.
type Limits struct {
	opts    LimitsOptions
	now     func() time.Time
	timeout time.Duration // tests shorten ToolTimeout

	mu      sync.Mutex
	limiter *ratelimit.Limiter
	perMin  int
	running map[uuid.UUID]int
	refused map[uuid.UUID]*refusals
	usage   map[uuid.UUID]*tokenUsage
	swept   time.Time
	// alertOpen says that the alert was raised and not yet cleared; threshold
	// is the refusal limit it was raised under.
	alertOpen bool
	threshold int
}

// NewLimits creates the limits.
func NewLimits(opts LimitsOptions) *Limits {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Limits{
		opts: opts, now: now,
		running: map[uuid.UUID]int{}, refused: map[uuid.UUID]*refusals{}, usage: map[uuid.UUID]*tokenUsage{},
	}
}

// refusals counts the refused calls of one token in the clock hour.
type refusals struct {
	hour int64
	n    int
}

func (l *Limits) int(ctx context.Context, key string, fallback int) int {
	if l.opts.Settings == nil {
		return fallback
	}
	v, err := l.opts.Settings.Int(ctx, key)
	if err != nil || v < 1 {
		return fallback
	}
	return int(v)
}

// MaxResponseBytes is the response cap in force (setting mcp.max_response_bytes).
func (l *Limits) MaxResponseBytes(ctx context.Context) int {
	return l.int(ctx, KeyMaxResponseBytes, DefaultMaxResponseBytes)
}

// Middleware is the middleware to register with Server.UseOuter: it is
// outermost, so that every call of a token counts, also one to a tool the
// token may not use.
func (l *Limits) Middleware(next Handler) Handler {
	return func(ctx context.Context, c *Call) (Result, error) {
		actor, ok := auth.ActorFrom(ctx)
		if !ok || actor.TokenID == uuid.Nil {
			// Over MCP a call always has a token; refuse what has none.
			return Result{}, errToolUnavailable
		}
		id := actor.TokenID
		if wait, ok := l.take(ctx, id); !ok {
			l.refuse(ctx, id)
			secs := int(wait.Round(time.Second) / time.Second)
			if secs < 1 {
				secs = 1
			}
			return Result{}, UserErrorf("This token has made too many calls (the limit is %d per minute). Wait %d seconds, then try again, and make fewer calls: ask for more records per call instead of calling again and again.",
				l.perMin, secs)
		}
		if !l.acquire(id) {
			// Not counted towards the alert: clients that run calls side by
			// side meet this in ordinary use.
			return Result{}, UserErrorf("Two calls of this token are already running, which is the most at once. Wait until one has finished (a few seconds), then try again, and send one call at a time.")
		}
		defer l.release(id)

		res, err := l.run(ctx, id, c, next)
		if errors.Is(err, errToolUnavailable) {
			l.refuse(ctx, id)
		}
		return res, err
	}
}

func (l *Limits) run(ctx context.Context, id uuid.UUID, c *Call, next Handler) (Result, error) {
	l.record(id, c.Tool.Name)
	timeout := ToolTimeout
	if l.timeout > 0 {
		timeout = l.timeout
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, err := next(cctx, c)
	if err != nil && ctx.Err() == nil && errors.Is(cctx.Err(), context.DeadlineExceeded) {
		return Result{}, UserErrorf("The call took longer than %d seconds and was stopped. Ask for less: add a filter, name fewer fields or use a smaller limit.",
			int(timeout/time.Second))
	}
	return res, err
}

// take spends one call of the token's budget.
func (l *Limits) take(ctx context.Context, id uuid.UUID) (time.Duration, bool) {
	perMin := l.int(ctx, KeyRequestsPerMinute, 60)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.limiter == nil || l.perMin != perMin {
		// A changed setting starts everyone with a full burst.
		l.limiter = ratelimit.New(perMin, perMin/2+1)
		l.perMin = perMin
	}
	st := l.limiter.Take(id.String())
	return st.RetryAfter, st.OK
}

func (l *Limits) acquire(id uuid.UUID) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.running[id] >= MaxConcurrentCalls {
		return false
	}
	l.running[id]++
	return true
}

func (l *Limits) release(id uuid.UUID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.running[id] <= 1 {
		delete(l.running, id)
		return
	}
	l.running[id]--
}

// refuse counts a refused call and raises the alert once the token has been
// refused more often than the setting allows in the clock hour.
func (l *Limits) refuse(ctx context.Context, id uuid.UUID) {
	limit := l.int(ctx, KeyAlertRefusalsPerHr, DefaultAlertRefusalsPerHour)
	hour := l.now().Unix() / 3600
	l.mu.Lock()
	r := l.refused[id]
	if r == nil || r.hour != hour {
		if len(l.refused) > 1000 {
			for k, v := range l.refused {
				if v.hour != hour {
					delete(l.refused, k)
				}
			}
		}
		r = &refusals{hour: hour}
		l.refused[id] = r
	}
	r.n++
	n := r.n
	l.mu.Unlock()

	// Raise is idempotent; calling it on the first excess and then now and
	// then keeps the count in the alert current without a write per call.
	over := n - limit
	if l.opts.Alerts == nil || over < 1 {
		return
	}
	l.mu.Lock()
	l.alertOpen, l.threshold = true, limit
	l.mu.Unlock()
	if over != 1 && over%25 != 0 {
		return
	}
	go func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = l.opts.Alerts.Raise(rctx, KeyAlertTokenRefused, alerts.SeverityWarning,
			map[string]any{"token": id.String(), "count": n})
	}()
}

// Refused returns how many calls of the token were refused in the current
// clock hour; for tests.
func (l *Limits) Refused(id uuid.UUID) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r := l.refused[id]; r != nil && r.hour == l.now().Unix()/3600 {
		return r.n
	}
	return 0
}

// ------------------------------------------------------------- activity

// tokenUsage counts the calls of one token per clock hour for 24 hours.
type tokenUsage struct {
	hours [24]struct {
		hour int64
		n    int
	}
	last string
}

func (l *Limits) record(id uuid.UUID, tool string) {
	hour := l.now().Unix() / 3600
	l.mu.Lock()
	defer l.mu.Unlock()
	u := l.usage[id]
	if u == nil {
		l.sweepLocked(hour)
		u = &tokenUsage{}
		l.usage[id] = u
	}
	b := &u.hours[hour%24]
	if b.hour != hour {
		b.hour, b.n = hour, 0
	}
	b.n++
	u.last = tool
	l.clearAlertLocked(hour)
}

// clearAlertLocked clears the alert once no token is over the refusal limit
// in the current hour any more. It is checked when a call goes through.
func (l *Limits) clearAlertLocked(hour int64) {
	if !l.alertOpen || l.opts.Alerts == nil {
		return
	}
	for _, r := range l.refused {
		if r.hour == hour && r.n > l.threshold {
			return
		}
	}
	l.alertOpen = false
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = l.opts.Alerts.Clear(ctx, KeyAlertTokenRefused)
	}()
}

// sweepLocked forgets tokens that did nothing for a day, at most once an hour.
func (l *Limits) sweepLocked(hour int64) {
	if l.swept.Unix()/3600 == hour {
		return
	}
	l.swept = l.now()
	for id, u := range l.usage {
		idle := true
		for _, b := range u.hours {
			if b.n > 0 && b.hour > hour-24 {
				idle = false
			}
		}
		if idle {
			delete(l.usage, id)
		}
	}
}

// Usage says how many tools/call requests a token made in the last 24 hours
// and which tool it called last. The numbers are kept in memory and start at
// zero after a restart; the audit log keeps what changed data.
func (l *Limits) Usage(id uuid.UUID) (calls int, lastTool string) {
	hour := l.now().Unix() / 3600
	l.mu.Lock()
	defer l.mu.Unlock()
	u := l.usage[id]
	if u == nil {
		return 0, ""
	}
	for _, b := range u.hours {
		if b.hour > hour-24 {
			calls += b.n
		}
	}
	return calls, u.last
}
