package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/outbound"
)

const testResource = "https://db.example.org/mcp"

func challengeOf(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

var verifier = strings.Repeat("v", 50)

func goodAuthorize() url.Values {
	return url.Values{
		"response_type": {"code"}, "client_id": {"https://app.example.com/client.json"},
		"redirect_uri": {"https://app.example.com/cb"}, "code_challenge": {challengeOf(verifier)},
		"code_challenge_method": {"S256"}, "resource": {testResource}, "state": {"xyz"}, "scope": {"read records"},
	}
}

func TestParseAuthorizeAcceptsAGoodRequest(t *testing.T) {
	p, err := parseAuthorize(goodAuthorize(), testResource)
	if err != nil {
		t.Fatalf("refused: %+v", err)
	}
	if p.State != "xyz" || !slices.Equal(p.Scopes, []string{"read", "records"}) || p.Resource != testResource {
		t.Fatalf("%+v", p)
	}
	// Upper-case scheme and host are the same resource (MCP authorization).
	q := goodAuthorize()
	q.Set("resource", "HTTPS://DB.Example.org:443/mcp")
	if _, err := parseAuthorize(q, testResource); err != nil {
		t.Fatalf("refused: %+v", err)
	}
}

func TestParseAuthorizeRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		change   func(url.Values)
		code     string
		redirect bool
	}{
		"no PKCE":                 {func(q url.Values) { q.Del("code_challenge") }, "invalid_request", true},
		"PKCE downgrade to plain": {func(q url.Values) { q.Set("code_challenge_method", "plain") }, "invalid_request", true},
		"PKCE method left out":    {func(q url.Values) { q.Del("code_challenge_method") }, "invalid_request", true},
		"short challenge":         {func(q url.Values) { q.Set("code_challenge", "abc") }, "invalid_request", true},
		"implicit grant":          {func(q url.Values) { q.Set("response_type", "token") }, "unsupported_response_type", true},
		"hybrid":                  {func(q url.Values) { q.Set("response_type", "code token") }, "unsupported_response_type", true},
		"fragment response mode":  {func(q url.Values) { q.Set("response_mode", "fragment") }, "invalid_request", true},
		"no resource":             {func(q url.Values) { q.Del("resource") }, "invalid_target", true},
		"another resource":        {func(q url.Values) { q.Set("resource", "https://evil.example/mcp") }, "invalid_target", true},
		"another path":            {func(q url.Values) { q.Set("resource", "https://db.example.org/api/v1") }, "invalid_target", true},
		"resource with fragment":  {func(q url.Values) { q.Set("resource", testResource+"#x") }, "invalid_target", true},
		"resource over http":      {func(q url.Values) { q.Set("resource", "http://db.example.org/mcp") }, "invalid_target", true},
		"request object":          {func(q url.Values) { q.Set("request", "eyJ") }, "request_not_supported", true},
		"long state":              {func(q url.Values) { q.Set("state", strings.Repeat("s", 2000)) }, "invalid_request", true},
		"no client":               {func(q url.Values) { q.Del("client_id") }, "invalid_request", false},
		"no redirect":             {func(q url.Values) { q.Del("redirect_uri") }, "invalid_request", false},
		"parameter twice":         {func(q url.Values) { q.Add("redirect_uri", "https://evil.example/cb") }, "invalid_request", false},
	} {
		q := goodAuthorize()
		tc.change(q)
		_, err := parseAuthorize(q, testResource)
		if err == nil || err.code != tc.code || err.redirect != tc.redirect {
			t.Errorf("%s: %+v, want %s (redirect %v)", name, err, tc.code, tc.redirect)
		}
	}
}

func TestScopesAreAnUpperBoundOfCapabilities(t *testing.T) {
	for in, want := range map[string][]string{
		"":                       scopesSupported,
		"offline_access openid":  scopesSupported,
		"read":                   {"read"},
		"records":                {"read", "records"},
		"manage read":            {"read"},
		"delete schema personal": {"read", "schema", "delete", "personal"},
	} {
		if got := parseScopes(in); !slices.Equal(got, want) {
			t.Errorf("%q: %v, want %v", in, got, want)
		}
	}
	if slices.Contains(scopesSupported, "manage") {
		t.Fatal("manage is offered")
	}
}

func TestRedirectURIsMatchExactlyExceptTheLoopbackPort(t *testing.T) {
	claudeCode := []string{"http://localhost/callback", "http://127.0.0.1/callback"}
	web := []string{"https://claude.ai/api/mcp/auth_callback"}
	for _, tc := range []struct {
		registered []string
		requested  string
		ok         bool
	}{
		{web, "https://claude.ai/api/mcp/auth_callback", true},
		{web, "https://claude.ai/api/mcp/auth_callback/", false},
		{web, "https://claude.ai/api/mcp/auth_callback?x=1", false},
		{web, "https://claude.ai/api/mcp/auth_callback#x", false},
		{web, "https://claude.ai.evil.example/api/mcp/auth_callback", false},
		{web, "https://CLAUDE.ai/api/mcp/auth_callback", false},
		{web, "https://claude.ai:8443/api/mcp/auth_callback", false},
		{web, "https://user@claude.ai/api/mcp/auth_callback", false},
		{web, "http://claude.ai/api/mcp/auth_callback", false},
		{claudeCode, "http://localhost:3118/callback", true},
		{claudeCode, "http://127.0.0.1:50000/callback", true},
		{claudeCode, "http://localhost/callback", true},
		{claudeCode, "http://localhost:3118/other", false},
		{claudeCode, "http://localhost:3118/callback?x=1", false},
		{claudeCode, "http://[::1]:3118/callback", false},
		{claudeCode, "https://localhost:3118/callback", false},
		{claudeCode, "http://localhost.evil.example:3118/callback", false},
		{claudeCode, "http://127.0.0.2:3118/callback", false},
		{[]string{"https://app.example.com/*"}, "https://app.example.com/x", false},
		{web, "", false},
		{web, "javascript:alert(1)", false},
	} {
		if got := redirectAllowed(tc.registered, tc.requested); got != tc.ok {
			t.Errorf("%v / %q: %v, want %v", tc.registered, tc.requested, got, tc.ok)
		}
	}
}

func TestRedirectURIsThatMayBeRegistered(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://claude.ai/api/mcp/auth_callback":               true,
		"https://chatgpt.com/connector_platform_oauth_redirect": true,
		"http://localhost/callback":                             true,
		"http://127.0.0.1:8080/cb":                              true,
		"http://[::1]/cb":                                       true,
		"http://app.example.com/cb":                             false,
		"https://app.example.com/cb#frag":                       false,
		"https://*.example.com/cb":                              false,
		"https://user:pw@app.example.com/cb":                    false,
		"com.example.app:/callback":                             false,
		"javascript:alert(1)":                                   false,
		"data:text/html,hi":                                     false,
		"/relative":                                             false,
		"https:///nohost":                                       false,
		"https://" + strings.Repeat("a", 2100) + ".example/":    false,
	} {
		if got := checkRedirectURI(raw) == nil; got != ok {
			t.Errorf("%.60q: %v, want %v", raw, got, ok)
		}
	}
}

func TestClientIDURLRules(t *testing.T) {
	issuer := "https://db.example.org"
	for raw, ok := range map[string]bool{
		"https://claude.ai/oauth/claude-code-client-metadata": true,
		"https://chatgpt.com/oauth/client.json":               true,
		"https://app.example.com":                             false,
		"https://app.example.com/":                            false,
		"http://app.example.com/client.json":                  false,
		"https://app.example.com/client.json?x=1":             false,
		"https://app.example.com/client.json#x":               false,
		"https://u@app.example.com/client.json":               false,
		"https://app.example.com/a/../client.json":            false,
		"https://app.example.com/a/./client.json":             false,
		"https://app.example.com/a/%2e%2e/client.json":        false,
		"https://app.example.com:22/client.json":              false,
		"https://db.example.org/client.json":                  false,
	} {
		if got := checkClientIDURL(raw, issuer) == nil; got != ok {
			t.Errorf("%q: %v, want %v", raw, got, ok)
		}
	}
}

func TestClientNamesAreShownAsPlainText(t *testing.T) {
	for in, want := range map[string]string{
		"Claude":                       "Claude",
		"  Claude \n\t Code ":          "Claude Code",
		"Pay\u202epal":                 "Paypal", // right-to-left override removed
		"Zero\u200bWidth":              "ZeroWidth",
		"Bell\x07":                     "Bell",
		strings.Repeat("x", 200):       strings.Repeat("x", 80),
		"<img src=https://evil/x.png>": "<img src=https://evil/x.png>", // text, escaped by the screen
	} {
		if got := cleanName(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestMetadataOfPublicClientsOnly(t *testing.T) {
	good := metadata{ClientName: "App", RedirectURIs: []string{"https://app.example.com/cb"}}
	if _, _, _, err := checkMetadata(good, nil); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		m   metadata
		raw map[string]bool
	}{
		"secret":            {good, map[string]bool{"client_secret": true}},
		"secret expiry":     {good, map[string]bool{"client_secret_expires_at": true}},
		"no redirect":       {metadata{ClientName: "App"}, nil},
		"bad redirect":      {metadata{RedirectURIs: []string{"http://app.example.com/cb"}}, nil},
		"basic auth":        {metadata{RedirectURIs: good.RedirectURIs, TokenEndpointAuthMethod: "client_secret_basic"}, nil},
		"methods w/o none":  {metadata{RedirectURIs: good.RedirectURIs, TokenEndpointAuthMethods: []string{"private_key_jwt"}}, nil},
		"shared secret too": {metadata{RedirectURIs: good.RedirectURIs, TokenEndpointAuthMethods: []string{"none", "client_secret_post"}}, nil},
		"implicit":          {metadata{RedirectURIs: good.RedirectURIs, GrantTypes: []string{"implicit"}}, nil},
		"password":          {metadata{RedirectURIs: good.RedirectURIs, GrantTypes: []string{"authorization_code", "password"}}, nil},
		"token response":    {metadata{RedirectURIs: good.RedirectURIs, ResponseTypes: []string{"token"}}, nil},
		"eleven redirects":  {metadata{RedirectURIs: slices.Repeat(good.RedirectURIs, 11)}, nil},
	} {
		rm := map[string]json.RawMessage{}
		for k := range tc.raw {
			rm[k] = json.RawMessage(`"x"`)
		}
		if _, _, _, err := checkMetadata(tc.m, rm); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// ChatGPT lists none and private_key_jwt: none is used.
	if _, _, _, err := checkMetadata(metadata{RedirectURIs: good.RedirectURIs, TokenEndpointAuthMethods: []string{"none", "private_key_jwt"}}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestCacheLifetimeOfADocument(t *testing.T) {
	for h, want := range map[string]time.Duration{
		"":                       minDocumentCache,
		"no-store":               minDocumentCache,
		"max-age=10":             minDocumentCache,
		"public, max-age=3600":   time.Hour,
		"max-age=9999999":        maxDocumentCache,
		"max-age=3600, no-cache": minDocumentCache,
	} {
		if got := cacheFor(h); got != want {
			t.Errorf("%q: %v, want %v", h, got, want)
		}
	}
}

func TestPKCE(t *testing.T) {
	if !pkceMatches(verifier, challengeOf(verifier)) {
		t.Fatal("the right verifier fails")
	}
	if pkceMatches(verifier+"x", challengeOf(verifier)) || pkceMatches(challengeOf(verifier), challengeOf(verifier)) {
		t.Fatal("a wrong verifier passes, or plain was accepted")
	}
}

func TestParseTokenRequest(t *testing.T) {
	good := url.Values{"grant_type": {"authorization_code"}, "code": {"c"}, "redirect_uri": {"https://a/cb"},
		"code_verifier": {verifier}, "client_id": {"x"}}
	if _, err := parseTokenRequest(good); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(url.Values){
		"password grant":     func(v url.Values) { v.Set("grant_type", "password") },
		"client credentials": func(v url.Values) { v.Set("grant_type", "client_credentials") },
		"implicit":           func(v url.Values) { v.Set("grant_type", "implicit") },
		"no verifier":        func(v url.Values) { v.Del("code_verifier") },
		"short verifier":     func(v url.Values) { v.Set("code_verifier", "abc") },
		"no client":          func(v url.Values) { v.Del("client_id") },
		"client secret":      func(v url.Values) { v.Set("client_secret", "s") },
		"code twice":         func(v url.Values) { v.Add("code", "d") },
		"no redirect":        func(v url.Values) { v.Del("redirect_uri") },
	} {
		v := url.Values{}
		for k, x := range good {
			v[k] = slices.Clone(x)
		}
		change(v)
		if _, err := parseTokenRequest(v); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The discovery documents hold only fields their RFCs (and the MCP
// authorization specification) define, and every one these require.
func TestDiscoveryDocumentsFollowTheirRFCs(t *testing.T) {
	s := New(Options{PublicOrigin: "https://db.example.org"})
	// RFC 8414 section 2, RFC 9207 section 3, the client ID metadata
	// document draft (section 5) and RFC 7009/8414 revocation fields.
	rfc8414 := []string{"issuer", "authorization_endpoint", "token_endpoint", "jwks_uri", "registration_endpoint",
		"scopes_supported", "response_types_supported", "response_modes_supported", "grant_types_supported",
		"token_endpoint_auth_methods_supported", "token_endpoint_auth_signing_alg_values_supported",
		"service_documentation", "ui_locales_supported", "op_policy_uri", "op_tos_uri", "revocation_endpoint",
		"revocation_endpoint_auth_methods_supported", "revocation_endpoint_auth_signing_alg_values_supported",
		"introspection_endpoint", "introspection_endpoint_auth_methods_supported",
		"introspection_endpoint_auth_signing_alg_values_supported", "code_challenge_methods_supported",
		"authorization_response_iss_parameter_supported", "client_id_metadata_document_supported"}
	as := s.asMetadata()
	for k := range as {
		if !slices.Contains(rfc8414, k) {
			t.Errorf("authorization server metadata has %q, which no RFC defines", k)
		}
	}
	for _, k := range []string{"issuer", "authorization_endpoint", "token_endpoint", "response_types_supported"} {
		if _, ok := as[k]; !ok {
			t.Errorf("authorization server metadata lacks the required %q", k)
		}
	}
	if as["issuer"] != "https://db.example.org" || !slices.Equal(as["code_challenge_methods_supported"].([]string), []string{"S256"}) ||
		!slices.Equal(as["token_endpoint_auth_methods_supported"].([]string), []string{"none"}) ||
		as["authorization_response_iss_parameter_supported"] != true || as["client_id_metadata_document_supported"] != true {
		t.Errorf("%v", as)
	}
	if gt := as["grant_types_supported"].([]string); slices.Contains(gt, "implicit") || slices.Contains(gt, "password") {
		t.Errorf("grant types %v", gt)
	}
	// RFC 9728 section 2.
	rfc9728 := []string{"resource", "authorization_servers", "jwks_uri", "scopes_supported", "bearer_methods_supported",
		"resource_signing_alg_values_supported", "resource_name", "resource_documentation", "resource_policy_uri",
		"resource_tos_uri", "tls_client_certificate_bound_access_tokens", "authorization_details_types_supported",
		"dpop_signing_alg_values_supported", "dpop_bound_access_tokens_required"}
	pr := s.prMetadata()
	for k := range pr {
		if !slices.Contains(rfc9728, k) {
			t.Errorf("protected resource metadata has %q, which RFC 9728 does not define", k)
		}
	}
	if pr["resource"] != testResource || !slices.Equal(pr["authorization_servers"].([]string), []string{"https://db.example.org"}) {
		t.Errorf("%v", pr)
	}
}

func TestTheIssuerIsInEveryRedirect(t *testing.T) {
	s := New(Options{PublicOrigin: "https://db.example.org"})
	got := s.errorRedirect("https://app.example.com/cb?keep=1", "st", "access_denied", "no")
	u, _ := url.Parse(got)
	q := u.Query()
	if u.Host != "app.example.com" || q.Get("iss") != "https://db.example.org" || q.Get("state") != "st" ||
		q.Get("error") != "access_denied" || q.Get("keep") != "1" {
		t.Fatalf("%s", got)
	}
}

// ------------------------------------------------- metadata document fetch

func docServer(t *testing.T, h http.HandlerFunc) (*httptest.Server, *Server) {
	t.Helper()
	ts := httptest.NewTLSServer(h)
	t.Cleanup(ts.Close)
	return ts, New(Options{PublicOrigin: "https://db.example.org", Fetch: ts.Client()})
}

func TestADocumentIsFetchedAndValidated(t *testing.T) {
	var ts *httptest.Server
	ts, s := docServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Errorf("credentials sent")
		}
		w.Header().Set("Cache-Control", "max-age=3600")
		_, _ = w.Write([]byte(`{"client_id":"` + ts.URL + `/client.json","client_name":"Test App",
			"redirect_uris":["https://app.example.com/cb"],"token_endpoint_auth_method":"none"}`))
	})
	_, name, _, redirects, ttl, err := s.fetchDocument(context.Background(), ts.URL+"/client.json")
	if err != nil || name != "Test App" || len(redirects) != 1 || ttl != time.Hour {
		t.Fatalf("%v %q %v %v", err, name, redirects, ttl)
	}
}

func TestDocumentRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		h         http.HandlerFunc
		transient bool
	}{
		"client_id of another URL": {func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"client_id":"https://other.example/c.json","client_name":"x","redirect_uris":["https://a.example/cb"]}`))
		}, false},
		"too large": {func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"client_name":"` + strings.Repeat("x", 6000) + `"}`))
		}, false},
		"redirect": {func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/client.json" {
				http.Redirect(w, r, "/elsewhere.json", http.StatusFound)
				return
			}
			_, _ = w.Write([]byte(`{"client_id":"https://` + r.Host + `/elsewhere.json","client_name":"x","redirect_uris":["https://a.example/cb"]}`))
		}, false},
		"not JSON":     {func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`<html>`)) }, false},
		"not found":    {func(w http.ResponseWriter, _ *http.Request) { http.NotFound(w, nil) }, false},
		"server error": {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }, true},
	} {
		srv := httptest.NewTLSServer(tc.h)
		s := New(Options{PublicOrigin: "https://db.example.org", Fetch: srv.Client()})
		_, _, _, _, _, err := s.fetchDocument(context.Background(), srv.URL+"/client.json")
		var fe *fetchError
		if !errors.As(err, &fe) || fe.transient != tc.transient {
			t.Errorf("%s: %v", name, err)
		}
		srv.Close()
	}
}

// A slow document server (slow loris) costs at most the fetch time limit.
func TestASlowDocumentServerIsCutOff(t *testing.T) {
	release := make(chan struct{})
	ts, s := docServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"client_id":`))
		w.(http.Flusher).Flush()
		<-release
	})
	defer close(release)
	start := time.Now()
	_, _, _, _, _, err := s.fetchDocument(context.Background(), ts.URL+"/client.json")
	if err == nil || time.Since(start) > FetchTimeout+time.Second {
		t.Fatalf("%v after %v", err, time.Since(start))
	}
}

// The real client of the app refuses private, loopback and metadata
// addresses before connecting: the document fetch is no SSRF.
func TestTheGuardedClientRefusesPrivateAddresses(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("the private server was reached")
	}))
	defer ts.Close()
	s := New(Options{PublicOrigin: "https://db.example.org", Fetch: outbound.New(outbound.Config{Timeout: FetchTimeout})})
	for _, target := range []string{
		ts.URL + "/client.json",
		"https://169.254.169.254/latest/client.json",
		"https://10.0.0.1/client.json",
		"https://[::1]/client.json",
		"https://localhost/client.json",
	} {
		_, _, _, _, _, err := s.fetchDocument(context.Background(), target)
		var fe *fetchError
		if !errors.As(err, &fe) || fe.transient {
			t.Errorf("%s: %v", target, err)
		}
	}
}

func TestRateLimitKeysCountIPv6ByItsNetwork(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.7":          "203.0.113.7",
		"::ffff:203.0.113.7":   "203.0.113.7",
		"2001:db8:1:2:3:4:5:6": "2001:db8:1:2::/64",
		"2001:db8:1:2:ffff::1": "2001:db8:1:2::/64",
		"2001:db8:1:3::1":      "2001:db8:1:3::/64",
		"fe80::1%eth0":         "fe80::/64",
		"unknown":              "unknown",
	} {
		if got := limitKey(in); got != want {
			t.Errorf("limitKey(%q) = %q, want %q", in, got, want)
		}
	}
}

// OA5: a failed fetch is answered from memory for a minute.
func TestAFailedFetchIsRememberedForAMinute(t *testing.T) {
	var hits atomic.Int32
	ts, s := docServer(t, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		http.NotFound(w, nil)
	})
	now := time.Now()
	s.guard.now = func() time.Time { return now }
	for range 3 {
		_, _, _, _, _, err := s.fetchRemembered(context.Background(), ts.URL+"/client.json")
		var fe *fetchError
		if !errors.As(err, &fe) || !strings.Contains(fe.reason, "404") {
			t.Fatalf("%v", err)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("%d fetches within a minute", hits.Load())
	}
	// Another address of the same host is its own.
	if _, _, _, _, _, err := s.fetchRemembered(context.Background(), ts.URL+"/other.json"); err == nil || hits.Load() != 2 {
		t.Fatalf("%v after %d fetches", err, hits.Load())
	}
	now = now.Add(failedFetchTTL + time.Second)
	_, _, _, _, _, _ = s.fetchRemembered(context.Background(), ts.URL+"/client.json")
	if hits.Load() != 3 {
		t.Fatalf("%d fetches after the minute", hits.Load())
	}
}

// OA5: one fetch per document host at a time, so a slow host holds one of
// the shared slots at most. Waiting for the host is not remembered as a
// failure of the address.
func TestOneFetchPerHostAtATime(t *testing.T) {
	release := make(chan struct{})
	var inFlight, most atomic.Int32
	var ts *httptest.Server
	ts, s := docServer(t, func(w http.ResponseWriter, r *http.Request) {
		n := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			m := most.Load()
			if n <= m || most.CompareAndSwap(m, n) {
				break
			}
		}
		if r.URL.Path == "/slow.json" {
			<-release
		}
		_, _ = w.Write([]byte(`{"client_id":"` + ts.URL + r.URL.Path + `","client_name":"x","redirect_uris":["https://a.example/cb"]}`))
	})
	done := make(chan error, 1)
	go func() {
		_, _, _, _, _, err := s.fetchRemembered(context.Background(), ts.URL+"/slow.json")
		done <- err
	}()
	for inFlight.Load() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, _, _, _, _, err := s.fetchRemembered(ctx, ts.URL+"/fast.json")
	var fe *fetchError
	if !errors.As(err, &fe) || fe.reason != "busy" {
		t.Fatalf("a second fetch from a busy host: %v", err)
	}
	if len(s.fetching) != 1 {
		t.Fatalf("%d shared slots held by one host", len(s.fetching))
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, _, err := s.fetchRemembered(context.Background(), ts.URL+"/fast.json"); err != nil {
		t.Fatalf("busy was remembered: %v", err)
	}
	if most.Load() != 1 {
		t.Fatalf("%d fetches of one host at once", most.Load())
	}
	s.guard.mu.Lock()
	defer s.guard.mu.Unlock()
	if len(s.guard.hosts) != 0 {
		t.Fatalf("host slots left: %v", s.guard.hosts)
	}
}
