package testutil

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// IdentityProvider is a local OpenID Connect provider for tests, which also
// answers like GitHub's OAuth 2 and REST API. Whoever comes to its
// authorization endpoint is signed in at once as the person set with SignIn,
// and sent back with a code. The code is redeemed once, only with the PKCE
// verifier that matches its challenge, and only by the registered client. As
// at a real provider, the browser is only sent back to an address registered
// with RegisterRedirect.
type IdentityProvider struct {
	URL          string
	ClientID     string
	ClientSecret string

	t   tb
	key *rsa.PrivateKey

	mu        sync.Mutex
	person    Person
	redirects []string
	codes     map[string]grant
	tokens    map[string]Person
	// Audience, when set, is put in ID tokens instead of the client ID.
	audience string
	// nonce, when set, is put in ID tokens instead of the one asked for.
	nonce string
}

// Person is who the provider signs in.
type Person struct {
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
	// GitHubID is the numeric id GitHub answers with.
	GitHubID int64
}

type grant struct {
	person      Person
	challenge   string
	nonce       string
	redirectURI string
}

// tb is the part of testing.TB the provider uses, so that a program other
// than a test can serve it too (see StartIdentityProvider).
type tb interface {
	Helper()
	Fatal(args ...any)
	Cleanup(func())
}

// NewIdentityProvider starts a provider that lives as long as the test.
func NewIdentityProvider(t testing.TB) *IdentityProvider {
	t.Helper()
	return newIdentityProvider(t, nil)
}

// StartIdentityProvider serves a provider at addr outside of a test, for the
// end-to-end checks in a browser (scripts/e2e.sh). It lives until the
// returned function is called.
func StartIdentityProvider(addr string) (*IdentityProvider, func(), error) {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, nil, err
	}
	r := &runner{}
	p := newIdentityProvider(r, l)
	return p, r.close, nil
}

// runner lets a program stand in for a test: failures stop it and cleanups
// run when it ends.
type runner struct{ cleanups []func() }

func (*runner) Helper()            {}
func (*runner) Fatal(a ...any)     { panic(fmt.Sprint(a...)) }
func (r *runner) Cleanup(f func()) { r.cleanups = append(r.cleanups, f) }
func (r *runner) close() {
	for _, f := range r.cleanups {
		f()
	}
}

func newIdentityProvider(t tb, l net.Listener) *IdentityProvider {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &IdentityProvider{
		ClientID: "deskdb-test", ClientSecret: "test-secret", t: t, key: key,
		codes: map[string]grant{}, tokens: map[string]Person{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("GET /jwks", p.jwks)
	mux.HandleFunc("GET /authorize", p.authorize)
	mux.HandleFunc("POST /token", p.token)
	// GitHub's names for the same endpoints.
	mux.HandleFunc("GET /login/oauth/authorize", p.authorize)
	mux.HandleFunc("POST /login/oauth/access_token", p.token)
	mux.HandleFunc("GET /api/v3/user", p.githubUser)
	mux.HandleFunc("GET /api/v3/user/emails", p.githubEmails)
	srv := httptest.NewUnstartedServer(mux)
	if l != nil {
		_ = srv.Listener.Close() // replaced by l; its error does not matter
		srv.Listener = l
	}
	srv.Start()
	t.Cleanup(srv.Close)
	p.URL = srv.URL
	return p
}

// SignIn sets who the provider signs in from now on.
func (p *IdentityProvider) SignIn(person Person) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.person = person
}

// RegisterRedirect allows the provider to send the browser back to uri, which
// has no query of its own.
func (p *IdentityProvider) RegisterRedirect(uri string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.redirects = append(p.redirects, uri)
}

// registeredRedirect returns the registered address equal to uri.
func (p *IdentityProvider) registeredRedirect(uri string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, registered := range p.redirects {
		if registered == uri {
			return registered, true
		}
	}
	return "", false
}

// AddressTokensTo makes ID tokens name another audience, as a token meant for
// another application would.
func (p *IdentityProvider) AddressTokensTo(audience string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.audience = audience
}

// UseNonce makes ID tokens carry another nonce than the one asked for, as a
// token taken from another sign-in would.
func (p *IdentityProvider) UseNonce(nonce string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.nonce = nonce
}

func (p *IdentityProvider) discovery(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]any{
		"issuer":                                p.URL,
		"authorization_endpoint":                p.URL + "/authorize",
		"token_endpoint":                        p.URL + "/token",
		"jwks_uri":                              p.URL + "/jwks",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"code_challenge_methods_supported":      []string{"S256"},
	})
}

func (p *IdentityProvider) jwks(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "test",
		"n": b64(p.key.N.Bytes()), "e": b64(big.NewInt(int64(p.key.E)).Bytes()),
	}}})
}

func (p *IdentityProvider) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("client_id") != p.ClientID || q.Get("state") == "" {
		http.Error(w, "bad authorization request", http.StatusBadRequest)
		return
	}
	redirect, ok := p.registeredRedirect(q.Get("redirect_uri"))
	if !ok {
		http.Error(w, "redirect_uri is not registered", http.StatusBadRequest)
		return
	}
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		http.Error(w, "PKCE is required", http.StatusBadRequest)
		return
	}
	code := b64(randomBytes(p.t, 16))
	p.mu.Lock()
	p.codes[code] = grant{person: p.person, challenge: q.Get("code_challenge"), nonce: q.Get("nonce"), redirectURI: redirect}
	p.mu.Unlock()
	values := url.Values{"code": {code}, "state": {q.Get("state")}}
	http.Redirect(w, r, redirect+"?"+values.Encode(), http.StatusFound)
}

func (p *IdentityProvider) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	id, secret, ok := r.BasicAuth()
	if !ok {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if id != p.ClientID || secret != p.ClientSecret {
		tokenError(w, "invalid_client")
		return
	}
	p.mu.Lock()
	g, found := p.codes[r.PostForm.Get("code")]
	delete(p.codes, r.PostForm.Get("code"))
	audience, nonce := p.audience, p.nonce
	p.mu.Unlock()
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if !found || g.redirectURI != r.PostForm.Get("redirect_uri") || b64(sum[:]) != g.challenge {
		tokenError(w, "invalid_grant")
		return
	}
	if audience == "" {
		audience = p.ClientID
	}
	if nonce == "" {
		nonce = g.nonce
	}
	access := b64(randomBytes(p.t, 16))
	p.mu.Lock()
	p.tokens[access] = g.person
	p.mu.Unlock()
	now := time.Now()
	writeJSON(w, map[string]any{
		"access_token": access, "token_type": "Bearer", "expires_in": 3600,
		"id_token": p.sign(map[string]any{
			"iss": p.URL, "sub": g.person.Subject, "aud": audience, "nonce": nonce,
			"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
			"email": g.person.Email, "email_verified": g.person.EmailVerified, "name": g.person.Name,
		}),
	})
}

// bearer returns the person an access token was issued for.
func (p *IdentityProvider) bearer(r *http.Request) (Person, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	person, ok := p.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	return person, ok
}

func (p *IdentityProvider) githubUser(w http.ResponseWriter, r *http.Request) {
	person, ok := p.bearer(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	writeJSON(w, map[string]any{"id": person.GitHubID, "login": person.Subject, "name": person.Name})
}

func (p *IdentityProvider) githubEmails(w http.ResponseWriter, r *http.Request) {
	person, ok := p.bearer(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	writeJSON(w, []map[string]any{
		{"email": "noreply-" + person.Subject + "@users.noreply.github.com", "primary": false, "verified": true},
		{"email": person.Email, "primary": true, "verified": person.EmailVerified},
	})
}

// sign makes an RS256 JSON Web Token.
func (p *IdentityProvider) sign(claims map[string]any) string {
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": "test"})
	payload, _ := json.Marshal(claims)
	input := b64(header) + "." + b64(payload)
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, p.key, crypto.SHA256, sum[:])
	if err != nil {
		p.t.Fatal(err)
	}
	return input + "." + b64(sig)
}

func tokenError(w http.ResponseWriter, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func randomBytes(t tb, n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}
