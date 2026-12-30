// Package httpx assembles the HTTP server: the middleware every request
// passes, RFC 9457 error responses, and the OpenAPI-backed API.
package httpx

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/metrics"
	"github.com/Delogon/deskdb/internal/ratelimit"
	"github.com/Delogon/deskdb/internal/webui"
)

// APIPrefix is where every JSON endpoint lives.
const APIPrefix = "/api/v1"

// maxAPIBody bounds requests that carry a body. File uploads get a dedicated,
// larger limit when they arrive.
const maxAPIBody = 2 << 20

// apiDescription introduces the API in the OpenAPI document. docs/API.md
// says the same at more length.
const apiDescription = `The DeskDB API is what the web app uses, and it is open to scripts and other programs.

**Authentication.** Create a personal access token in the web app under *API tokens*
(in the account menu of the header). Give it a name, an expiry and, for each workspace it may
reach, read or write access. The token is shown once. Send it as
` + "`Authorization: Bearer dsk_…`" + `. A token acts for you, never with more rights than
your current role in the workspace allows: lowering your role or removing you from the
workspace takes effect on your tokens at once. Read access allows only what changes
nothing. Managing tokens, signing out and creating workspaces need the web app. A token
may open a realtime connection that follows tables; see docs/API.md, "Realtime".

**Pagination.** Record queries (` + "`POST /api/v1/tables/{tableId}/records/query`" + `) and base
search return a page and a ` + "`nextCursor`" + `; pass it back as ` + "`cursor`" + ` with the same query
for the next page. A record page holds 1 to 500 records, 200 by default.

**Filters and sorts** are JSON trees in the body of a record query: a filter is a group
(` + "`and`/`or`" + `) of conditions on field ids, and sorts are a list of field ids and directions.

**Bulk changes.** One request creates or changes up to 500 records, or deletes up to 5,000.
Each is a single transaction: all of it happens, or none.

**Limits.** Requests are limited per client address, per user and per token. Every
signed-in answer carries ` + "`RateLimit-Policy`" + ` and ` + "`RateLimit`" + ` headers; a spent limit
answers 429 with ` + "`Retry-After`" + `.

**Errors** are RFC 9457 problem details (` + "`application/problem+json`" + `). A workspace you
cannot see, or an object in it, is 404; something your role or your token's scope does not
allow is 403.`

// Server owns the router and builds the final handler once all modules have
// registered their routes.
type Server struct {
	cfg       *kernel.Config
	log       *slog.Logger
	root      *http.ServeMux
	apiMux    *http.ServeMux
	api       huma.API
	limiter   *ratelimit.Limiter
	streaming []streamingOperation
	patterns  []string
	metrics   *metrics.Metrics
	handler   http.Handler
	readiness []ReadinessCheck
	draining  atomic.Bool
	schemes   SchemeStats // #88
	gate      WriteGate   // M5-S08: read-only mode
}

type streamingOperation struct {
	pattern string
	maxBody int64
}

// StreamOperation routes a registered API operation without a buffered response timeout.
func (s *Server) StreamOperation(op huma.Operation, maxBody int64) {
	s.streaming = append(s.streaming, streamingOperation{op.Method + " " + op.Path, maxBody})
}

// NewServer creates the router and API, and registers the health endpoints.
// version appears in the OpenAPI document.
func NewServer(cfg *kernel.Config, log *slog.Logger, version string) *Server {
	root := http.NewServeMux()
	apiMux := http.NewServeMux()

	hcfg := huma.DefaultConfig("DeskDB API", version)
	hcfg.Info.Description = apiDescription
	hcfg.OpenAPIPath = "/api/openapi"
	// The web app serves the interactive reference at /reference, under its
	// own Content-Security-Policy. The API serves only the document, and no
	// per-schema pages.
	hcfg.DocsPath = ""
	hcfg.SchemasPath = ""
	// The one default creation hook adds a `$schema` pointer and a Link header
	// to schema pages, which are not served. Responses stay plain without it.
	hcfg.CreateHooks = nil
	hcfg.Components.Schemas = huma.NewMapRegistry("#/components/schemas/", schemaName)
	hcfg.Servers = []*huma.Server{{URL: cfg.PublicOrigin}}
	// A number in a request body keeps every digit. It arrives as written
	// and is compared and stored as written; nothing in the server turns it
	// into a float, which would round whatever lies past about sixteen digits.
	jsonFormat := hcfg.Formats["application/json"]
	jsonFormat.Unmarshal = kernel.Unmarshal
	hcfg.Formats["application/json"] = jsonFormat
	hcfg.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		"session": {
			Type:        "apiKey",
			In:          "cookie",
			Name:        cfg.CookieName,
			Description: "Session cookie set at sign-in. The web app uses it.",
		},
		"token": {
			Type:   "http",
			Scheme: "bearer",
			Description: "A personal access token, created in the web app under Settings → API tokens " +
				"or with `POST /api/v1/tokens`: `Authorization: Bearer dsk_…`. A token acts for its " +
				"owner, only in the workspaces its scopes name, and never with more rights than the " +
				"owner's current role allows.",
		},
	}
	InstallErrorHooks(log)

	s := &Server{
		cfg:     cfg,
		log:     log,
		root:    root,
		apiMux:  apiMux,
		api:     humago.New(apiMux, hcfg),
		limiter: ratelimit.New(cfg.Limits.RequestsPerMinute, cfg.Limits.RequestsPerMinute/10+1),
	}
	s.api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
		if op := ctx.Operation(); op != nil && op.Path != "" {
			if info := InfoFromContext(ctx.Context()); info != nil {
				info.SetRoute(op.Path)
			}
		}
		next(ctx)
	})
	s.registerHealth()
	s.registerCSPReport()
	return s
}

// SetMetrics attaches Prometheus instrumentation to the server. Call it before Build.
func (s *Server) SetMetrics(m *metrics.Metrics) {
	s.metrics = m
}

// API returns the Huma API. Modules register their endpoints on it.
func (s *Server) API() huma.API { return s.api }

// Schemes reports how requests arrived: over HTTPS or plain HTTP, after proxy
// handling (#88).
func (s *Server) Schemes() *SchemeStats { return &s.schemes }

// Handle registers a handler outside the JSON API, for example the WebSocket
// endpoint. It must be called before Build.
func (s *Server) Handle(pattern string, h http.Handler) {
	s.patterns = append(s.patterns, pattern)
	s.root.Handle(pattern, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if info := Info(r); info != nil {
			info.SetRoute(pattern)
		}
		h.ServeHTTP(w, r)
	}))
}

// Patterns lists the routes mounted outside the JSON API's own operations
// (health, realtime, shared links, metrics, the web app and the like), after
// Build. A test compares them with the routes whose access it checks.
func (s *Server) Patterns() []string { return slices.Clone(s.patterns) }

// Build wraps the routes in the middleware chain. Call it once, after all
// routes are registered. The optional middleware wraps the JSON API only, for
// the session resolver.
func (s *Server) Build(apiMiddleware ...func(http.Handler) http.Handler) http.Handler {
	if s.handler != nil {
		panic("httpx: Build called twice")
	}

	var api http.Handler = s.apiMux
	for i := len(apiMiddleware) - 1; i >= 0; i-- {
		api = apiMiddleware[i](api)
	}

	// The WebSocket endpoint holds a connection open for minutes, so it is
	// registered directly on the root router and never sits behind the
	// request timeout. Everything else under /api/ goes through protectAPI.
	s.patterns = append(s.patterns, "/api/")
	s.root.Handle("/api/", s.protectAPI(LocalizeProblems(api))) // #90
	for _, operation := range s.streaming {
		s.root.Handle(operation.pattern, s.limitAPI(api, operation.maxBody))
	}
	if s.metrics != nil && s.cfg.MetricsOnMain() {
		s.patterns = append(s.patterns, "/metrics")
		s.root.Handle("/metrics", s.metrics.Handler(s.cfg.MetricsToken))
	}
	s.patterns = append(s.patterns, "/")
	s.root.Handle("/", webui.Handler())

	var h http.Handler = s.root
	if s.gate != nil {
		h = ReadOnlyGuard(s.gate)(h) // M5-S08
	}
	h = s.crossOrigin(h)
	h = ClientIP(s.cfg.TrustedProxies)(h)
	h = s.schemes.Observe(s.cfg.TrustedProxies)(h) // #88
	h = SecurityHeaders(s.cfg.SecureCookies)(h)
	h = Log(kernel.Module(s.log, "http"))(h)
	if s.metrics != nil {
		h = ObserveMetrics(s.metrics)(h)
	}
	h = RequestID(h)
	h = Recover(s.log)(h)
	s.handler = h
	return h
}

// protectAPI applies the general rate limit, the body limit, the request
// timeout and the no-store header to the JSON API.
func (s *Server) protectAPI(next http.Handler) http.Handler {
	timeout := http.TimeoutHandler(next, 30*time.Second,
		`{"title":"Request Timeout","status":503,"detail":"The request took too long."}`)
	return s.limitAPI(timeout, maxAPIBody)
}

func (s *Server) limitAPI(next http.Handler, maxBody int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")

		key := "unknown"
		if info := Info(r); info != nil {
			key = info.ClientIP
		}
		if ok, retryAfter := s.limiter.Allow(key); !ok {
			seconds := max(1, int(retryAfter.Round(time.Second)/time.Second))
			w.Header().Set("Retry-After", strconv.Itoa(seconds))
			WriteProblem(w, r, http.StatusTooManyRequests, "Too Many Requests",
				"Too many requests. Try again later.")
			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		next.ServeHTTP(w, r)
	})
}

// ReadinessCheck is one condition /readyz reports: a name for the answer and
// a function that returns nil when the condition holds. The error is logged,
// never sent to the client.
type ReadinessCheck struct {
	Name  string
	Check func(context.Context) error
}

// AddReadiness registers a check behind /readyz. Call it before Build.
func (s *Server) AddReadiness(name string, check func(context.Context) error) {
	s.readiness = append(s.readiness, ReadinessCheck{Name: name, Check: check})
}

// Drain makes /readyz answer 503 from now on, so a load balancer stops
// sending requests while the server finishes the ones it has (shutdown).
func (s *Server) Drain() { s.draining.Store(true) }

// readinessAnswer is the JSON body of /readyz.
type readinessAnswer struct {
	Status string `json:"status"`
	// Failed names the checks that did not pass.
	Failed []string `json:"failed,omitempty"`
	// Checks says ok or failed for every check.
	Checks map[string]string `json:"checks"`
}

// runReadiness runs every check, each with its own two second limit, so the
// answer names all that fail and not only the first.
func (s *Server) runReadiness(ctx context.Context) readinessAnswer {
	answer := readinessAnswer{Status: "ready", Checks: map[string]string{}}
	if s.draining.Load() {
		answer.Status = "unavailable"
		answer.Failed = append(answer.Failed, "shutdown")
		answer.Checks["shutdown"] = "failed"
	}
	for _, c := range s.readiness {
		checkCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := c.Check(checkCtx)
		cancel()
		if err != nil {
			s.log.Warn("readiness check failed", "check", c.Name, "err", err)
			answer.Status = "unavailable"
			answer.Failed = append(answer.Failed, c.Name)
			answer.Checks[c.Name] = "failed"
			continue
		}
		answer.Checks[c.Name] = "ok"
	}
	return answer
}

func (s *Server) registerHealth() {
	// Liveness is deliberately cheap and independent of every dependency: a
	// process that answers is alive, even when the database is not there.
	s.patterns = append(s.patterns, "GET /healthz", "GET /readyz")
	s.root.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
	})
	s.root.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		answer := s.runReadiness(r.Context())
		if answer.Status != "ready" {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_ = json.NewEncoder(w).Encode(answer)
	})
}

// crossOrigin refuses state-changing requests that a browser sent from another
// origin, using the protection built into net/http.
func (s *Server) crossOrigin(next http.Handler) http.Handler {
	protection := http.NewCrossOriginProtection()
	for _, origin := range s.cfg.AllowedOrigins {
		if err := protection.AddTrustedOrigin(origin); err != nil {
			s.log.Error("invalid allowed origin", "origin", origin, "err", err)
		}
	}
	// A webhook trigger's URL is its own credential and uses no cookie, so
	// another site may post to it, as a form service in a browser would.
	protection.AddInsecureBypassPattern("POST " + APIPrefix + "/hooks/{token}")
	protection.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteProblem(w, r, http.StatusForbidden, "Forbidden", "Cross-origin request refused.")
	}))
	return protection.Handler(next)
}
