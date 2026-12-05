// Package webdavtest is an in-process WebDAV server for tests. It serves a
// directory of the real file system with golang.org/x/net/webdav (a
// test-only use: the server binary does not link it) behind basic
// authentication.
package webdavtest

import (
	"net/http"
	"net/http/httptest"

	"golang.org/x/net/webdav"
)

// Server is the fake. Create it with New and close it with Close.
type Server struct {
	*httptest.Server
	User, Password string
}

// New serves dir at the root of the server.
func New(dir, user, password string) *Server {
	h := &webdav.Handler{FileSystem: webdav.Dir(dir), LockSystem: webdav.NewMemLS()}
	s := &Server{User: user, Password: password}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != s.User || p != s.Password {
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	return s
}
