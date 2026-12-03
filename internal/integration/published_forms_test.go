package integration

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
)

func TestPublishedForm(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	f := newFormFixture(t, admin, ws.ID)
	admin.ok(http.MethodPost, url("tables", f.table.ID.String(), "views"), map[string]any{"name": "Public intake", "kind": "form"}, &f.view)
	f.saveForm(admin, map[string]any{"form": map[string]any{"fields": []any{
		map[string]any{"fieldId": f.name.ID, "required": true},
		map[string]any{"fieldId": f.urgent.ID},
		map[string]any{"fieldId": f.notes.ID, "required": true, "conditions": []any{map[string]any{"fieldId": f.urgent.ID, "operator": "is", "value": "true"}}},
	}}}).wantStatus(http.StatusOK)
	linkURL := urlPathView(f.view.ID.String()) + "/form-link"
	var link struct {
		Path string `json:"path"`
	}
	stranger := s.stranger("form-stranger@example.org", "Respondent")
	stranger.send(http.MethodPost, linkURL, map[string]any{}).wantStatus(http.StatusNotFound)
	admin.send(http.MethodPost, urlPathView(f.view.ID.String())+"/link", map[string]any{}).wantStatus(http.StatusUnprocessableEntity)
	admin.ok(http.MethodPost, linkURL, map[string]any{"responseCap": 5}, &link)
	token := strings.TrimPrefix(link.Path, "/forms/")
	public := url("forms", token)
	anonymous := s.browser()
	schema := anonymous.send(http.MethodGet, public, nil)
	schema.wantStatus(http.StatusOK)
	if schema.header.Get("Cache-Control") != "no-store" {
		t.Fatal("public schema must not be cached")
	}
	if strings.Contains(string(schema.body), "records") {
		t.Fatalf("schema exposed records: %s", schema.body)
	}
	anonymous.send(http.MethodPost, public+"/responses", map[string]any{"values": map[string]any{f.name.ID.String(): "Missing notes", f.urgent.ID.String(): true}}).wantStatus(http.StatusUnprocessableEntity)
	anonymous.send(http.MethodPost, public+"/responses", map[string]any{"values": map[string]any{f.name.ID.String(): "First", f.notes.ID.String(): "hidden secret"}}).wantStatus(http.StatusNoContent)
	var anonymousAudit int
	if err := s.pool.QueryRow(context.Background(), `SELECT count(*) FROM deskdb.audit_events WHERE object_id=$1 AND action='records.create' AND actor_id IS NULL`, f.table.ID.String()).Scan(&anonymousAudit); err != nil || anonymousAudit != 1 {
		t.Fatalf("anonymous audit count %d: %v", anonymousAudit, err)
	}
	records := f.created(admin)
	if len(records) != 1 || records[0].Values[f.notes.ID.String()] != nil {
		t.Fatalf("hidden value stored: %+v", records)
	}
	var wg sync.WaitGroup
	statuses := make(chan int, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			body := fmt.Sprintf(`{"values":{"%s":"Concurrent %d"}}`, f.name.ID.String(), i)
			resp, err := http.Post(s.url+public+"/responses", "application/json", bytes.NewBufferString(body))
			if err != nil {
				statuses <- 0
				return
			}
			_, readErr := io.Copy(io.Discard, resp.Body)
			closeErr := resp.Body.Close()
			if readErr != nil || closeErr != nil {
				t.Errorf("close concurrent response: read: %v, close: %v", readErr, closeErr)
				return
			}
			statuses <- resp.StatusCode
		}(i)
	}
	wg.Wait()
	close(statuses)
	successes := 0
	for status := range statuses {
		if status == http.StatusNoContent {
			successes++
		} else if status != http.StatusNotFound {
			t.Errorf("unexpected concurrent status %d", status)
		}
	}
	if successes != 4 {
		t.Fatalf("accepted %d concurrent submissions, want 4", successes)
	}
	if got := len(f.created(admin)); got != 5 {
		t.Fatalf("created %d records, want 5", got)
	}
	anonymous.send(http.MethodGet, public, nil).wantStatus(http.StatusNotFound)
	admin.ok(http.MethodPost, linkURL, map[string]any{"requireSignIn": true}, &link)
	old := public
	public = url("forms", strings.TrimPrefix(link.Path, "/forms/"))
	anonymous.send(http.MethodGet, old, nil).wantStatus(http.StatusNotFound)
	anonymous.send(http.MethodGet, public, nil).wantStatus(http.StatusUnauthorized)
	anonymous.send(http.MethodPost, public+"/responses", map[string]any{"values": map[string]any{f.name.ID.String(): "anonymous"}}).wantStatus(http.StatusUnauthorized)
	stranger.send(http.MethodGet, public, nil).wantStatus(http.StatusOK)
	stranger.send(http.MethodPost, public+"/responses", map[string]any{"values": map[string]any{f.name.ID.String(): "Signed in"}}).wantStatus(http.StatusNoContent)
	stranger.send(http.MethodPost, url("tables", f.table.ID.String(), "records", "query"), api.RecordsQuery{}).wantStatus(http.StatusNotFound)
	admin.send(http.MethodDelete, linkURL, nil).wantStatus(http.StatusNoContent)
	stranger.send(http.MethodGet, public, nil).wantStatus(http.StatusNotFound)
	stranger.send(http.MethodPost, public+"/responses", map[string]any{"values": map[string]any{f.name.ID.String(): "revoked"}}).wantStatus(http.StatusNotFound)
}
