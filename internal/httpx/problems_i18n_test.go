package httpx

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func problemHandler(status int, body string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
}

func serve(h http.Handler, acceptLanguage string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/x", nil)
	if acceptLanguage != "" {
		req.Header.Set("Accept-Language", acceptLanguage)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestLocalizeProblemsTranslatesForGerman(t *testing.T) {
	body := `{"title":"Not Found","status":404,"detail":"table not found","request_id":"abc","errors":[{"message":"Enter a valid email address.","location":"body.email"}]}`
	rec := serve(LocalizeProblems(problemHandler(404, body)), "de-DE,de;q=0.9,en;q=0.8")
	if rec.Code != 404 {
		t.Fatalf("status %d", rec.Code)
	}
	var got struct {
		Title     string
		Detail    string
		RequestID string `json:"request_id"`
		Status    int
		Errors    []struct{ Message, Location string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("%v: %s", err, rec.Body)
	}
	if got.Title != "Nicht gefunden" || got.Detail != "Tabelle nicht gefunden." {
		t.Errorf("title and detail: %+v", got)
	}
	if got.Status != 404 || got.RequestID != "abc" || got.Errors[0].Location != "body.email" ||
		got.Errors[0].Message != "Geben Sie eine gültige E-Mail-Adresse ein." {
		t.Errorf("machine parts or messages: %+v", got)
	}
	if rec.Header().Get("Content-Length") == "" {
		t.Error("no Content-Length for the rewritten body")
	}
}

func TestLocalizeProblemsLeavesEverythingElseAlone(t *testing.T) {
	body := `{"title":"Not Found","status":404,"detail":"table not found"}`
	for _, header := range []string{"", "en-US", "fr", "en,de;q=0.5"} {
		if got := serve(LocalizeProblems(problemHandler(404, body)), header).Body.String(); got != body {
			t.Errorf("Accept-Language %q changed the body: %s", header, got)
		}
	}
	// An unknown message and a title that is not the status text stay English.
	rec := serve(LocalizeProblems(problemHandler(422, `{"title":"Custom","status":422,"detail":"Some new message."}`)), "de")
	if !strings.Contains(rec.Body.String(), `"Custom"`) || !strings.Contains(rec.Body.String(), "Some new message.") {
		t.Errorf("body: %s", rec.Body)
	}
	// A success passes through.
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"detail":"table not found"}`))
	})
	if got := serve(LocalizeProblems(ok), "de").Body.String(); got != `{"detail":"table not found"}` {
		t.Errorf("success body: %s", got)
	}
}
