package oauth

import (
	"encoding/json"
	"net/url"
	"slices"
	"testing"
)

// The authorization parameters are anyone's input: nothing panics, and what
// is accepted is an S256 code flow for this instance's /mcp.
func FuzzParseAuthorize(f *testing.F) {
	f.Add(goodAuthorize().Encode())
	f.Add("response_type=code&client_id=x&redirect_uri=y&code_challenge_method=plain")
	f.Add("resource=%00&scope=read%20manage&state=" + "x")
	f.Fuzz(func(t *testing.T, raw string) {
		q, err := url.ParseQuery(raw)
		if err != nil {
			return
		}
		p, perr := parseAuthorize(q, testResource)
		if perr != nil {
			return
		}
		if q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" ||
			!pkceValue.MatchString(p.CodeChallenge) || p.Resource != testResource || p.ClientID == "" ||
			p.RedirectURI == "" || len(p.State) > maxState || slices.Contains(p.Scopes, "manage") || p.Scopes[0] != "read" {
			t.Fatalf("accepted %q as %+v", raw, p)
		}
	})
}

// The token parameters: nothing panics; an accepted request has a known
// grant, a client id and, for a code, a well-formed verifier.
func FuzzParseTokenRequest(f *testing.F) {
	f.Add("grant_type=authorization_code&code=c&redirect_uri=https%3A%2F%2Fa%2Fcb&code_verifier=" + verifier + "&client_id=x")
	f.Add("grant_type=refresh_token&refresh_token=dsr_x&client_id=x")
	f.Add("grant_type=password&username=a&password=b")
	f.Fuzz(func(t *testing.T, raw string) {
		form, err := url.ParseQuery(raw)
		if err != nil {
			return
		}
		r, oe := parseTokenRequest(form)
		if oe != nil {
			return
		}
		if r.ClientID == "" || form.Get("client_secret") != "" {
			t.Fatalf("accepted %q", raw)
		}
		switch r.GrantType {
		case "authorization_code":
			if !pkceValue.MatchString(r.CodeVerifier) || r.Code == "" || r.RedirectURI == "" {
				t.Fatalf("accepted %q", raw)
			}
		case "refresh_token":
			if r.RefreshToken == "" {
				t.Fatalf("accepted %q", raw)
			}
		default:
			t.Fatalf("accepted grant %q", r.GrantType)
		}
	})
}

// Redirect matching: an accepted redirect URI is a registered one, or the
// same loopback URI on another port.
func FuzzRedirectAllowed(f *testing.F) {
	f.Add("https://claude.ai/api/mcp/auth_callback", "https://claude.ai/api/mcp/auth_callback")
	f.Add("http://localhost/callback", "http://localhost:1234/callback")
	f.Add("http://127.0.0.1/cb", "http://127.0.0.1:1/cb?x")
	f.Fuzz(func(t *testing.T, registered, requested string) {
		if !redirectAllowed([]string{registered}, requested) {
			return
		}
		if checkRedirectURI(requested) != nil {
			t.Fatalf("accepted an invalid %q", requested)
		}
		if registered == requested {
			return
		}
		reg, err1 := url.Parse(registered)
		req, err2 := url.Parse(requested)
		if err1 != nil || err2 != nil || req.Scheme != "http" || !isLoopbackHost(req.Hostname()) ||
			reg.Hostname() != req.Hostname() || reg.EscapedPath() != req.EscapedPath() || reg.RawQuery != req.RawQuery {
			t.Fatalf("%q accepted for %q", requested, registered)
		}
	})
}

// Client metadata from anyone: nothing panics, and what is accepted has
// valid redirect URIs and a name that is plain text.
func FuzzCheckMetadata(f *testing.F) {
	f.Add(`{"client_name":"App","redirect_uris":["https://a.example/cb"]}`)
	f.Add("{\"client_name\":\"A\u202eB\",\"redirect_uris\":[\"http://localhost/cb\"],\"client_secret\":\"x\"}")
	f.Fuzz(func(t *testing.T, doc string) {
		var raw map[string]json.RawMessage
		var m metadata
		if json.Unmarshal([]byte(doc), &raw) != nil || json.Unmarshal([]byte(doc), &m) != nil {
			return
		}
		name, _, redirects, err := checkMetadata(m, raw)
		if err != nil {
			return
		}
		if name != cleanName(name) || len(redirects) == 0 {
			t.Fatalf("accepted %q", doc)
		}
		for _, r := range redirects {
			if checkRedirectURI(r) != nil {
				t.Fatalf("accepted redirect %q", r)
			}
		}
	})
}
