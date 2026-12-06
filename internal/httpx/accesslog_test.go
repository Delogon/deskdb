package httpx

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The id of a pending OAuth request decides the request together with the
// browser's cookie; it stays out of the access log all the same.
func TestTheAccessLogLeavesOutOAuthRequestIDs(t *testing.T) {
	var buf bytes.Buffer
	h := Log(slog.New(slog.NewTextHandler(&buf, nil)))(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	for path, want := range map[string]string{
		"/api/v1/oauth/requests/DOm_-toYsecret":         "path=/api/v1/oauth/requests/{requestId} ",
		"/api/v1/oauth/requests/DOm_-toYsecret/approve": "path=/api/v1/oauth/requests/{requestId}/approve ",
		"/api/v1/oauth/requests/DOm_-toYsecret/deny":    "path=/api/v1/oauth/requests/{requestId}/deny ",
		"/api/v1/oauth/connections":                     "path=/api/v1/oauth/connections ",
	} {
		buf.Reset()
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil))
		line := buf.String()
		if strings.Contains(line, "DOm_-toYsecret") || !strings.Contains(line, want) {
			t.Errorf("%s logged as %s", path, line)
		}
	}
}
