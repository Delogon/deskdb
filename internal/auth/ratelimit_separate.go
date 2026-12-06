package auth

import "net/http"

// M7-D13: some routes have a rate limit of their own (batch ingest). They
// neither use the interactive per-user and per-token buckets nor leave those
// buckets short for interactive requests.
var separateLimits []func(r *http.Request) bool

// RegisterSeparateLimit exempts the requests match accepts from the
// interactive limits. Call it while the app is built.
func RegisterSeparateLimit(match func(r *http.Request) bool) {
	separateLimits = append(separateLimits, match)
}

func hasSeparateLimit(r *http.Request) bool {
	for _, m := range separateLimits {
		if m(r) {
			return true
		}
	}
	return false
}
