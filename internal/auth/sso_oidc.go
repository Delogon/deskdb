package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/Delogon/deskdb/internal/kernel"
)

// oidcProvider signs in through OpenID Connect. The ID token must be signed
// by the issuer, addressed to this client, unexpired, and carry the nonce of
// this sign-in; the code exchange carries the PKCE verifier.
type oidcProvider struct {
	cfg   kernel.SSOProvider
	oauth *oauth2.Config
	http  *http.Client

	// Discovery happens at first use, so a provider that is down does not
	// stop the server from starting. A failure is tried again next time.
	mu       sync.Mutex
	verifier *oidc.IDTokenVerifier
}

// discover reads the provider's configuration once it can.
func (p *oidcProvider) discover(ctx context.Context) (*oidc.IDTokenVerifier, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.verifier != nil {
		return p.verifier, nil
	}
	ctx = oidc.ClientContext(ctx, p.http)
	if p.cfg.MultiTenant {
		// Microsoft's shared endpoints publish an issuer for whichever
		// tenant signs the token. The token's issuer is checked against its
		// tenant in tenantIssuer instead.
		ctx = oidc.InsecureIssuerURLContext(ctx, discoveredMultiTenantIssuer(p.cfg.Issuer))
	}
	provider, err := oidc.NewProvider(ctx, p.cfg.Issuer)
	if err != nil {
		return nil, err
	}
	p.oauth.Endpoint = provider.Endpoint()
	p.verifier = provider.VerifierContext(oidc.ClientContext(context.Background(), p.http), &oidc.Config{
		ClientID:        p.cfg.ClientID,
		SkipIssuerCheck: p.cfg.MultiTenant,
	})
	return p.verifier, nil
}

func (p *oidcProvider) authURL(ctx context.Context, state, nonce, verifier string) (string, error) {
	if _, err := p.discover(ctx); err != nil {
		return "", err
	}
	return p.oauth.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier), oidc.Nonce(nonce)), nil
}

// oidcClaims are the claims read from an ID token.
type oidcClaims struct {
	Email string `json:"email"`
	// EmailVerified is a bool at most providers and a string at some.
	EmailVerified flexBool `json:"email_verified"`
	// Microsoft Entra marks an email the tenant has verified with the
	// optional claim xms_edov, and sends no email_verified.
	DomainVerified flexBool `json:"xms_edov"`
	Name           string   `json:"name"`
	TenantID       string   `json:"tid"`
}

func (p *oidcProvider) exchange(ctx context.Context, code, nonce, verifier string) (ssoIdentity, error) {
	idVerifier, err := p.discover(ctx)
	if err != nil {
		return ssoIdentity{}, err
	}
	token, err := p.oauth.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return ssoIdentity{}, fmt.Errorf("exchange code: %w", err)
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok || raw == "" {
		return ssoIdentity{}, errors.New("no ID token in the token response")
	}
	idToken, err := idVerifier.Verify(ctx, raw)
	if err != nil {
		return ssoIdentity{}, fmt.Errorf("verify ID token: %w", err)
	}
	if idToken.Nonce == "" || idToken.Nonce != nonce {
		return ssoIdentity{}, errors.New("the ID token does not carry this sign-in's nonce")
	}
	var claims oidcClaims
	if err := idToken.Claims(&claims); err != nil {
		return ssoIdentity{}, fmt.Errorf("read ID token claims: %w", err)
	}
	if p.cfg.MultiTenant {
		if err := checkTenantIssuer(p.cfg.Issuer, idToken.Issuer, claims.TenantID); err != nil {
			return ssoIdentity{}, err
		}
	}
	return ssoIdentity{
		Issuer:        idToken.Issuer,
		Subject:       idToken.Subject,
		Email:         strings.TrimSpace(claims.Email),
		EmailVerified: bool(claims.EmailVerified) || bool(claims.DomainVerified),
		Name:          claims.Name,
	}, nil
}

// discoveredMultiTenantIssuer is the issuer Microsoft's shared endpoints
// publish in their discovery document.
func discoveredMultiTenantIssuer(issuer string) string {
	base, tenant := splitTenant(issuer)
	if tenant == "consumers" {
		return base + "/" + kernel.MicrosoftConsumerTenant + "/v2.0"
	}
	return base + "/{tenantid}/v2.0"
}

// checkTenantIssuer accepts a token from a shared endpoint only when its
// issuer is the one of the tenant that signed it, and that tenant is one the
// endpoint serves.
func checkTenantIssuer(configured, issuer, tenant string) error {
	base, kind := splitTenant(configured)
	if tenant == "" || issuer != base+"/"+tenant+"/v2.0" {
		return fmt.Errorf("issuer %q does not belong to tenant %q", issuer, tenant)
	}
	switch {
	case kind == "consumers" && tenant != kernel.MicrosoftConsumerTenant:
		return errors.New("a work account signed in where only personal accounts are allowed")
	case kind == "organizations" && tenant == kernel.MicrosoftConsumerTenant:
		return errors.New("a personal account signed in where only work accounts are allowed")
	}
	return nil
}

// splitTenant splits https://host/{tenant}/v2.0 into https://host and tenant.
func splitTenant(issuer string) (base, tenant string) {
	trimmed := strings.TrimSuffix(issuer, "/v2.0")
	i := strings.LastIndex(trimmed, "/")
	if i < 0 {
		return trimmed, ""
	}
	return trimmed[:i], trimmed[i+1:]
}

// flexBool reads true, "true", 1 or "1" as true.
type flexBool bool

func (b *flexBool) UnmarshalJSON(data []byte) error {
	switch strings.Trim(string(data), `"`) {
	case "true", "1":
		*b = true
	default:
		*b = false
	}
	return nil
}
