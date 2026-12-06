package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/outbound"
)

var loopback = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}

// provider returns a provider for the test server, which is on loopback.
func provider(t *testing.T, srv *httptest.Server, key string) *openAI {
	t.Helper()
	u, err := url.Parse(srv.URL + "/v1")
	if err != nil {
		t.Fatal(err)
	}
	return &openAI{
		base: u, key: key, model: "m", embedModel: "e", noSchema: new(atomic.Bool), wait: time.Millisecond,
		client: outbound.New(outbound.Config{Allow: loopback, MaxResponseBytes: 64 << 10}),
	}
}

func chatBody(content string) string {
	b, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"message": map[string]string{"content": content}}},
		"usage":   map[string]int{"prompt_tokens": 11, "completion_tokens": 5},
	})
	return string(b)
}

func TestChatSendsJSONSchemaAndKey(t *testing.T) {
	var got map[string]any
	var auth, path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth, path = r.Header.Get("Authorization"), r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, chatBody(`{"field":"Name"}`))
	}))
	defer srv.Close()
	p := provider(t, srv, "sk-secret")
	resp, err := p.Chat(context.Background(), ChatRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
		Schema:   json.RawMessage(`{"type":"object","required":["field"],"properties":{"field":{"type":"string"}}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if path != "/v1/chat/completions" || auth != "Bearer sk-secret" {
		t.Errorf("path %q auth %q", path, auth)
	}
	rf, _ := got["response_format"].(map[string]any)
	if rf["type"] != "json_schema" {
		t.Errorf("response_format %v", got["response_format"])
	}
	if resp.Content != `{"field":"Name"}` || resp.Usage != (Usage{11, 5}) {
		t.Errorf("response %+v", resp)
	}
}

func TestChatFallsBackToPromptWhenSchemaIsNotSupported(t *testing.T) {
	var calls atomic.Int32
	var last map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, ok := body["response_format"]; ok {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"response_format json_schema is not supported"}}`)
			return
		}
		last = body
		_, _ = io.WriteString(w, chatBody("```json\n{\"a\":1}\n```"))
	}))
	defer srv.Close()
	p := provider(t, srv, "")
	schema := json.RawMessage(`{"type":"object"}`)
	resp, err := p.Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "x"}}, Schema: schema})
	if err != nil || resp.Content != `{"a":1}` {
		t.Fatalf("%v %+v", err, resp)
	}
	msgs, _ := json.Marshal(last["messages"])
	if !strings.Contains(string(msgs), "JSON Schema") {
		t.Errorf("the schema is not in the prompt: %s", msgs)
	}
	// The next call does not try response_format again.
	calls.Store(0)
	if _, err := p.Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "x"}}, Schema: schema}); err != nil || calls.Load() != 1 {
		t.Errorf("second call: %v after %d requests", err, calls.Load())
	}
}

func TestChatRetriesOnceOn429And5xx(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusBadGateway} {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if calls.Add(1) == 1 {
				w.WriteHeader(status)
				return
			}
			_, _ = io.WriteString(w, chatBody("ok"))
		}))
		resp, err := provider(t, srv, "").Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "x"}}})
		srv.Close()
		if err != nil || resp.Content != "ok" || calls.Load() != 2 {
			t.Errorf("status %d: %v %+v after %d requests", status, err, resp, calls.Load())
		}
	}
	// A second failure is reported, not retried again.
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	_, err := provider(t, srv, "").Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "x"}}})
	if !errors.Is(err, ErrProvider) || calls.Load() != 2 {
		t.Errorf("%v after %d requests", err, calls.Load())
	}
}

func TestChatAnswersThatAreNotTheRequestedJSON(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","required":["field"]}`)
	for name, content := range map[string]string{
		"prose":           "Sure! The field is Name.",
		"truncated":       `{"field": "Na`,
		"missing key":     `{"other": 1}`,
		"not an object":   `[1,2]`,
		"empty":           "   ",
		"fenced garbage":  "```json\nnot json\n```",
		"scalar":          `"Name"`,
		"object as array": `[{"field":"x"}]`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, chatBody(content)) }))
		resp, err := provider(t, srv, "").Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "x"}}, Schema: schema})
		srv.Close()
		if !errors.Is(err, ErrBadAnswer) {
			t.Errorf("%s: %v", name, err)
		}
		if strings.Contains(err.Error(), "Sure") {
			t.Errorf("%s: the answer is in the error: %v", name, err)
		}
		if name != "empty" && resp.Usage.InputTokens == 0 {
			t.Errorf("%s: the tokens of an unusable answer are not reported", name)
		}
	}
}

func TestChatRefusesAnOversizedAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, chatBody(strings.Repeat("x", 100<<10)))
	}))
	defer srv.Close()
	_, err := provider(t, srv, "").Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "x"}}})
	if !errors.Is(err, ErrProvider) || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("%v", err)
	}
}

func TestProviderErrorsNeverContainTheKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"bad key sk-secret-123 for you"}}`)
	}))
	defer srv.Close()
	_, err := provider(t, srv, "sk-secret-123").Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "x"}}})
	if err == nil || strings.Contains(err.Error(), "sk-secret-123") {
		t.Errorf("%v", err)
	}
	for _, status := range []int{401, 403, 404} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		_, err := provider(t, srv, "sk-secret-123").Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "x"}}})
		srv.Close()
		if !errors.Is(err, ErrProvider) || strings.Contains(err.Error(), "sk-secret-123") {
			t.Errorf("status %d: %v", status, err)
		}
	}
}

func TestEmbed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" {
			t.Errorf("path %s", r.URL.Path)
		}
		var body struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Model != "e" || len(body.Input) != 2 {
			t.Errorf("body %+v", body)
		}
		// Out of order on purpose.
		_, _ = io.WriteString(w, `{"data":[{"index":1,"embedding":[0.3,0.4]},{"index":0,"embedding":[0.1,0.2]}],"usage":{"prompt_tokens":7}}`)
	}))
	defer srv.Close()
	resp, err := provider(t, srv, "").Embed(context.Background(), EmbedRequest{Texts: []string{"a", "b"}})
	if err != nil || len(resp.Vectors) != 2 || resp.Vectors[0][0] != 0.1 || resp.Vectors[1][1] != 0.4 || resp.Usage.InputTokens != 7 {
		t.Fatalf("%v %+v", err, resp)
	}
	// A different count is an error.
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"index":0,"embedding":[1]}]}`)
	}))
	defer bad.Close()
	if _, err := provider(t, bad, "").Embed(context.Background(), EmbedRequest{Texts: []string{"a", "b"}}); !errors.Is(err, ErrProvider) {
		t.Errorf("%v", err)
	}
}

func TestAGuardedClientRefusesLoopbackWithoutAllowance(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()
	p := provider(t, srv, "")
	p.client = outbound.New(outbound.Config{})
	_, err := p.Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "x"}}})
	if !errors.Is(err, ErrProvider) || hits.Load() != 0 {
		t.Errorf("%v, %d requests", err, hits.Load())
	}
}

func TestParseEndpoint(t *testing.T) {
	for in, want := range map[string]string{
		"https://api.openai.com":        "https://api.openai.com/v1",
		"http://localhost:11434/v1/":    "http://localhost:11434/v1",
		"https://example.org/openai/v1": "https://example.org/openai/v1",
	} {
		u, err := ParseEndpoint(in)
		if err != nil || u.String() != want {
			t.Errorf("%s: %v %v", in, u, err)
		}
	}
	for _, in := range []string{"ftp://x", "https://user:pw@x.org", "https://x.org/v1?key=1", "not a url", "https://"} {
		if _, err := ParseEndpoint(in); err == nil {
			t.Errorf("%q was accepted", in)
		}
	}
}
