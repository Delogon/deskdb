// Package ai is the one place where DeskDB talks to a language model. Every
// AI feature of DeskDB (filter by sentence, formula help, and later the
// embedding field) asks this package for a Client and sends nothing by any
// other route. docs/AI.md describes what is sent where.
//
// The layer is safe by default:
//
//   - Nothing configured means no call: without an endpoint, or while a
//     workspace has not opted in, Service.For returns an error and no
//     outbound request is ever made.
//   - The admin's API key is sealed in the secrets store and is never
//     returned by the API, logged or audited.
//   - Every call goes through the SSRF-guarded outbound client. A private or
//     loopback endpoint (a model on the LAN) works only after the admin
//     confirms that one host explicitly.
//   - Usage is counted per workspace, user, feature and day, and a monthly
//     token budget stops the features with a clear problem.
//   - With redaction on, e-mail addresses, phone numbers, IBAN-like strings
//     and long digit runs are replaced by placeholders before text leaves
//     the instance, and put back where the same placeholder returns.
//   - A feature runs as the requesting person. The layer reads no data of
//     its own: the caller hands it what it may send and says so in
//     Client.Describe.
//
// The only dialect is the OpenAI-compatible HTTP API (chat completions and
// embeddings), which hosted providers and local servers such as Ollama, LM
// Studio and llama.cpp speak.
package ai

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/Delogon/deskdb/internal/kernel"
)

// Feature names what a call is for. Usage and the preview in the UI are kept
// per feature.
type Feature string

// The features. M7 adds the embedding field.
const (
	FeatureFilter    Feature = "filter"
	FeatureFormula   Feature = "formula"
	FeatureEmbedding Feature = "embedding"
)

// Valid reports whether f is a feature of this version.
func (f Feature) Valid() bool {
	switch f {
	case FeatureFilter, FeatureFormula, FeatureEmbedding:
		return true
	}
	return false
}

// Provider is a model endpoint.
type Provider interface {
	Chat(ctx context.Context, req ChatRequest) (ChatResponse, error)
	Embed(ctx context.Context, req EmbedRequest) (EmbedResponse, error)
}

// Message is one turn of a conversation. Role is system, user or assistant.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatRequest asks the model for a reply.
type ChatRequest struct {
	Messages []Message
	// Schema, when set, is a JSON Schema the answer must follow. The layer
	// asks the endpoint for it and checks that the answer is JSON.
	Schema json.RawMessage
	// SchemaName names the schema for the endpoint; "answer" when empty.
	SchemaName string
	// MaxTokens caps the answer. Zero means 1024.
	MaxTokens int
}

// Usage is what a call used, as the endpoint reports it (estimated when the
// endpoint does not).
type Usage struct {
	InputTokens  int `json:"inputTokens"`
	OutputTokens int `json:"outputTokens"`
}

// ChatResponse is the model's reply. With a schema, Content is JSON text.
type ChatResponse struct {
	Content string
	Usage   Usage
}

// EmbedRequest asks for one vector per text.
type EmbedRequest struct {
	Texts []string
}

// EmbedResponse holds the vectors in the order of the texts.
type EmbedResponse struct {
	Vectors [][]float32
	Usage   Usage
}

// Error is a problem the layer reports. It is a conflict (409) to the API,
// with a message written for the person, and it can be recognised with
// errors.Is against the Err values below.
type Error struct {
	kind  string
	inner error
}

func newError(kind, message string) *Error {
	return &Error{kind: kind, inner: kernel.Conflict(message)}
}

func (e *Error) Error() string { return e.inner.Error() }

// Unwrap lets httpx map the error to its status.
func (e *Error) Unwrap() error { return e.inner }

// Is matches the Err values by kind.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.kind == e.kind
}

// The kinds of problem, for errors.Is.
var (
	// ErrNotConfigured: the admin has not set a provider (or not the model
	// the feature needs).
	ErrNotConfigured = newError("not_configured", "AI is not set up on this instance.")
	// ErrNotEnabled: the workspace has not opted in.
	ErrNotEnabled = newError("not_enabled", "AI is turned off for this workspace.")
	// ErrBudget: the monthly token budget is spent.
	ErrBudget = newError("budget", "The AI budget is spent.")
	// ErrPersonalData: the call names a personal field and the workspace
	// does not allow personal data to go to the AI provider.
	ErrPersonalData = newError("personal_data", "This call would send personal data to the AI provider.")
	// ErrProvider: the endpoint failed or could not be reached.
	ErrProvider = newError("provider", "The AI provider failed.")
	// ErrBadAnswer: the model did not return the requested JSON.
	ErrBadAnswer = newError("bad_answer", "The AI model did not answer in the requested format.")
)

// providerErr and friends make an error of a kind with a specific message.
func problem(base *Error, message string) error {
	return &Error{kind: base.kind, inner: kernel.Conflict(message)}
}

// IsProblem reports whether err is one of the layer's own problems.
func IsProblem(err error) bool {
	var e *Error
	return errors.As(err, &e)
}
