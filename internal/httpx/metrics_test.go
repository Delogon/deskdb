package httpx

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/metrics"
)

func TestServerMetricsRouteLabelsAndExposure(t *testing.T) {
	cfg := kernel.Defaults()
	cfg.Env = kernel.EnvDevelopment
	cfg.PublicOrigin = "http://localhost:8080"
	cfg.Limits.RequestsPerMinute = 1000

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := metrics.New()
	srv := NewServer(&cfg, log, "test")
	srv.SetMetrics(m)

	type itemInput struct {
		ID string `path:"id"`
	}
	type itemOutput struct {
		Body struct {
			ID string `json:"id"`
		}
	}
	Register(srv, Operation(http.MethodGet, APIPrefix+"/items/{id}", "getItem", "Get an item"),
		func(_ context.Context, in *itemInput) (*itemOutput, error) {
			out := &itemOutput{}
			out.Body.ID = in.ID
			return out, nil
		})

	h := srv.Build()

	// Hit parameterized API route with two distinct IDs, plus health, unmatched API, and SPA paths.
	statuses := map[string]int{}
	for _, path := range []string{
		"/healthz",
		"/api/v1/items/11111111-1111-1111-1111-111111111111",
		"/api/v1/items/22222222-2222-2222-2222-222222222222",
		"/api/v1/does-not-exist-99999",
		"/assets/index-abc123.js",
		"/b/some-base-id/t/some-table-id",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		statuses[path] = rec.Code
	}

	// Scrape /metrics in development mode (open on main listener).
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()

	// Parameterized route must collapse to the template and never leak raw IDs.
	wantLines := []string{
		`deskdb_http_requests_total{method="GET",route="/api/v1/items/{id}",status_class="2xx"} 2`,
		`deskdb_http_requests_total{method="GET",route="/healthz",status_class="2xx"} 1`,
		`deskdb_http_requests_total{method="GET",route="/api/unmatched",status_class="4xx"} 1`,
		`deskdb_http_requests_total{method="GET",route="/assets/*",status_class="` + strconv.Itoa(statuses["/assets/index-abc123.js"]/100) + `xx"} 1`,
		`deskdb_http_requests_total{method="GET",route="/",status_class="` + strconv.Itoa(statuses["/b/some-base-id/t/some-table-id"]/100) + `xx"} 1`,
	}
	for _, want := range wantLines {
		if !strings.Contains(body, want) {
			t.Errorf("metrics output missing %q\nbody:\n%s", want, body)
		}
	}
	for _, forbidden := range []string{"11111111", "22222222", "does-not-exist-99999", "some-base-id", "index-abc123"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("high-cardinality segment %q leaked into metrics output", forbidden)
		}
	}
}

func TestMetricsProductionProtection(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	t.Run("not exposed on main listener in production by default", func(t *testing.T) {
		cfg := kernel.Defaults()
		cfg.Env = kernel.EnvProduction
		cfg.PublicOrigin = "https://db.example.org"
		cfg.Limits.RequestsPerMinute = 1000

		srv := NewServer(&cfg, log, "test")
		srv.SetMetrics(metrics.New())
		h := srv.Build()

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if strings.Contains(rec.Body.String(), "deskdb_http_requests_total") {
			t.Fatalf("metrics unexpectedly exposed publicly in production")
		}
	})

	t.Run("protected by bearer token on main listener in production", func(t *testing.T) {
		cfg := kernel.Defaults()
		cfg.Env = kernel.EnvProduction
		cfg.PublicOrigin = "https://db.example.org"
		cfg.MetricsToken = "scrape-secret"
		cfg.Limits.RequestsPerMinute = 1000

		srv := NewServer(&cfg, log, "test")
		srv.SetMetrics(metrics.New())
		h := srv.Build()

		unauth := httptest.NewRecorder()
		h.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if unauth.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated /metrics status = %d, want 401", unauth.Code)
		}

		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		req.Header.Set("Authorization", "Bearer scrape-secret")
		auth := httptest.NewRecorder()
		h.ServeHTTP(auth, req)
		if auth.Code != http.StatusOK || !strings.Contains(auth.Body.String(), "go_goroutines") {
			t.Fatalf("authenticated /metrics status = %d, body missing metrics", auth.Code)
		}
	})

	t.Run("not mounted on main listener when dedicated MetricsAddr is set", func(t *testing.T) {
		cfg := kernel.Defaults()
		cfg.Env = kernel.EnvDevelopment
		cfg.PublicOrigin = "http://localhost:8080"
		cfg.MetricsAddr = "127.0.0.1:9090"
		cfg.Limits.RequestsPerMinute = 1000

		srv := NewServer(&cfg, log, "test")
		srv.SetMetrics(metrics.New())
		h := srv.Build()

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if strings.Contains(rec.Body.String(), "go_goroutines") {
			t.Fatalf("metrics mounted on main listener despite DESKDB_METRICS_ADDR")
		}
	})
}
