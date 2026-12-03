package views

import "testing"

func TestCanonicalOrigins(t *testing.T) {
	for _, origin := range []string{"https://allowed.example", "http://localhost:3000", "https://[::1]:443"} {
		if _, err := canonicalOrigins([]string{origin}); err != nil {
			t.Errorf("%q: %v", origin, err)
		}
	}
	for _, origin := range []string{"*", "https://*.example.com", "https://example.com/path", "https://user@example.com", "https://example.com;frame-ancestors *", "https://example.com\nhttps://evil.example", "javascript:alert(1)"} {
		if _, err := canonicalOrigins([]string{origin}); err == nil {
			t.Errorf("accepted %q", origin)
		}
	}
}
