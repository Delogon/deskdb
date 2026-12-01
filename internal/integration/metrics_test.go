package integration

import (
	"net/http"
	"strings"
	"testing"
)

func TestMetricsEndpointReportsHTTPDBRealtimeAndOutbox(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Metrics Base")
	tbl := getTable(admin, firstTable(admin, base.ID).ID)
	addRecords(admin, tbl, "Row 1")

	r := admin.send(http.MethodGet, "/metrics", nil)
	r.wantStatus(http.StatusOK)
	body := string(r.body)

	want := []string{
		`datenbank_http_requests_total{method="POST",route="/api/v1/setup",status="200"}`,
		`datenbank_http_requests_total{method="POST",route="/api/v1/workspaces/{workspaceId}/bases",status="201"}`,
		`datenbank_http_requests_total{method="POST",route="/api/v1/tables/{tableId}/records",status="201"}`,
		`datenbank_db_pool_max_conns`,
		`datenbank_db_pool_acquire_count_total`,
		`datenbank_realtime_connections`,
		`datenbank_realtime_subscriptions{resource="table"}`,
		`datenbank_outbox_pending_events`,
		`datenbank_outbox_delivery_lag_seconds`,
	}
	for _, needle := range want {
		if !strings.Contains(body, needle) {
			t.Errorf("/metrics missing %q", needle)
		}
	}
	// Ensure actual UUIDs never leak into route labels.
	if strings.Contains(body, base.ID.String()) || strings.Contains(body, tbl.ID.String()) {
		t.Errorf("/metrics leaked UUIDs into output")
	}
}
