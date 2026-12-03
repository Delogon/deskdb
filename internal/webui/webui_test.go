package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestServeFSSetsCSPOnIndexAndFallback(t *testing.T) {
	fsys := fstest.MapFS{
		"dist/index.html":     {Data: []byte("<!doctype html><div id=root></div>")},
		"dist/assets/app.js":  {Data: []byte("console.log('ok')")},
		"dist/.keep":          {Data: []byte("")},
	}

	for _, path := range []string{"/", "/workspaces/123"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		serveFS(rec, req, fsys)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d, want 200", path, rec.Code)
		}
		if got := rec.Header().Get("Content-Security-Policy"); got != contentSecurityPolicy {
			t.Errorf("%s: CSP = %q, want %q", path, got, contentSecurityPolicy)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
			t.Errorf("%s: Cache-Control = %q, want no-cache", path, got)
		}
	}

	// Direct /index.html requests redirect to / (standard http.ServeFileFS behaviour).
	redir := httptest.NewRecorder()
	serveFS(redir, httptest.NewRequest(http.MethodGet, "/index.html", nil), fsys)
	if redir.Code != http.StatusMovedPermanently {
		t.Errorf("/index.html: status %d, want 301", redir.Code)
	}

	// Hashed assets get immutable caching and no HTML CSP header.
	rec := httptest.NewRecorder()
	serveFS(rec, httptest.NewRequest(http.MethodGet, "/assets/app.js", nil), fsys)
	if rec.Code != http.StatusOK {
		t.Fatalf("/assets/app.js: status %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Errorf("/assets/app.js: Cache-Control = %q", got)
	}

	// Missing files with extensions and dotfiles return 404.
	for _, path := range []string{"/assets/missing.js", "/.keep"} {
		rec := httptest.NewRecorder()
		serveFS(rec, httptest.NewRequest(http.MethodGet, path, nil), fsys)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", path, rec.Code)
		}
	}
}

func TestServeFSServesTheReferenceWithItsOwnPolicy(t *testing.T) {
	fsys := fstest.MapFS{
		"dist/index.html":     {Data: []byte("<!doctype html><div id=root></div>")},
		"dist/reference.html": {Data: []byte("<!doctype html><div id=reference></div>")},
	}
	for _, path := range []string{"/reference", "/reference.html"} {
		rec := httptest.NewRecorder()
		serveFS(rec, httptest.NewRequest(http.MethodGet, path, nil), fsys)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "id=reference") {
			t.Fatalf("%s: status %d, body %q", path, rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Content-Security-Policy"); got != referencePolicy {
			t.Errorf("%s: CSP = %q, want the reference policy", path, got)
		}
	}
	// Only the reference relaxes inline styles; scripts stay on this origin.
	if !strings.Contains(referencePolicy, "script-src 'self';") || strings.Contains(contentSecurityPolicy, "unsafe-inline") {
		t.Error("the policies allow more than they should")
	}
	// The app's own routes keep the strict policy.
	rec := httptest.NewRecorder()
	serveFS(rec, httptest.NewRequest(http.MethodGet, "/bases/1", nil), fsys)
	if got := rec.Header().Get("Content-Security-Policy"); got != contentSecurityPolicy {
		t.Errorf("/bases/1: CSP = %q", got)
	}
}
