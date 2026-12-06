package webui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestLLMsTxtServed(t *testing.T) {
	rec := httptest.NewRecorder()
	Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/llms.txt", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("Content-Type = %q", ct)
	}
	if !strings.HasPrefix(rec.Body.String(), "# DeskDB\n") {
		t.Errorf("body does not start with the title: %.40q", rec.Body.String())
	}
	post := httptest.NewRecorder()
	Handler().ServeHTTP(post, httptest.NewRequest(http.MethodPost, "/llms.txt", nil))
	if post.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST status %d, want 405", post.Code)
	}
}

// Every link of llms.txt names a file of the repository that exists.
func TestLLMsTxtLinksResolve(t *testing.T) {
	const prefix = "https://github.com/Delogon/deskdb/blob/main/"
	links := regexp.MustCompile(`\]\(([^)\s]+)\)`).FindAllStringSubmatch(string(llmsTxt), -1)
	if len(links) == 0 {
		t.Fatal("no links found")
	}
	for _, m := range links {
		rel, ok := strings.CutPrefix(m[1], prefix)
		if !ok {
			t.Errorf("link %q does not point into the repository", m[1])
			continue
		}
		if _, err := os.Stat(filepath.Join("..", "..", filepath.FromSlash(rel))); err != nil {
			t.Errorf("link %q: %v", m[1], err)
		}
	}
}
