package integration

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	adminpkg "github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/ai"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/scorecard"
)

// M6-A05: the AI provider layer. A fake OpenAI-compatible server stands in
// for the model; it listens on loopback, which is private, so the tests also
// show that such an endpoint works only after the admin confirms it.

const aiTestKey = "sk-test-0123456789abcdef"

type fakeModel struct {
	srv  *httptest.Server
	hits atomic.Int32

	mu       sync.Mutex
	bodies   []map[string]any
	auths    []string
	respond  func(path string, body map[string]any) (int, string)
	tokensIn int
}

func newFakeModel(t *testing.T) *fakeModel {
	t.Helper()
	m := &fakeModel{tokensIn: 10}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.hits.Add(1)
		var body map[string]any
		data, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(data, &body)
		m.mu.Lock()
		m.bodies = append(m.bodies, body)
		m.auths = append(m.auths, r.Header.Get("Authorization"))
		respond := m.respond
		m.mu.Unlock()
		status, out := http.StatusOK, ""
		switch {
		case respond != nil:
			status, out = respond(r.URL.Path, body)
		case strings.HasSuffix(r.URL.Path, "/embeddings"):
			out = `{"data":[{"index":0,"embedding":[0.5,0.25,0.125]}],"usage":{"prompt_tokens":4}}`
		default:
			out = `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, out)
	}))
	t.Cleanup(m.srv.Close)
	return m
}

// setRespond swaps the answer function while requests may still be in flight.
func (m *fakeModel) setRespond(fn func(path string, body map[string]any) (int, string)) {
	m.mu.Lock()
	m.respond = fn
	m.mu.Unlock()
}

// lastPrompt is the text of the messages of the newest chat request.
func (m *fakeModel) lastPrompt() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.bodies) - 1; i >= 0; i-- {
		if msgs, ok := m.bodies[i]["messages"].([]any); ok {
			var b strings.Builder
			for _, x := range msgs {
				b.WriteString(x.(map[string]any)["content"].(string))
				b.WriteByte('\n')
			}
			return b.String()
		}
	}
	return ""
}

func chatAnswer(content string) string {
	b, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"message": map[string]string{"content": content}}},
		"usage":   map[string]int{"prompt_tokens": 10, "completion_tokens": 5},
	})
	return string(b)
}

// configureAI sets the provider through the admin API, confirming the
// loopback host.
func configureAI(t *testing.T, admin *client, m *fakeModel, extra map[string]any) response {
	t.Helper()
	body := aiBody(m, map[string]any{"apiKey": aiTestKey})
	for k, v := range extra {
		body[k] = v
	}
	return admin.send(http.MethodPut, url("admin", "ai"), body)
}

// aiBody is a complete settings form for the model; a nil value leaves a field out.
func aiBody(m *fakeModel, extra map[string]any) map[string]any {
	body := map[string]any{
		"endpoint": m.srv.URL + "/v1", "model": "test-model", "embeddingModel": "test-embed",
		"monthlyTokenBudget": 0, "redact": true, "confirmPrivateHost": true,
	}
	for k, v := range extra {
		if v == nil {
			delete(body, k)
			continue
		}
		body[k] = v
	}
	return body
}

func aiActor(s *server) auth.Actor { return auth.Actor{UserID: userID(s, adminEmail)} }

func setWorkspaceAI(t *testing.T, owner *client, wsID uuid.UUID, enabled bool, budget int64) response {
	t.Helper()
	return owner.send(http.MethodPut, url("workspaces", wsID.String(), "ai"),
		map[string]any{"enabled": enabled, "monthlyTokenBudget": budget})
}

func TestAIMakesNoRequestWhileNothingIsConfigured(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	m := newFakeModel(t)

	var st map[string]any
	admin.ok(http.MethodGet, url("admin", "ai"), nil, &st)
	if st["configured"] != false || st["keySet"] != false || st["endpoint"] != "" {
		t.Errorf("fresh state %v", st)
	}
	// Opting in changes nothing without a provider.
	setWorkspaceAI(t, admin, ws.ID, true, 0).wantStatus(http.StatusOK)
	for _, f := range []ai.Feature{ai.FeatureFilter, ai.FeatureFormula, ai.FeatureEmbedding} {
		if _, err := s.app.AI.For(context.Background(), aiActor(s), ws.ID, f); !errors.Is(err, ai.ErrNotConfigured) {
			t.Errorf("%s: %v", f, err)
		}
	}
	admin.send(http.MethodPost, url("admin", "ai", "test"), nil).wantStatus(http.StatusConflict)
	var w struct {
		Enabled, Available bool
	}
	admin.ok(http.MethodGet, url("workspaces", ws.ID.String(), "ai"), nil, &w)
	if !w.Enabled || w.Available {
		t.Errorf("workspace state %+v", w)
	}
	if n := m.hits.Load(); n != 0 {
		t.Errorf("%d requests were made", n)
	}
}

func TestAIPrivateEndpointNeedsConfirmationAndTheKeyStaysSecret(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	m := newFakeModel(t)

	// The model is on loopback: refused until the admin confirms the host.
	r := configureAI(t, admin, m, map[string]any{"confirmPrivateHost": false})
	r.wantStatus(http.StatusConflict)
	if !strings.Contains(string(r.body), "private") || strings.Contains(string(r.body), aiTestKey) {
		t.Errorf("answer %s", r.body)
	}
	var st map[string]any
	admin.ok(http.MethodGet, url("admin", "ai"), nil, &st)
	if st["endpoint"] != "" {
		t.Errorf("the refused change was stored: %v", st)
	}
	if m.hits.Load() != 0 {
		t.Fatal("a request went to an unconfirmed private host")
	}

	r = configureAI(t, admin, m, nil)
	r.wantStatus(http.StatusOK)
	r.into(&st)
	if st["keySet"] != true || st["hostPrivate"] != true || st["privateConfirmed"] != true || st["configured"] != true {
		t.Errorf("state %v", st)
	}
	// The key is in no answer.
	get := admin.send(http.MethodGet, url("admin", "ai"), nil)
	for _, body := range [][]byte{r.body, get.body} {
		if strings.Contains(string(body), aiTestKey) {
			t.Errorf("the key is in an answer: %s", body)
		}
	}

	// The connection test sends the key to the model and succeeds.
	var res struct {
		OK                  bool
		EmbeddingDimensions int
		Error               string
	}
	admin.ok(http.MethodPost, url("admin", "ai", "test"), nil, &res)
	if !res.OK || res.EmbeddingDimensions != 3 {
		t.Errorf("test result %+v", res)
	}
	if got := m.auths[0]; got != "Bearer "+aiTestKey {
		t.Errorf("authorization %q", got)
	}
	if !strings.Contains(m.lastPrompt(), "Reply with the single word") {
		t.Errorf("the test prompt: %q", m.lastPrompt())
	}

	// The scorecard: plain http is advice, the confirmed private host is information.
	var card adminpkg.ScorecardReport
	admin.ok(http.MethodGet, adminURL("scorecard"), nil, &card)
	if r := scorecardRow(card, "ai_tls"); r.Status != scorecard.StatusWarning || r.Code != "plain" {
		t.Errorf("ai_tls %+v", r)
	}
	if r := scorecardRow(card, "ai_private_endpoint"); r.Status != scorecard.StatusPass || r.Code != "confirmed" {
		t.Errorf("ai_private_endpoint %+v", r)
	}
	if r := scorecardRow(card, "ai_redaction"); r.Status != scorecard.StatusPass || r.Code != "local" {
		t.Errorf("ai_redaction %+v", r)
	}

	// The key is stored sealed and is in no audit event, setting or alert.
	for _, q := range []string{
		`SELECT count(*) FROM deskdb.audit_events WHERE details::text LIKE '%' || $1 || '%' OR object_id LIKE '%' || $1 || '%'`,
		`SELECT count(*) FROM deskdb.instance_settings WHERE value::text LIKE '%' || $1 || '%'`,
		`SELECT count(*) FROM deskdb.ai_secret WHERE position(convert_to($1::text, 'UTF8') in api_key) > 0`,
	} {
		if n := s.count(q, aiTestKey); n != 0 {
			t.Errorf("the key is stored in the clear (%s)", q)
		}
	}
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = $1`, string(audit.AdminAIKeyUpdate)); n != 1 {
		t.Errorf("%d key events", n)
	}

	// Another host without the key entered again would send the key there.
	other := newFakeModel(t)
	r = admin.send(http.MethodPut, url("admin", "ai"), aiBody(other, map[string]any{"apiKey": nil}))
	r.wantStatus(http.StatusUnprocessableEntity)
	if !strings.Contains(string(r.body), "Enter the API key again") {
		t.Errorf("answer %s", r.body)
	}

	// Removing the key.
	admin.ok(http.MethodPut, url("admin", "ai"), aiBody(m, map[string]any{"apiKey": ""}), &st)
	if st["keySet"] != false {
		t.Errorf("state after removing the key: %v", st)
	}
	// Turning the endpoint off makes For refuse again.
	admin.ok(http.MethodPut, url("admin", "ai"), aiBody(m, map[string]any{"endpoint": "", "model": "", "embeddingModel": ""}), &st)
	before := m.hits.Load()
	if _, err := s.app.AI.For(context.Background(), aiActor(s), ws.ID, ai.FeatureFilter); !errors.Is(err, ai.ErrNotConfigured) {
		t.Errorf("%v", err)
	}
	if m.hits.Load() != before {
		t.Error("a request was made with no provider set")
	}
}

func TestAICallsAreRedactedRecordedAndBudgeted(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	m := newFakeModel(t)
	configureAI(t, admin, m, nil).wantStatus(http.StatusOK)
	setWorkspaceAI(t, admin, ws.ID, true, 0).wantStatus(http.StatusOK)
	ctx := context.Background()

	cl, err := s.app.AI.For(ctx, aiActor(s), ws.ID, ai.FeatureFilter)
	if err != nil {
		t.Fatal(err)
	}
	cl = cl.Sends("field names and types of table Tasks; no record values")
	desc := strings.Join(cl.Describe(), "\n")
	for _, want := range []string{"field names and types of table Tasks; no record values", "127.0.0.1", "test-model", "placeholders"} {
		if !strings.Contains(desc, want) {
			t.Errorf("Describe lacks %q: %s", want, desc)
		}
	}

	// Redaction round trip with a JSON schema answer.
	m.respond = func(string, map[string]any) (int, string) {
		return 200, chatAnswer(`{"who":"[EMAIL_1]","call":"[PHONE_1]"}`)
	}
	resp, err := cl.Chat(ctx, ai.ChatRequest{
		Messages: []ai.Message{{Role: "user", Content: "Find ada@example.org or +49 30 1234567 or 1234567890"}},
		Schema:   json.RawMessage(`{"type":"object","required":["who"],"properties":{"who":{"type":"string"},"call":{"type":"string"}}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	sent := m.lastPrompt()
	for _, leaked := range []string{"ada@example.org", "1234567"} {
		if strings.Contains(sent, leaked) {
			t.Errorf("%q left the instance: %q", leaked, sent)
		}
	}
	if resp.Content != `{"who":"ada@example.org","call":"+49 30 1234567"}` {
		t.Errorf("answer %s", resp.Content)
	}

	// Embeddings.
	m.respond = nil
	emb, err := cl.Embed(ctx, ai.EmbedRequest{Texts: []string{"hello"}})
	if err != nil || len(emb.Vectors) != 1 || len(emb.Vectors[0]) != 3 {
		t.Fatalf("%v %+v", err, emb)
	}

	// Usage per workspace, user, feature and day.
	var requests, in, out int64
	if err := s.pool.QueryRow(ctx, `
		SELECT sum(requests), sum(input_tokens), sum(output_tokens) FROM deskdb.ai_usage WHERE workspace_id = $1 AND user_id = $2`,
		ws.ID, aiActor(s).UserID).Scan(&requests, &in, &out); err != nil {
		t.Fatal(err)
	}
	if requests != 2 || in != 14 || out != 5 {
		t.Errorf("usage requests %d in %d out %d", requests, in, out)
	}
	var w struct {
		UsedThisMonth      int64
		EffectiveBudget    int64
		MonthlyTokenBudget int64
	}
	admin.ok(http.MethodGet, url("workspaces", ws.ID.String(), "ai"), nil, &w)
	if w.UsedThisMonth != 19 {
		t.Errorf("workspace state %+v", w)
	}

	// The instance budget stops the features with a clear problem and an alert.
	configureAI(t, admin, m, map[string]any{"monthlyTokenBudget": 19}).wantStatus(http.StatusOK)
	hits := m.hits.Load()
	_, err = s.app.AI.For(ctx, aiActor(s), ws.ID, ai.FeatureFilter)
	if !errors.Is(err, ai.ErrBudget) || !strings.Contains(err.Error(), "This workspace has used its AI budget for ") {
		t.Fatalf("%v", err)
	}
	if m.hits.Load() != hits {
		t.Error("a request was made over budget")
	}
	if n := s.count(`SELECT count(*) FROM deskdb.instance_alerts WHERE key = $1 AND cleared_at IS NULL`, ai.KeyAlertBudget); n != 1 {
		t.Errorf("%d budget alerts", n)
	}
	// A workspace budget lower than the instance's is the one that applies; raising both gives room again.
	configureAI(t, admin, m, map[string]any{"monthlyTokenBudget": 1000}).wantStatus(http.StatusOK)
	setWorkspaceAI(t, admin, ws.ID, true, 20).wantStatus(http.StatusOK)
	cl, err = s.app.AI.For(ctx, aiActor(s), ws.ID, ai.FeatureFilter)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cl.Chat(ctx, ai.ChatRequest{Messages: []ai.Message{{Role: "user", Content: "x"}}}); err != nil {
		t.Fatal(err) // the call that crosses the budget still gets its answer
	}
	if _, err := cl.Chat(ctx, ai.ChatRequest{Messages: []ai.Message{{Role: "user", Content: "x"}}}); !errors.Is(err, ai.ErrBudget) {
		t.Errorf("second call: %v", err)
	}
	admin.ok(http.MethodGet, url("workspaces", ws.ID.String(), "ai"), nil, &w)
	if w.EffectiveBudget != 20 || w.MonthlyTokenBudget != 20 {
		t.Errorf("workspace state %+v", w)
	}
}

func TestAIWorkspaceMustOptInAndMembersOnly(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	m := newFakeModel(t)
	configureAI(t, admin, m, nil).wantStatus(http.StatusOK)
	ctx := context.Background()

	if _, err := s.app.AI.For(ctx, aiActor(s), ws.ID, ai.FeatureFormula); !errors.Is(err, ai.ErrNotEnabled) {
		t.Errorf("not opted in: %v", err)
	}
	s.addAccount("stranger@example.org", "Sam")
	if _, err := s.app.AI.For(ctx, auth.Actor{UserID: userID(s, "stranger@example.org")}, ws.ID, ai.FeatureFormula); err == nil || errors.Is(err, ai.ErrNotEnabled) {
		t.Errorf("a stranger: %v", err)
	}
	if m.hits.Load() != 0 {
		t.Error("requests were made")
	}

	// Opting in and out, and a budget, are audited.
	setWorkspaceAI(t, admin, ws.ID, true, 500).wantStatus(http.StatusOK)
	setWorkspaceAI(t, admin, ws.ID, false, 500).wantStatus(http.StatusOK)
	for action, want := range map[audit.Action]int{audit.WorkspaceAIUpdate: 2, audit.WorkspaceAIBudgetUpdate: 1} {
		if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = $1 AND workspace_id = $2`, string(action), ws.ID); n != want {
			t.Errorf("%s recorded %d times, want %d", action, n, want)
		}
	}
	// Only an owner may.
	editor := s.member(ws.ID, "editor-ai@example.org", "Eve", authz.RoleEditor)
	setWorkspaceAI(t, editor, ws.ID, true, 0).wantStatus(http.StatusForbidden)
	editor.send(http.MethodGet, url("workspaces", ws.ID.String(), "ai"), nil).wantStatus(http.StatusOK)
}

// fakePersonal names the fields it was told are personal.
type fakePersonal map[uuid.UUID]bool

func (f fakePersonal) Personal(_ context.Context, ids []uuid.UUID) ([]uuid.UUID, error) {
	var out []uuid.UUID
	for _, id := range ids {
		if f[id] {
			out = append(out, id)
		}
	}
	return out, nil
}

func (fakePersonal) PersonalFieldsHiddenFrom(context.Context, auth.Actor, []uuid.UUID) ([]uuid.UUID, error) {
	return nil, nil
}

func TestAIRefusesPersonalFieldsUnlessTheWorkspaceAllowsThem(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	m := newFakeModel(t)
	configureAI(t, admin, m, nil).wantStatus(http.StatusOK)
	setWorkspaceAI(t, admin, ws.ID, true, 0).wantStatus(http.StatusOK)
	ctx := context.Background()
	personal, plain := uuid.New(), uuid.New()
	s.app.AI.SetPersonalFields(fakePersonal{personal: true})

	cl, err := s.app.AI.For(ctx, aiActor(s), ws.ID, ai.FeatureFilter)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cl.WithFields(ctx, plain); err != nil {
		t.Errorf("a plain field: %v", err)
	}
	if _, err := cl.WithFields(ctx, plain, personal); !errors.Is(err, ai.ErrPersonalData) {
		t.Errorf("a personal field: %v", err)
	}
	// The first account owns the workspace and is an admin: it is refused too.
	// With the workspace's switch on, it is allowed.
	if _, err := s.owner().Exec(ctx, `UPDATE deskdb.workspaces SET ai_personal_data = true WHERE id = $1`, ws.ID); err != nil {
		t.Fatal(err)
	}
	cl, err = s.app.AI.For(ctx, aiActor(s), ws.ID, ai.FeatureFilter)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cl.WithFields(ctx, personal); err != nil {
		t.Errorf("with the switch on: %v", err)
	}
}

// The AI endpoints join the role matrix.
func init() {
	sealedColumns = append(sealedColumns, "ai_secret.api_key")
	notSecrets["ai_usage.input_tokens"] = "a count of language model tokens"
	notSecrets["ai_usage.output_tokens"] = "a count of language model tokens"
	notSecrets["workspaces.ai_monthly_token_budget"] = "a number of language model tokens"
	roleCases = append(roleCases, aiRoleCases...)
	auditedBy["updateWorkspaceAI"] = audit.WorkspaceAIUpdate
	auditReadOnly = append(auditReadOnly, "getWorkspaceAI")
	auditedElsewhere[audit.WorkspaceAIBudgetUpdate] = "TestAIWorkspaceMustOptInAndMembersOnly"
	auditedElsewhere[audit.AdminAIKeyUpdate] = "TestAIPrivateEndpointNeedsConfirmationAndTheKeyStaysSecret"
}

var aiRoleCases = []roleCase{
	{"getWorkspaceAI", authz.ActionRead, send(http.MethodGet,
		func(f *roleFixture) string { return url("workspaces", f.ws.ID.String(), "ai") }, nil)},
	{"updateWorkspaceAI", authz.ActionSecurityManage, func(f *roleFixture, c *client) response {
		// Flip the switch, so that each success changes something and is audited.
		var cur struct{ Enabled bool }
		f.ada.ok(http.MethodGet, url("workspaces", f.ws.ID.String(), "ai"), nil, &cur)
		return c.send(http.MethodPut, url("workspaces", f.ws.ID.String(), "ai"),
			map[string]any{"enabled": !cur.Enabled, "monthlyTokenBudget": 0})
	}},
}
