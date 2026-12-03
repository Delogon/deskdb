package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"golang.org/x/oauth2"

	"github.com/Delogon/deskdb/internal/kernel"
)

// githubProvider signs in through GitHub's OAuth 2. GitHub issues no ID token,
// so the identity is read from its API with the access token: the numeric
// user id, which never changes, and the primary email when GitHub has
// verified it. The state and the PKCE verifier protect the exchange; there is
// no nonce, because there is no ID token to carry one.
type githubProvider struct {
	cfg   kernel.SSOProvider
	oauth *oauth2.Config
	http  *http.Client
}

func (p *githubProvider) authURL(_ context.Context, state, _, verifier string) (string, error) {
	return p.oauth.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier),
		oauth2.SetAuthURLParam("allow_signup", "false")), nil
}

func (p *githubProvider) exchange(ctx context.Context, code, _, verifier string) (ssoIdentity, error) {
	token, err := p.oauth.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return ssoIdentity{}, fmt.Errorf("exchange code: %w", err)
	}
	var user struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Name  string `json:"name"`
	}
	if err := p.get(ctx, token, "/user", &user); err != nil {
		return ssoIdentity{}, err
	}
	if user.ID <= 0 {
		return ssoIdentity{}, errors.New("GitHub returned no user id")
	}
	var emails []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	if err := p.get(ctx, token, "/user/emails", &emails); err != nil {
		return ssoIdentity{}, err
	}
	id := ssoIdentity{Issuer: p.cfg.Issuer, Subject: strconv.FormatInt(user.ID, 10), Name: user.Name}
	if id.Name == "" {
		id.Name = user.Login
	}
	for _, e := range emails {
		if e.Primary {
			id.Email, id.EmailVerified = e.Email, e.Verified
		}
	}
	return id, nil
}

// get reads one API resource.
func (p *githubProvider) get(ctx context.Context, token *oauth2.Token, path string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.cfg.APIURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	token.SetAuthHeader(req)
	res, err := p.http.Do(req)
	if err != nil {
		return fmt.Errorf("GitHub %s: %w", path, err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub %s: status %d", path, res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(into); err != nil {
		return fmt.Errorf("GitHub %s: %w", path, err)
	}
	return nil
}
