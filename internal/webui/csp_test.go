package webui

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/csp"
)

// directive returns the sources of one directive of a policy.
func directive(policy, name string) []string {
	for _, part := range strings.Split(policy, ";") {
		fields := strings.Fields(part)
		if len(fields) > 0 && fields[0] == name {
			return fields[1:]
		}
	}
	return nil
}

func TestPoliciesLeaveNoInlineStylesExceptTheReference(t *testing.T) {
	for name, policy := range map[string]string{"app": contentSecurityPolicy, "not built": notBuiltPolicy} {
		if strings.Contains(policy, "unsafe-inline") || strings.Contains(policy, "unsafe-eval") {
			t.Errorf("%s policy allows inline code: %s", name, policy)
		}
	}
	if got := directive(contentSecurityPolicy, "style-src"); len(got) != 1 || got[0] != "'self'" {
		t.Errorf("app style-src = %v", got)
	}
	if got := directive(contentSecurityPolicy, "script-src"); len(got) != 1 || got[0] != "'self'" {
		t.Errorf("app script-src = %v", got)
	}
	// The reference is the one documented exception, and only for styles.
	if got := directive(referencePolicy, "script-src"); len(got) != 1 || got[0] != "'self'" {
		t.Errorf("reference script-src = %v", got)
	}
	if !strings.Contains(referencePolicy, "style-src 'self' 'unsafe-inline'") {
		t.Error("the reference policy no longer documents its inline style exception")
	}
	for name, policy := range map[string]string{"app": contentSecurityPolicy, "reference": referencePolicy} {
		if got := directive(policy, "report-uri"); len(got) != 1 || got[0] != "/csp-report" {
			t.Errorf("%s report-uri = %v", name, got)
		}
		if got := directive(policy, "frame-ancestors"); len(got) != 1 || got[0] != "'none'" {
			t.Errorf("%s frame-ancestors = %v", name, got)
		}
	}
}

func TestNotBuiltPageStylesMatchItsPolicyHash(t *testing.T) {
	rec := httptest.NewRecorder()
	notBuilt(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d", rec.Code)
	}
	policy := rec.Header().Get("Content-Security-Policy")
	if strings.Contains(policy, "unsafe-inline") {
		t.Fatalf("policy = %q", policy)
	}
	body := rec.Body.String()
	match := regexp.MustCompile(`(?s)<style>(.*?)</style>`).FindStringSubmatch(body)
	if match == nil {
		t.Fatal("no style element")
	}
	if got := directive(policy, "style-src"); len(got) != 1 || got[0] != csp.StyleHash(match[1]) {
		t.Errorf("style-src = %v, want the hash of the page's stylesheet", got)
	}
	if strings.Contains(body, " style=") || strings.Contains(body, "<script") {
		t.Error("the page has inline styles or scripts outside the hashed element")
	}
}
