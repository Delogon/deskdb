package webui

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestServeFSSetsCSPOnIndexAndFallback(t *testing.T) {
	fsys := fstest.MapFS{
		"dist/index.html":    {Data: []byte("<!doctype html><div id=root></div>")},
		"dist/assets/app.js": {Data: []byte("console.log('ok')")},
		"dist/.keep":         {Data: []byte("")},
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

func gz(t *testing.T, s string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	_, _ = w.Write([]byte(s))
	_ = w.Close()
	return b.Bytes()
}

func TestServeFSServesGzipEmbeddedAssets(t *testing.T) {
	fsys := fstest.MapFS{
		"dist/index.html.gz":      {Data: gz(t, "<!doctype html><div id=root></div>")},
		"dist/assets/app-1.js.gz": {Data: gz(t, "console.log('ok')")},
	}
	get := func(path, enc string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if enc != "" {
			req.Header.Set("Accept-Encoding", enc)
		}
		serveFS(rec, req, fsys)
		return rec
	}

	rec := get("/assets/app-1.js", "gzip, br")
	if rec.Code != 200 || rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("gzip client: status %d, encoding %q", rec.Code, rec.Header().Get("Content-Encoding"))
	}
	zr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(zr); string(b) != "console.log('ok')" {
		t.Errorf("body = %q", b)
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Errorf("Cache-Control = %q", got)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Errorf("Content-Type = %q", ct)
	}

	for _, enc := range []string{"", "gzip;q=0", "identity"} {
		rec = get("/assets/app-1.js", enc)
		if rec.Header().Get("Content-Encoding") != "" || rec.Body.String() != "console.log('ok')" {
			t.Errorf("Accept-Encoding %q: encoding %q body %q", enc, rec.Header().Get("Content-Encoding"), rec.Body.String())
		}
	}

	// The app shell keeps its policy and cache header, also through the fallback.
	for _, p := range []string{"/", "/bases/1"} {
		rec = get(p, "gzip")
		if rec.Code != 200 || rec.Header().Get("Content-Security-Policy") != contentSecurityPolicy || rec.Header().Get("Cache-Control") != "no-cache" {
			t.Errorf("%s: status %d, headers %v", p, rec.Code, rec.Header())
		}
	}
	if rec = get("/assets/missing.js", "gzip"); rec.Code != 404 {
		t.Errorf("missing asset: status %d", rec.Code)
	}
}

// The release build embeds only index.html.gz. The app must still count as
// built, or every page answers 503.
func TestACompressedIndexCountsAsBuilt(t *testing.T) {
	if !hasIndexFS(fstest.MapFS{"dist/index.html.gz": {Data: []byte{0x1f, 0x8b}}}) {
		t.Fatal("index.html.gz alone is not seen as a web build")
	}
	if !hasIndexFS(fstest.MapFS{"dist/index.html": {Data: []byte("<!doctype html>")}}) {
		t.Fatal("a plain index.html is not seen as a web build")
	}
	if hasIndexFS(fstest.MapFS{"dist/.keep": {}}) {
		t.Fatal("an empty dist is seen as a web build")
	}
}
