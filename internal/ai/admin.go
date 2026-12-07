package ai

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/admin/adminroute"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbound"
	"github.com/Delogon/deskdb/internal/secrets"
)

// AISettings is the AI section's form as the admin sees it. The API key never
// leaves the server: only whether one is stored.
type AISettings struct {
	Endpoint           string `json:"endpoint" doc:"The base address of the OpenAI-compatible endpoint. Empty: AI features are off."`
	Model              string `json:"model" doc:"The chat model."`
	EmbeddingModel     string `json:"embeddingModel" doc:"The embedding model. Empty: no embeddings."`
	MonthlyTokenBudget int64  `json:"monthlyTokenBudget" doc:"Most tokens one workspace may use per month; 0 is unlimited."`
	Redact             bool   `json:"redact" doc:"Replace e-mail addresses, phone numbers, IBAN-like strings and long digit runs before text leaves the instance."`
	KeySet             bool   `json:"keySet" doc:"Whether an API key is stored. The key itself is never returned."`
	CanStoreKey        bool   `json:"canStoreKey" doc:"False when the server has no secret key, so a key cannot be kept encrypted."`
	Host               string `json:"host,omitempty" doc:"The host of the endpoint."`
	HostPrivate        bool   `json:"hostPrivate" doc:"The host is on a private or loopback network, which is called only after the admin confirms it."`
	PrivateConfirmed   bool   `json:"privateConfirmed" doc:"The admin confirmed this host."`
	Configured         bool   `json:"configured" doc:"An endpoint and a chat model are set."`
}

// AISettingsUpdate is the form the admin submits.
type AISettingsUpdate struct {
	Endpoint           string  `json:"endpoint" maxLength:"500"`
	Model              string  `json:"model" maxLength:"200"`
	EmbeddingModel     string  `json:"embeddingModel" maxLength:"200"`
	MonthlyTokenBudget int64   `json:"monthlyTokenBudget" minimum:"0"`
	Redact             bool    `json:"redact"`
	ConfirmPrivateHost bool    `json:"confirmPrivateHost,omitempty" doc:"Confirm that DeskDB may call this endpoint although its host is on a private or loopback network. Applies to this one host."`
	APIKey             *string `json:"apiKey,omitempty" maxLength:"2000" doc:"The new API key. Absent keeps the stored one; an empty string removes it."`
}

// AITestResult is the outcome of the connection test.
type AITestResult struct {
	OK        bool   `json:"ok"`
	Error     string `json:"error,omitempty" doc:"What went wrong."`
	Model     string `json:"model,omitempty"`
	LatencyMs int64  `json:"latencyMs"`
	// EmbeddingDimensions is the length of the test vector, 0 when no embedding model is set.
	EmbeddingDimensions int `json:"embeddingDimensions"`
}

type settingsOutput struct{ Body AISettings }
type updateInput struct{ Body AISettingsUpdate }
type testOutput struct{ Body AITestResult }

// Register mounts the admin and the workspace endpoints.
func (s *Service) Register(srv *httpx.Server) {
	httpx.Register(srv,
		adminroute.Operation(http.MethodGet, adminroute.Path+"/ai", "getAdminAI",
			"The AI provider settings. The API key is never returned, only whether one is stored"),
		adminroute.Guard(s.getSettings))
	httpx.Register(srv,
		adminroute.Operation(http.MethodPut, adminroute.Path+"/ai", "updateAdminAI",
			"Change the AI provider settings and the API key. A private or loopback endpoint needs the admin's confirmation"),
		adminroute.Guard(s.updateSettings))
	httpx.Register(srv,
		adminroute.Operation(http.MethodPost, adminroute.Path+"/ai/test", "testAdminAI",
			"Send a fixed, harmless prompt to the provider and report whether it answered"),
		adminroute.Guard(s.testConnection))
	s.registerWorkspace(srv)
}

// hostPrivate reports whether the guarded client refuses the host because it
// is private, loopback or reserved.
func (s *Service) hostPrivate(ctx context.Context, host string) (bool, error) {
	if s.pub == nil || host == "" {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	err := s.pub.CheckHost(ctx, host)
	switch {
	case err == nil:
		return false, nil
	case errors.Is(err, outbound.ErrSelf):
		return false, kernel.Invalid("The endpoint is this server's own address.")
	case errors.Is(err, outbound.ErrBlocked):
		return true, nil
	}
	return false, nil // not resolvable now: the call will say so
}

func (s *Service) state(ctx context.Context) (AISettings, error) {
	c, err := s.config(ctx)
	if err != nil {
		return AISettings{}, err
	}
	out := AISettings{
		Endpoint: c.Endpoint, Model: c.Model, EmbeddingModel: c.EmbedModel, MonthlyTokenBudget: c.Budget, Redact: c.Redact,
		CanStoreKey: s.secrets != nil && s.secrets.Version() != 0, Configured: c.Endpoint != "" && c.Model != "",
		Host: hostOf(c.Endpoint),
	}
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.ai_secret)`).Scan(&out.KeySet); err != nil {
		return AISettings{}, err
	}
	if out.Host != "" {
		if out.HostPrivate, err = s.hostPrivate(ctx, out.Host); err != nil {
			out.HostPrivate = false
		}
		out.PrivateConfirmed = out.HostPrivate && strings.EqualFold(c.PrivateHost, out.Host)
	}
	return out, nil
}

func (s *Service) getSettings(ctx context.Context, _ *auth.Empty, _ auth.Actor) (*settingsOutput, error) {
	st, err := s.state(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &settingsOutput{Body: st}, nil
}

func (s *Service) updateSettings(ctx context.Context, in *updateInput, actor auth.Actor) (*settingsOutput, error) {
	b := in.Body
	prev, err := s.config(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	endpoint, host := "", ""
	if strings.TrimSpace(b.Endpoint) != "" {
		u, err := ParseEndpoint(strings.TrimSpace(b.Endpoint))
		if err != nil {
			return nil, httpx.Err(err)
		}
		endpoint, host = u.String(), strings.ToLower(u.Hostname())
		port := u.Port()
		if port == "" {
			port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
		}
		if !outbound.PortAllowed(port) {
			return nil, httpx.Err(kernel.Invalid("The port of the endpoint is not allowed: use 80, 443 or a port from 1024 up."))
		}
	}
	privateHost := ""
	if host != "" {
		private, err := s.hostPrivate(ctx, host)
		if err != nil {
			return nil, httpx.Err(err)
		}
		if private {
			if s.prv == nil {
				return nil, httpx.Err(kernel.Conflict("This server does not call private addresses."))
			}
			if !b.ConfirmPrivateHost {
				return nil, httpx.Err(kernel.Conflict(host + " is on a private or loopback network. Confirm that DeskDB may call this host (it will send your prompts there), then save again."))
			}
			privateHost = host
		}
	}

	// The key after this change: kept, removed or replaced.
	var hadKey bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.ai_secret)`).Scan(&hadKey); err != nil {
		return nil, httpx.Err(err)
	}
	newKey, change := "", false
	switch {
	case endpoint == "" && hadKey:
		change = true // no provider, no key
	case b.APIKey == nil:
		// A stored key goes only to the host it was entered for.
		if hadKey && !strings.EqualFold(hostPortOf(prev.Endpoint), hostPortOf(endpoint)) {
			return nil, httpx.Err(kernel.Invalid("Enter the API key again: the host or port changed, and a stored key is sent only to the server it was entered for."))
		}
	case *b.APIKey == "":
		change = hadKey
	default:
		if s.secrets == nil || s.secrets.Version() == 0 {
			return nil, httpx.Err(kernel.Conflict("An API key can only be stored with a secret key on the server: set DESKDB_SECRET_KEY."))
		}
		newKey, change = strings.TrimSpace(*b.APIKey), true
		if strings.ContainsAny(newKey, "\r\n\t ") {
			return nil, httpx.Err(kernel.Invalid("The API key has no spaces or line breaks."))
		}
	}

	if err := s.settings.Update(ctx, actor.UserID, map[string]any{
		KeyEndpoint: endpoint, KeyModel: strings.TrimSpace(b.Model), KeyEmbed: strings.TrimSpace(b.EmbeddingModel),
		KeyBudget: b.MonthlyTokenBudget, KeyRedact: b.Redact, KeyPrivateHost: privateHost,
	}); err != nil {
		return nil, httpx.Err(err)
	}
	if change {
		if err := s.storeKey(ctx, actor, newKey); err != nil {
			return nil, httpx.Err(err)
		}
	}
	if providerChanged(prev.Endpoint, endpoint) {
		if err := s.switchOffPersonal(ctx, actor, endpoint); err != nil {
			return nil, httpx.Err(err)
		}
	}
	st, err := s.state(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &settingsOutput{Body: st}, nil
}

// storeKey seals and stores the key, or removes it when empty.
func (s *Service) storeKey(ctx context.Context, actor auth.Actor, key string) error {
	var sealed []byte
	if key != "" {
		var err error
		if sealed, err = s.secrets.Seal([]byte(key), secretContext); err != nil {
			if errors.Is(err, secrets.ErrNoKey) {
				return kernel.Conflict("An API key can only be stored with a secret key on the server: set DESKDB_SECRET_KEY.")
			}
			return err
		}
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if key == "" {
			if _, err := tx.Exec(ctx, `DELETE FROM deskdb.ai_secret`); err != nil {
				return err
			}
		} else if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.ai_secret (singleton, api_key, updated_by) VALUES (true, $1, $2)
			ON CONFLICT (singleton) DO UPDATE SET api_key = $1, updated_by = $2, updated_at = now()`,
			sealed, actor.UserID); err != nil {
			return err
		}
		id := actor.UserID
		return audit.Record(ctx, tx, audit.Entry{
			ActorID: &id, Action: audit.AdminAIKeyUpdate, ObjectType: "setting", ObjectID: "ai.api_key",
			Details: map[string]any{"cleared": key == ""},
		})
	})
}

// testPrompt is the fixed prompt of the connection test: it carries no data.
const testPrompt = "Reply with the single word: ok"

func (s *Service) testConnection(ctx context.Context, _ *auth.Empty, _ auth.Actor) (*testOutput, error) {
	c, err := s.config(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	p, err := s.provider(ctx, c, FeatureFilter)
	if err != nil {
		return nil, httpx.Err(err)
	}
	out := AITestResult{Model: c.Model}
	start := time.Now()
	_, err = p.Chat(ctx, ChatRequest{
		Messages:  []Message{{Role: "system", Content: "You are a connection test."}, {Role: "user", Content: testPrompt}},
		MaxTokens: 16,
	})
	if err == nil && c.EmbedModel != "" {
		var emb EmbedResponse
		if emb, err = p.Embed(ctx, EmbedRequest{Texts: []string{"connection test"}}); err == nil && len(emb.Vectors) == 1 {
			out.EmbeddingDimensions = len(emb.Vectors[0])
		}
	}
	out.LatencyMs = time.Since(start).Milliseconds()
	if err != nil {
		out.Error = "The AI provider could not be used."
		if IsProblem(err) {
			out.Error = err.Error()
		}
		return &testOutput{Body: out}, nil
	}
	out.OK = true
	return &testOutput{Body: out}, nil
}
