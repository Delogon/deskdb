package views

import (
	"regexp"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/csp"
)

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

func TestPublicPageStyleMatchesItsPolicyHash(t *testing.T) {
	var page strings.Builder
	if err := publicTemplate.Execute(&page, publicPage{Name: "Shared", Fields: []string{"A"}, Rows: [][]string{{"1"}}}); err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`(?s)<style>(.*?)</style>`).FindStringSubmatch(page.String())
	if match == nil {
		t.Fatal("no style element")
	}
	for _, ancestors := range []string{"'none'", "https://a.example https://b.example"} {
		policy := publicPolicy(ancestors)
		if strings.Contains(policy, "unsafe-inline") || !strings.Contains(policy, "style-src "+csp.StyleHash(match[1])+";") {
			t.Errorf("policy = %q, want the hash of the page's stylesheet", policy)
		}
		if !strings.Contains(policy, "default-src 'none'") || !strings.Contains(policy, "frame-ancestors "+ancestors+";") ||
			!strings.Contains(policy, "report-uri /csp-report") {
			t.Errorf("policy = %q", policy)
		}
	}
	if strings.Contains(page.String(), " style=") || strings.Contains(page.String(), "<script") {
		t.Error("the page has inline styles or scripts outside the hashed element")
	}
}
