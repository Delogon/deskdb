// Package httpx assembles the HTTP server: the middleware every request
// passes, RFC 9457 error responses, and the OpenAPI-backed API.
package httpx

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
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
	metrics   *metrics.Metrics
	handler   http.Handler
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
	hcfg.OpenAPIPath = "/api/openapi"
	// The interactive reference arrives with milestone M3. Until then only the
	// document itself is served, and no per-schema pages.
	hcfg.DocsPath = ""
	hcfg.SchemasPath = ""
	// The one default creation hook adds a `$schema` pointer and a Link header
	// to schema pages, which are not served. Responses stay plain without it.
	hcfg.CreateHooks = nil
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
			Description: "Session cookie set at sign-in.",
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
	return s
}

// SetMetrics attaches Prometheus instrumentation to the server. Call it before Build.
func (s *Server) SetMetrics(m *metrics.Metrics) {
	s.metrics = m
}

// API returns the Huma API. Modules register their endpoints on it.
func (s *Server) API() huma.API { return s.api }

// Handle registers a handler outside the JSON API, for example the WebSocket
// endpoint. It must be called before Build.
func (s *Server) Handle(pattern string, h http.Handler) {
	s.root.Handle(pattern, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if info := Info(r); info != nil {
			info.SetRoute(pattern)
		}
		h.ServeHTTP(w, r)
	}))
}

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
	s.root.Handle("/api/", s.protectAPI(api))
	for _, operation := range s.streaming {
		s.root.Handle(operation.pattern, s.limitAPI(api, operation.maxBody))
	}
	if s.metrics != nil && s.cfg.MetricsOnMain() {
		s.root.Handle("/metrics", s.metrics.Handler(s.cfg.MetricsToken))
	}
	s.root.Handle("/", webui.Handler())

	var h http.Handler = s.root
	h = s.crossOrigin(h)
	h = ClientIP(s.cfg.TrustedProxies)(h)
	h = SecurityHeaders(s.cfg.SecureCookies)(h)
	h = Log(s.log)(h)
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

// ReadinessChecks is the list of checks behind /readyz. Services add theirs
// at start.
var ReadinessChecks checkList

type checkList struct {
	checks []func(context.Context) bool
}

// Add registers a readiness check.
func (c *checkList) Add(check func(context.Context) bool) {
	c.checks = append(c.checks, check)
}

// Run reports whether every check passes.
func (c *checkList) Run(ctx context.Context) bool {
	for _, check := range c.checks {
		checkCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		ok := check(checkCtx)
		cancel()
		if !ok {
			return false
		}
	}
	return true
}

func (s *Server) registerHealth() {
	s.root.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
	})
	s.root.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		if !ReadinessChecks.Run(r.Context()) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"status":"unavailable"}` + "\n"))
			return
		}
		_, _ = w.Write([]byte(`{"status":"ready"}` + "\n"))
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
	protection.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteProblem(w, r, http.StatusForbidden, "Forbidden", "Cross-origin request refused.")
	}))
	return protection.Handler(next)
}
