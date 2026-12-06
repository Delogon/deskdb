package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Delogon/deskdb/internal/outbound"
)

// Limits of one call.
const (
	// DefaultTimeout bounds a call including its retry. Local models are
	// slow, so it is longer than the outbound default.
	DefaultTimeout = 90 * time.Second
	// MaxResponseBytes bounds an answer.
	MaxResponseBytes = 4 << 20
	defaultMaxTokens = 1024
	maxEmbedTexts    = 256
	retryWait        = 800 * time.Millisecond
	maxRetryWait     = 5 * time.Second
)

// openAI speaks the OpenAI-compatible dialect: POST {base}/chat/completions
// and {base}/embeddings.
type openAI struct {
	base       *url.URL
	key        string
	model      string
	embedModel string
	client     *outbound.Client
	// noSchema is set once the endpoint refused response_format; later calls
	// then put the schema in the prompt straight away. Shared by the
	// providers the Service builds, so it survives between calls.
	noSchema *atomic.Bool
	// wait is the pause before the retry; tests shorten it.
	wait time.Duration
}

var _ Provider = (*openAI)(nil)

type wireRequest struct {
	Model          string          `json:"model"`
	Messages       []Message       `json:"messages"`
	MaxTokens      int             `json:"max_tokens,omitempty"`
	ResponseFormat json.RawMessage `json:"response_format,omitempty"`
}

type wireChatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

type wireEmbedResponse struct {
	Data []struct {
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
	Usage struct {
		PromptTokens int `json:"prompt_tokens"`
	} `json:"usage"`
}

// Chat implements Provider.
func (p *openAI) Chat(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	if p.model == "" {
		return ChatResponse{}, problem(ErrNotConfigured, "No chat model is set in the AI section of the admin panel.")
	}
	if len(req.Messages) == 0 {
		return ChatResponse{}, errors.New("ai: a chat request needs a message")
	}
	body := wireRequest{Model: p.model, Messages: req.Messages, MaxTokens: req.MaxTokens}
	if body.MaxTokens <= 0 {
		body.MaxTokens = defaultMaxTokens
	}
	withSchema := len(req.Schema) > 0
	if withSchema && !json.Valid(req.Schema) {
		return ChatResponse{}, errors.New("ai: the schema is not valid JSON")
	}
	useFormat := withSchema && !p.noSchema.Load()
	if useFormat {
		name := req.SchemaName
		if name == "" {
			name = "answer"
		}
		body.ResponseFormat, _ = json.Marshal(map[string]any{
			"type":        "json_schema",
			"json_schema": map[string]any{"name": name, "schema": req.Schema, "strict": true},
		})
	} else if withSchema {
		body.Messages = withSchemaPrompt(req.Messages, req.Schema)
	}

	raw, status, err := p.post(ctx, "chat/completions", body)
	if err != nil {
		return ChatResponse{}, err
	}
	if useFormat && (status == http.StatusBadRequest || status == http.StatusUnprocessableEntity) && mentionsFormat(raw) {
		// The endpoint does not know JSON Schema answers: ask in the prompt.
		p.noSchema.Store(true)
		body.ResponseFormat = nil
		body.Messages = withSchemaPrompt(req.Messages, req.Schema)
		if raw, status, err = p.post(ctx, "chat/completions", body); err != nil {
			return ChatResponse{}, err
		}
	}
	if err := p.statusError(status, raw); err != nil {
		return ChatResponse{}, err
	}
	var out wireChatResponse
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Choices) == 0 {
		return ChatResponse{}, problem(ErrProvider, "The AI provider answered, but not in the format of the OpenAI chat API. Check the endpoint address.")
	}
	content := strings.TrimSpace(out.Choices[0].Message.Content)
	if content == "" {
		return ChatResponse{}, problem(ErrBadAnswer, "The AI model returned an empty answer.")
	}
	usage := Usage{InputTokens: out.Usage.PromptTokens, OutputTokens: out.Usage.CompletionTokens}
	if usage.InputTokens == 0 && usage.OutputTokens == 0 {
		usage = Usage{InputTokens: estimateTokens(joinContents(req.Messages)), OutputTokens: estimateTokens(content)}
	}
	if withSchema {
		content, err = checkJSON(content, req.Schema)
		if err != nil {
			// The call was made and used tokens even though the answer is unusable.
			return ChatResponse{Usage: usage}, err
		}
	}
	return ChatResponse{Content: content, Usage: usage}, nil
}

// Embed implements Provider.
func (p *openAI) Embed(ctx context.Context, req EmbedRequest) (EmbedResponse, error) {
	if p.embedModel == "" {
		return EmbedResponse{}, problem(ErrNotConfigured, "No embedding model is set in the AI section of the admin panel.")
	}
	if len(req.Texts) == 0 {
		return EmbedResponse{}, nil
	}
	if len(req.Texts) > maxEmbedTexts {
		return EmbedResponse{}, fmt.Errorf("ai: at most %d texts per embedding call", maxEmbedTexts)
	}
	raw, status, err := p.post(ctx, "embeddings", map[string]any{"model": p.embedModel, "input": req.Texts})
	if err != nil {
		return EmbedResponse{}, err
	}
	if err := p.statusError(status, raw); err != nil {
		return EmbedResponse{}, err
	}
	var out wireEmbedResponse
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Data) != len(req.Texts) {
		return EmbedResponse{}, problem(ErrProvider, "The AI provider returned a different number of embeddings than texts, or not in the format of the OpenAI embeddings API.")
	}
	slices.SortFunc(out.Data, func(a, b struct {
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	}) int {
		return a.Index - b.Index
	})
	vectors := make([][]float32, len(out.Data))
	for i, d := range out.Data {
		if len(d.Embedding) == 0 {
			return EmbedResponse{}, problem(ErrProvider, "The AI provider returned an empty embedding.")
		}
		vectors[i] = d.Embedding
	}
	usage := Usage{InputTokens: out.Usage.PromptTokens}
	if usage.InputTokens == 0 {
		usage.InputTokens = estimateTokens(strings.Join(req.Texts, " "))
	}
	return EmbedResponse{Vectors: vectors, Usage: usage}, nil
}

// post sends one JSON request and returns the body and status of the final
// answer. It retries once on 429 and on 5xx, after a pause. It returns an
// error only when no answer came.
func (p *openAI) post(ctx context.Context, path string, payload any) ([]byte, int, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, fmt.Errorf("ai: encode request: %w", err)
	}
	target := p.base.JoinPath(path).String()
	var raw []byte
	var status int
	for attempt := 0; attempt < 2; attempt++ {
		var retryAfter time.Duration
		raw, status, retryAfter, err = p.once(ctx, target, data)
		if err != nil {
			return nil, 0, err
		}
		if status != http.StatusTooManyRequests && status < 500 {
			break
		}
		if attempt == 0 {
			wait := p.wait
			if retryAfter > 0 {
				wait = min(retryAfter, maxRetryWait)
			}
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return nil, 0, problem(ErrProvider, "The AI call was cancelled.")
			}
		}
	}
	return raw, status, nil
}

func (p *openAI) once(ctx context.Context, target string, data []byte) (body []byte, status int, retryAfter time.Duration, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("ai: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "deskdb")
	if p.key != "" {
		req.Header.Set("Authorization", "Bearer "+p.key)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, 0, 0, p.transportError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, 0, 0, p.transportError(err)
	}
	if s := resp.Header.Get("Retry-After"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			retryAfter = time.Duration(n) * time.Second
		}
	}
	return raw, resp.StatusCode, retryAfter, nil
}

// transportError says what went wrong without the URL, the key or any body.
func (p *openAI) transportError(err error) error {
	host := p.base.Hostname()
	switch {
	case errors.Is(err, outbound.ErrBlocked):
		return problem(ErrProvider, fmt.Sprintf("DeskDB may not call %s: it is a private or reserved address. An instance admin can confirm a private host in the AI section.", host))
	case errors.Is(err, outbound.ErrPort):
		return problem(ErrProvider, "The port of the AI endpoint is not allowed: use 80, 443 or a port from 1024 up.")
	case errors.Is(err, outbound.ErrResponseTooLarge):
		return problem(ErrProvider, "The AI provider's answer is larger than the limit of "+strconv.Itoa(MaxResponseBytes>>20)+" MiB.")
	case errors.Is(err, context.DeadlineExceeded):
		return problem(ErrProvider, "The AI provider did not answer in time ("+host+").")
	case errors.Is(err, context.Canceled):
		return problem(ErrProvider, "The AI call was cancelled.")
	}
	return problem(ErrProvider, "The AI provider could not be reached ("+host+").")
}

// statusError turns a non-2xx answer into a problem.
func (p *openAI) statusError(status int, raw []byte) error {
	if status >= 200 && status < 300 {
		return nil
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return problem(ErrProvider, "The AI provider rejected the API key (status "+strconv.Itoa(status)+").")
	case http.StatusNotFound:
		return problem(ErrProvider, "The AI provider does not know this address or model (status 404). Check the endpoint and the model name.")
	case http.StatusTooManyRequests:
		return problem(ErrProvider, "The AI provider is rate limiting requests (status 429). Try again later.")
	}
	msg := p.scrub(providerMessage(raw))
	if msg != "" {
		msg = ": " + msg
	}
	return problem(ErrProvider, "The AI provider answered with status "+strconv.Itoa(status)+msg)
}

// scrub removes the key from text that came from the other side.
func (p *openAI) scrub(s string) string {
	if p.key != "" {
		s = strings.ReplaceAll(s, p.key, "[key]")
	}
	return s
}

// providerMessage is the error message of an OpenAI-style error body,
// shortened.
func providerMessage(raw []byte) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	msg := ""
	if json.Unmarshal(raw, &e) == nil {
		msg = e.Error.Message
	}
	msg = strings.Join(strings.Fields(msg), " ")
	if len(msg) > 200 {
		msg = msg[:200] + "…"
	}
	return msg
}

func mentionsFormat(raw []byte) bool {
	s := strings.ToLower(string(raw))
	return strings.Contains(s, "response_format") || strings.Contains(s, "json_schema") || strings.Contains(s, "schema")
}

// withSchemaPrompt adds the schema to the system message, for endpoints that
// cannot enforce it.
func withSchemaPrompt(msgs []Message, schema json.RawMessage) []Message {
	note := "Answer with one JSON value only, no other text and no code fence, that follows this JSON Schema:\n" + string(schema)
	out := slices.Clone(msgs)
	if len(out) > 0 && out[0].Role == "system" {
		out[0].Content += "\n\n" + note
		return out
	}
	return append([]Message{{Role: "system", Content: note}}, out...)
}

// checkJSON returns the answer as JSON text: code fences are removed, and the
// text must parse. When the schema says the answer is an object with required
// keys, they must be there.
func checkJSON(content string, schema json.RawMessage) (string, error) {
	text := strings.TrimSpace(content)
	if strings.HasPrefix(text, "```") {
		text = strings.TrimPrefix(text, "```json")
		text = strings.TrimPrefix(text, "```")
		text = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(text), "```"))
	}
	bad := problem(ErrBadAnswer, "The AI model did not return the requested JSON. Try again, or choose a model that can follow a format.")
	if !json.Valid([]byte(text)) {
		return "", bad
	}
	var s struct {
		Type     string   `json:"type"`
		Required []string `json:"required"`
	}
	if json.Unmarshal(schema, &s) == nil && s.Type == "object" {
		var obj map[string]json.RawMessage
		if json.Unmarshal([]byte(text), &obj) != nil {
			return "", bad
		}
		for _, k := range s.Required {
			if _, ok := obj[k]; !ok {
				return "", problem(ErrBadAnswer, "The AI model's answer lacks the field \""+k+"\". Try again.")
			}
		}
	}
	return text, nil
}

func joinContents(msgs []Message) string {
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(m.Content)
		b.WriteByte(' ')
	}
	return b.String()
}

// estimateTokens is used when an endpoint reports no usage: about four
// characters to a token, rounded up.
func estimateTokens(s string) int { return (len(s) + 3) / 4 }
