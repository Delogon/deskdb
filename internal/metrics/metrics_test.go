package metrics

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMetricsExpositionAndAuth(t *testing.T) {
	m := New()
	m.IncInFlight()
	m.ObserveHTTP(http.MethodGet, "/api/v1/tables/{tableId}", http.StatusOK, 25*time.Millisecond)
	m.DecInFlight()

	m.ObserveOutboxDelivery("records", 12*time.Millisecond)
	m.SetOutboxLastLag(12 * time.Millisecond)

	m.RegisterRealtime(func() RealtimeStats {
		return RealtimeStats{
			ActiveConnections:  3,
			PendingConnections: 1,
			SubscriptionsByResource: map[string]int{
				"table": 5,
				"base":  2,
			},
		}
	})

	m.ObserveJob("mail.send", "done", time.Second) // before RegisterJobs: ignored
	m.RegisterJobs(func(context.Context) (map[string]int64, error) {
		return map[string]int64{"queued": 4, "failed": 2, "dead": 1}, nil
	})
	m.ObserveJob("mail.send", "done", 30*time.Millisecond)
	m.ObserveJob("mail.send", "failed", 30*time.Millisecond)

	// Open handler (no token).
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	m.Handler("").ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	body := rec.Body.String()
	wantSnippets := []string{
		`deskdb_http_requests_total{method="GET",route="/api/v1/tables/{tableId}",status="200"} 1`,
		`deskdb_http_request_duration_seconds_count{method="GET",route="/api/v1/tables/{tableId}",status="200"} 1`,
		`deskdb_http_requests_in_flight 0`,
		`deskdb_outbox_events_delivered_total{topic="records"} 1`,
		`deskdb_outbox_delivery_lag_seconds_count 1`,
		`deskdb_outbox_last_delivery_lag_seconds 0.012`,
		`deskdb_realtime_connections 3`,
		`deskdb_realtime_pending_connections 1`,
		`deskdb_realtime_subscriptions{resource="table"} 5`,
		`deskdb_realtime_subscriptions{resource="base"} 2`,
		`deskdb_realtime_subscriptions{resource="workspace"} 0`,
		`deskdb_jobs{state="queued"} 4`,
		`deskdb_jobs{state="running"} 0`,
		`deskdb_jobs{state="failed"} 2`,
		`deskdb_jobs{state="dead"} 1`,
		`deskdb_jobs_finished_total{kind="mail.send",outcome="done"} 1`,
		`deskdb_jobs_finished_total{kind="mail.send",outcome="failed"} 1`,
		`deskdb_jobs_duration_seconds_count{kind="mail.send"} 2`,
		`go_goroutines`,
	}
	for _, want := range wantSnippets {
		if !strings.Contains(body, want) {
			t.Errorf("metrics output missing %q\nbody:\n%s", want, body)
		}
	}

	// Non-GET/HEAD refused.
	postRec := httptest.NewRecorder()
	m.Handler("").ServeHTTP(postRec, httptest.NewRequest(http.MethodPost, "/metrics", nil))
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /metrics status = %d, want 405", postRec.Code)
	}

	// Token-protected handler.
	protected := m.Handler("super-secret-token")

	for _, tc := range []struct {
		name   string
		header string
		want   int
	}{
		{"missing", "", http.StatusUnauthorized},
		{"wrong scheme", "Basic super-secret-token", http.StatusUnauthorized},
		{"wrong token", "Bearer wrong", http.StatusUnauthorized},
		{"valid token", "Bearer super-secret-token", http.StatusOK},
		{"case-insensitive scheme", "bearer super-secret-token", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRecorder()
			q := httptest.NewRequest(http.MethodGet, "/metrics", nil)
			if tc.header != "" {
				q.Header.Set("Authorization", tc.header)
			}
			protected.ServeHTTP(r, q)
			if r.Code != tc.want {
				t.Fatalf("status = %d, want %d", r.Code, tc.want)
			}
		})
	}
}
