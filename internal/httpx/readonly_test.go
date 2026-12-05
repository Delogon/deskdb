package httpx

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

type gate bool

func (g gate) ReadOnly() bool { return bool(g) }

func TestReadOnlyGuardRefusesChangesOfTheAPIOnly(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	for _, c := range []struct {
		ro           bool
		method, path string
		want         int
	}{
		{true, "GET", "/api/v1/tables/x", 204},
		{true, "HEAD", "/api/v1/tables/x", 204},
		{true, "OPTIONS", "/api/v1/tables/x", 204},
		{true, "POST", "/api/v1/tables/x/records", 503},
		{true, "PATCH", "/api/v1/tables/x/records", 503},
		{true, "DELETE", "/api/v1/views/x", 503},
		{true, "POST", "/api/v1/tables/x/records/query", 204},
		{true, "POST", "/api/v1/tables/x/records/queryx", 503},
		{true, "POST", "/api/v1/auth/sign-in", 204},
		{true, "POST", "/api/v1/auth/sign-in/second-factor", 204},
		{true, "POST", "/api/v1/auth/sign-out", 204},
		{true, "POST", "/api/v1/admin/ballast/release", 204},
		{true, "POST", "/api/v1/admin/ballast/release/more", 503},
		{true, "GET", "/api/v1/admin/ballast/release", 204},
		{true, "POST", "/csp-report", 204},
		{false, "POST", "/api/v1/tables/x/records", 204},
	} {
		h := ReadOnlyGuard(gate(c.ro))(ok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, nil))
		if rec.Code != c.want {
			t.Errorf("read-only %v: %s %s -> %d, want %d", c.ro, c.method, c.path, rec.Code, c.want)
		}
	}
	// A nil gate never refuses.
	rec := httptest.NewRecorder()
	ReadOnlyGuard(nil)(ok).ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/x", nil))
	if rec.Code != 204 {
		t.Fatalf("nil gate: %d", rec.Code)
	}
}
