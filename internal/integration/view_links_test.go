package integration

import (
	"io"
	"net/http"
	neturl "net/url"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
)

func TestPublicViewLink(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	stranger := s.stranger("stranger@example.org", "Stranger")
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tasks")
	name := primary(admin, table)
	secret := addField(admin, table.ID, "Private", "text", nil)
	addRecordsWith(admin, table.ID, []api.RecordInput{
		{Values: map[string]any{name.ID.String(): "Include", secret.ID.String(): "hidden-secret"}},
		{Values: map[string]any{name.ID.String(): "Exclude", secret.ID.String(): "other-secret"}},
	})
	view := table.Views[0]
	viewURL := urlPathView(view.ID.String())
	var updated api.View
	admin.ok(http.MethodPatch, viewURL, map[string]any{"config": map[string]any{
		"columns": map[string]any{"hidden": []string{secret.ID.String()}},
		"filter":  api.Filter{Operator: "contains", FieldID: &name.ID, Value: "Include"},
	}}, &updated)
	stranger.send(http.MethodPost, viewURL+"/link", map[string]any{}).wantStatus(http.StatusNotFound)
	var personal api.View
	admin.ok(http.MethodPost, url("tables", table.ID.String(), "views"), map[string]any{"name": "Personal", "personal": true}, &personal)
	admin.send(http.MethodPost, urlPathView(personal.ID.String())+"/link", map[string]any{}).wantStatus(http.StatusNotFound)
	admin.send(http.MethodPost, viewURL+"/link", map[string]any{"embedOrigins": []string{"https://example.com; frame-ancestors *"}}).wantStatus(http.StatusUnprocessableEntity)
	var link struct {
		Path string `json:"path"`
	}
	admin.ok(http.MethodPost, viewURL+"/link", map[string]any{"password": "secret password", "embedOrigins": []string{"https://allowed.example"}}, &link)
	get := s.browser().send(http.MethodGet, link.Path, nil)
	get.wantStatus(http.StatusOK)
	if !strings.Contains(string(get.body), "Enter the password") || strings.Contains(string(get.body), "Include") {
		t.Fatalf("challenge leaked data: %s", get.body)
	}
	csp := get.header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "frame-ancestors https://allowed.example") || strings.Contains(csp, "blocked.example") || get.header.Get("X-Frame-Options") != "" {
		t.Fatalf("unexpected frame policy: %s", csp)
	}
	post := func(pw string) (int, string) {
		t.Helper()
		resp, err := http.PostForm(s.url+link.Path, neturl.Values{"password": {pw}})
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := resp.Body.Close(); err != nil {
				t.Errorf("close password response: %v", err)
			}
		}()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(body)
	}
	if status, body := post("wrong"); status != http.StatusUnauthorized || strings.Contains(body, "Include") {
		t.Fatalf("wrong password: %d %s", status, body)
	}
	if status, body := post("secret password"); status != http.StatusOK || !strings.Contains(body, "Include") || strings.Contains(body, "Exclude") || strings.Contains(body, "hidden-secret") || strings.Contains(body, "Private") {
		t.Fatalf("projection or filter: %d %s", status, body)
	}
	admin.send(http.MethodDelete, viewURL+"/link", nil).wantStatus(http.StatusNoContent)
	s.browser().send(http.MethodGet, link.Path, nil).wantStatus(http.StatusNotFound)
	admin.ok(http.MethodPost, viewURL+"/link", map[string]any{}, &link)
	first := link.Path
	public := s.browser().send(http.MethodGet, first, nil)
	public.wantStatus(http.StatusOK)
	if public.header.Get("X-Frame-Options") != "DENY" || !strings.Contains(public.header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatal("embedding was not denied by default")
	}
	if policy := public.header.Get("Content-Security-Policy"); strings.Contains(policy, "unsafe-inline") ||
		!strings.Contains(policy, "style-src 'sha256-") || !strings.Contains(policy, "report-uri /csp-report") {
		t.Fatalf("shared page policy = %q", policy)
	}
	allFields := getTable(admin, table.ID).Fields
	hidden := make([]string, 0, len(allFields))
	for _, field := range allFields {
		hidden = append(hidden, field.ID.String())
	}
	admin.ok(http.MethodPatch, viewURL, map[string]any{"config": map[string]any{"columns": map[string]any{"hidden": hidden}}}, &updated)
	allHidden := s.browser().send(http.MethodGet, first, nil)
	allHidden.wantStatus(http.StatusOK)
	if strings.Contains(string(allHidden.body), "Include") || strings.Contains(string(allHidden.body), "hidden-secret") {
		t.Fatalf("all-hidden view leaked data: %s", allHidden.body)
	}
	admin.ok(http.MethodPost, viewURL+"/link", map[string]any{}, &link)
	if first == link.Path {
		t.Fatal("republishing reused a capability")
	}
	s.browser().send(http.MethodGet, first, nil).wantStatus(http.StatusNotFound)
	s.browser().send(http.MethodDelete, link.Path, nil).wantStatus(http.StatusMethodNotAllowed)
}

func urlPathView(id string) string { return url("views", id) }
