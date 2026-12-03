// Package webui serves the built single-page app from files embedded in the
// binary, so one executable is the whole server.
package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var files embed.FS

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
	"worker-src 'self' blob:"

// referencePolicy is contentSecurityPolicy for the API reference. Scalar sets
// inline styles as it renders, so only this page allows them. Scripts and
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
	"worker-src 'self' blob:"

// pages are the HTML pages besides the app, by the path they are served at.
// Each is a separate entry of the web build, so the app never loads it.
var pages = map[string]string{
	// The interactive API reference (Scalar).
	"reference": "reference.html",
}

// available reports whether a web build is embedded in this binary.
var available = hasIndex()

func hasIndex() bool {
	f, err := files.Open("dist/index.html")
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

// Available reports whether a web build is embedded in this binary.
func Available() bool { return available }

// Handler serves the web app. Requests that match no file fall back to
// index.html, so the app's own routes survive a reload.
func Handler() http.Handler {
	if !available {
		return http.HandlerFunc(notBuilt)
	}
	return http.HandlerFunc(serve)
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
		http.ServeFileFS(w, r, fsys, "dist/"+page)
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
		http.ServeFileFS(w, r, fsys, "dist/"+name)
		return
	}

	// A missing file with an extension is a missing asset, not a page.
	if path.Ext(name) != "" {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
	http.ServeFileFS(w, r, fsys, "dist/index.html")
}

func fileExistsFS(fsys fs.FS, name string) bool {
	// ReadFile succeeds only for regular files, so a directory never counts.
	_, err := fs.ReadFile(fsys, "dist/"+name)
	return err == nil
}

func notBuilt(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
<title>DeskDB: web app not built</title>
<style>
  body { font-family: system-ui, sans-serif; max-width: 40rem; margin: 15vh auto; padding: 0 1.5rem; line-height: 1.5; color: #1c1c1e; }
  code { background: #f0f0f2; padding: 0.1em 0.35em; border-radius: 4px; }
</style>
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
