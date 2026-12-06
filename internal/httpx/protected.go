package httpx

import "net/http"

// HandleProtected registers a handler outside the JSON API (so the session
// middleware does not run) with the protections the API has: the per-address
// rate limit, the body limit, the request timeout and the no-store header. The
// handler authenticates the request itself. It must be called before Build.
// The MCP endpoint is mounted this way (M6).
func (s *Server) HandleProtected(pattern string, h http.Handler) {
	s.Handle(pattern, s.protectAPI(h))
}
