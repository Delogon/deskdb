package testutil

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestTheProviderRedirectsOnlyToRegisteredAddresses(t *testing.T) {
	const callback = "http://localhost:5173/api/v1/auth/sso/oidc/callback"
	idp := NewIdentityProvider(t)
	idp.RegisterRedirect(callback)
	browser := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	for redirect, want := range map[string]int{
		callback:                        http.StatusFound,
		callback + "/more":              http.StatusBadRequest,
		"https://evil.example/callback": http.StatusBadRequest,
		"":                              http.StatusBadRequest,
	} {
		q := url.Values{
			"client_id": {idp.ClientID}, "state": {"s&t"}, "redirect_uri": {redirect},
			"code_challenge": {"c"}, "code_challenge_method": {"S256"},
		}
		resp, err := browser.Get(idp.URL + "/authorize?" + q.Encode())
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("redirect_uri %q: status %d, want %d", redirect, resp.StatusCode, want)
		}
		if want != http.StatusFound {
			continue
		}
		loc, err := resp.Location()
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(loc.String(), callback+"?") || loc.Query().Get("state") != "s&t" || loc.Query().Get("code") == "" {
			t.Errorf("sent back to %s", loc)
		}
	}
}
