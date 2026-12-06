// Package webui serves the built single-page app from files embedded in the
// binary, so one executable is the whole server.
package webui

import (
	"bytes"
	"compress/gzip"
	"embed"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/csp"
)

//go:embed all:dist
var files embed.FS

// llmsTxt is the map of the documentation for language models (M6-A11),
// served at /llms.txt whether or not a web build is embedded.
//
//go:embed llms.txt
var llmsTxt []byte

// contentSecurityPolicy locks the page down to its own origin. Nothing is
// loaded from a CDN, and no inline script runs.
const contentSecurityPolicy = "default-src 'self'; " +
	"script-src 'self'; " +
	"style-src 'self'; " +
	"img-src 'self' data: blob:; " +
	"font-src 'self'; " +
	"connect-src 'self'; " +
	"object-src 'none'; " +
	"base-uri 'none'; " +
	"form-action 'self'; " +
	"frame-ancestors 'none'; " +
	"worker-src 'self' blob:; " +
	"report-uri " + csp.ReportPath

// referencePolicy is contentSecurityPolicy for the API reference. Scalar
// writes style attributes and <style> elements into its markup as it renders
// (checked in Chromium with Scalar 1.86), so only this page allows inline
// styles. Scripts and
// connections stay limited to this origin, so the page cannot reach anyone
// else, and it shows nothing but the server's own OpenAPI document.
const referencePolicy = "default-src 'self'; " +
	"script-src 'self'; " +
	"style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob:; " +
	"font-src 'self' data:; " +
	"connect-src 'self'; " +
	"object-src 'none'; " +
	"base-uri 'none'; " +
	"form-action 'self'; " +
	"frame-ancestors 'none'; " +
	"worker-src 'self' blob:; " +
	"report-uri " + csp.ReportPath

// pages are the HTML pages besides the app, by the path they are served at.
// Each is a separate entry of the web build, so the app never loads it.
var pages = map[string]string{
	// The interactive API reference (Scalar).
	"reference": "reference.html",
}

// available reports whether a web build is embedded in this binary.
var available = hasIndex()

func hasIndex() bool { return hasIndexFS(files) }

// hasIndexFS reports whether fsys holds the app's index page, plain or as
// the index.html.gz that the release build embeds.
func hasIndexFS(fsys fs.FS) bool { return fileExistsFS(fsys, "index.html") }

// Available reports whether a web build is embedded in this binary.
func Available() bool { return available }

// Handler serves the web app. Requests that match no file fall back to
// index.html, so the app's own routes survive a reload.
func Handler() http.Handler {
	if !available {
		return withLLMs(http.HandlerFunc(notBuilt))
	}
	return withLLMs(http.HandlerFunc(serve))
}

// withLLMs answers GET and HEAD /llms.txt and passes everything else on.
func withLLMs(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/llms.txt" {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, "llms.txt", time.Time{}, bytes.NewReader(llmsTxt))
	})
}

func serve(w http.ResponseWriter, r *http.Request) {
	serveFS(w, r, files)
}

func serveFS(w http.ResponseWriter, r *http.Request, fsys fs.FS) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if name == "" || name == "." {
		name = "index.html"
	}
	if !fs.ValidPath(name) || strings.HasPrefix(path.Base(name), ".") {
		http.NotFound(w, r)
		return
	}

	if page, ok := pages[name]; ok && fileExistsFS(fsys, page) {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Security-Policy", referencePolicy)
		serveFile(w, r, fsys, page)
		return
	}

	if fileExistsFS(fsys, name) {
		if strings.HasPrefix(name, "assets/") {
			// Built assets have a hash in their name and never change.
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		if path.Ext(name) == ".html" {
			policy := contentSecurityPolicy
			if name == pages["reference"] {
				policy = referencePolicy
			}
			w.Header().Set("Content-Security-Policy", policy)
		}
		serveFile(w, r, fsys, name)
		return
	}

	// A missing file with an extension is a missing asset, not a page.
	if path.Ext(name) != "" {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
	serveFile(w, r, fsys, "index.html")
}

func fileExistsFS(fsys fs.FS, name string) bool {
	// Stat reports a regular file only, so a directory never counts. The build
	// embeds each file as name.gz; plain files are served as they are.
	for _, n := range []string{name + ".gz", name} {
		if info, err := fs.Stat(fsys, "dist/"+n); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// serveFile writes dist/name. When the build embedded it as name.gz, clients
// that accept gzip get the compressed bytes with Content-Encoding: gzip and
// everyone else gets them decompressed. Headers set by the caller stay.
func serveFile(w http.ResponseWriter, r *http.Request, fsys fs.FS, name string) {
	gz, err := fs.ReadFile(fsys, "dist/"+name+".gz")
	if err != nil {
		http.ServeFileFS(w, r, fsys, "dist/"+name)
		return
	}
	// Match http.ServeFileFS, which sends /x/index.html to /x/.
	if path.Base(r.URL.Path) == "index.html" {
		http.Redirect(w, r, "./", http.StatusMovedPermanently)
		return
	}
	ctype := mime.TypeByExtension(path.Ext(name))
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Add("Vary", "Accept-Encoding")
	var body io.ReadSeeker
	if acceptsGzip(r) {
		w.Header().Set("Content-Encoding", "gzip")
		body = bytes.NewReader(gz)
	} else {
		zr, err := gzip.NewReader(bytes.NewReader(gz))
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		plain, err := io.ReadAll(zr)
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		body = bytes.NewReader(plain)
	}
	http.ServeContent(w, r, name, time.Time{}, body)
}

// acceptsGzip reports whether the request allows a gzip-encoded response.
func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		coding, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.EqualFold(strings.TrimSpace(coding), "gzip") {
			q := strings.ReplaceAll(strings.ToLower(params), " ", "")
			return q != "q=0" && q != "q=0.0" && q != "q=0.00" && q != "q=0.000"
		}
	}
	return false
}

// notBuiltCSS is the error page's one stylesheet, allowed by hash.
const notBuiltCSS = `
  body { font-family: system-ui, sans-serif; max-width: 40rem; margin: 15vh auto; padding: 0 1.5rem; line-height: 1.5; color: #1c1c1e; }
  code { background: #f0f0f2; padding: 0.1em 0.35em; border-radius: 4px; }
`

var notBuiltPolicy = "default-src 'none'; style-src " + csp.StyleHash(notBuiltCSS) + "; frame-ancestors 'none'"

func notBuilt(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", notBuiltPolicy)
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
<title>DeskDB: web app not built</title>
<style>` + notBuiltCSS + `</style>
</head>
<body>
<h1>The web app is not part of this build</h1>
<p>The API is running. To get the web app as well, build the binary with <code>make build</code>.</p>
<p>In development, start the Vite dev server with <code>make dev</code> and open the address in <code>DESKDB_PUBLIC_ORIGIN</code>.</p>
<p lang="de">Die Weboberfläche ist nicht in diesem Build enthalten. Zum Erstellen <code>make build</code> ausführen. In der Entwicklung liefert <code>make dev</code> den Entwicklungsserver unter <code>DESKDB_PUBLIC_ORIGIN</code>.</p>
</body>
</html>
`))
}
