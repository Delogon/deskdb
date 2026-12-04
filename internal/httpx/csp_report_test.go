package httpx

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/kernel"
)

func postReport(h http.Handler, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/csp-report", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/csp-report")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestCSPReportLogsAtWarnLevel(t *testing.T) {
	var logs bytes.Buffer
	h := cspReportHandler(slog.New(slog.NewTextHandler(&logs, nil)))

	legacy := `{"csp-report":{"document-uri":"https://db.example/bases/1","violated-directive":"style-src-attr","blocked-uri":"inline","disposition":"enforce","original-policy":"ignored"}}`
	if rec := postReport(h, legacy); rec.Code != http.StatusNoContent {
		t.Fatalf("legacy report: status %d", rec.Code)
	}
	modern := `[{"type":"csp-violation","body":{"documentURL":"https://db.example/x","effectiveDirective":"script-src-elem","blockedURL":"inline"}}]`
	if rec := postReport(h, modern); rec.Code != http.StatusNoContent {
		t.Fatalf("reporting API report: status %d", rec.Code)
	}
	out := logs.String()
	for _, want := range []string{"level=WARN", "content security policy violation", "violated-directive=style-src-attr", "document-uri=https://db.example/bases/1", "effective-directive=script-src-elem"} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "ignored") {
		t.Error("the log carries a field it should not")
	}
}

func TestCSPReportRefusesBadInput(t *testing.T) {
	h := cspReportHandler(slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	if rec := postReport(h, "not json"); rec.Code != http.StatusBadRequest {
		t.Errorf("not json: status %d", rec.Code)
	}
	if rec := postReport(h, `{"other":1}`); rec.Code != http.StatusBadRequest {
		t.Errorf("no report: status %d", rec.Code)
	}
	if rec := postReport(h, `{"csp-report":{"x":"`+strings.Repeat("a", 9<<10)+`"}}`); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("large body: status %d", rec.Code)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/csp-report", nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodPost {
		t.Errorf("GET: status %d", rec.Code)
	}
}

func TestCSPReportIsRateLimited(t *testing.T) {
	var logs bytes.Buffer
	h := cspReportHandler(slog.New(slog.NewTextHandler(&logs, nil)))
	body := `{"csp-report":{"violated-directive":"style-src"}}`
	accepted, limited := 0, 0
	for range 100 {
		switch rec := postReport(h, body); rec.Code {
		case http.StatusNoContent:
			accepted++
		case http.StatusTooManyRequests:
			limited++
			if rec.Header().Get("Retry-After") == "" {
				t.Error("429 without Retry-After")
			}
		default:
			t.Fatalf("status %d", rec.Code)
		}
	}
	if accepted != cspReportBurst || limited != 100-cspReportBurst {
		t.Errorf("accepted %d, limited %d", accepted, limited)
	}
	if got := strings.Count(logs.String(), "level=WARN"); got != cspReportBurst {
		t.Errorf("%d warn lines, want %d", got, cspReportBurst)
	}
}

func TestCSPReportIsServedByTheServer(t *testing.T) {
	cfg := kernel.Defaults()
	cfg.Env = kernel.EnvDevelopment
	cfg.PublicOrigin = "http://localhost:8080"
	srv := NewServer(&cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), "test").Build()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/csp-report", strings.NewReader(`{"csp-report":{"violated-directive":"style-src"}}`))
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
}
