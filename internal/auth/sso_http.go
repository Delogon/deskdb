package auth

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// ssoCookie holds the state of a sign-in at a provider, so that only the
// browser that started it can finish it.
const ssoCookie = "deskdb_sso"

// registerSSO mounts the single sign-on endpoints.
func (s *Service) registerSSO(srv *httpx.Server) {
	prefix := httpx.APIPrefix

	httpx.Register(srv,
		httpx.Operation(http.MethodGet, prefix+"/auth/providers", "listSignInOptions", "List the ways to sign in"),
		s.signInOptions)

	start := httpx.Operation(http.MethodGet, prefix+"/auth/sso/{provider}/start", "startSingleSignOn",
		"Send the browser to an identity provider to sign in")
	start.DefaultStatus = http.StatusFound
	start.Description = "A browser navigates here. The answer is a redirect, also when the provider cannot be reached: " +
		"then to the sign-in page with an error code."
	httpx.Register(srv, start, s.startSSO)

	callback := httpx.Operation(http.MethodGet, prefix+"/auth/sso/{provider}/callback", "finishSingleSignOn",
		"Return from an identity provider")
	callback.DefaultStatus = http.StatusFound
	callback.Description = "The provider sends the browser here. The answer is a redirect into the app, with a session " +
		"cookie on success or an `error` code on the sign-in page otherwise."
	httpx.Register(srv, callback, s.finishSSO)

	httpx.Register(srv,
		httpx.Operation(http.MethodPost, prefix+"/auth/proxy/sign-in", "signInThroughProxy",
			"Sign in as the person the trusted reverse proxy names"),
		s.proxySignIn)

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, prefix+"/auth/identities", "listIdentities",
			"List the caller's ways to sign in"),
		SessionOnly(s.listIdentities))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPost, prefix+"/auth/identities/{provider}", "linkIdentity",
			"Start linking an identity provider to the caller's account"),
		SessionOnly(s.linkStart))

	unlink := httpx.ProtectedOperation(http.MethodDelete, prefix+"/auth/identities/{id}", "unlinkIdentity",
		"Unlink an identity from the caller's account")
	unlink.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, unlink, SessionOnly(s.unlink))
}

type signInOptionsOutput struct {
	Body api.SignInOptions
}

func (s *Service) signInOptions(ctx context.Context, _ *Empty) (*signInOptionsOutput, error) {
	_, proxy := proxyFrom(ctx)
	return &signInOptionsOutput{Body: api.SignInOptions{Providers: s.signInProviders(), Proxy: proxy}}, nil
}

type providerPath struct {
	Provider string `path:"provider" maxLength:"20" doc:"oidc, google, microsoft or github."`
}

// redirectOutput sends the browser elsewhere.
type redirectOutput struct {
	Status    int
	Location  string   `header:"Location"`
	SetCookie []string `header:"Set-Cookie"`
}

// redirect answers with a redirect into the web app.
func (s *Service) redirect(path string, query url.Values, cookies ...string) *redirectOutput {
	target := s.cfg.PublicOrigin + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	return &redirectOutput{Status: http.StatusFound, Location: target, SetCookie: cookies}
}

// stateCookie carries the sign-in state, or removes it when state is "".
func (s *Service) stateCookie(state string) string {
	c := &http.Cookie{
		Name: ssoCookie, Value: state, Path: httpx.APIPrefix + "/auth/sso/",
		HttpOnly: true, Secure: s.cfg.SecureCookies,
		// Lax, because the provider sends the browser back with a top-level
		// navigation from its own site.
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(ssoStateTTL.Seconds()),
	}
	if state == "" {
		c.MaxAge, c.Expires = -1, time.Unix(1, 0).UTC()
	}
	return c.String()
}

// ssoCode is the refusal code of an error, for the web app's message.
func ssoCode(err error) string {
	var refused *SSOError
	if errors.As(err, &refused) {
		return refused.Code
	}
	if kernel.AsNotFound(err) {
		return "unknown_provider"
	}
	return "failed"
}

func (s *Service) startSSO(ctx context.Context, in *providerPath) (*redirectOutput, error) {
	client := clientFrom(ctx)
	if ok, _ := s.perAddress.Allow("ip:" + client.IP); !ok {
		return s.redirect("/sign-in", url.Values{"error": {"rate_limited"}}), nil
	}
	target, state, err := s.StartSSO(ctx, in.Provider, nil, nil)
	if err != nil {
		return s.redirect("/sign-in", url.Values{"error": {ssoCode(err)}}), nil
	}
	return &redirectOutput{Status: http.StatusFound, Location: target, SetCookie: []string{s.stateCookie(state)}}, nil
}

type callbackInput struct {
	Provider         string `path:"provider" maxLength:"20"`
	Code             string `query:"code" maxLength:"2048"`
	State            string `query:"state" maxLength:"200"`
	Error            string `query:"error" maxLength:"200"`
	ErrorDescription string `query:"error_description" maxLength:"2000"`
	Cookie           string `cookie:"deskdb_sso"`
}

func (s *Service) finishSSO(ctx context.Context, in *callbackInput) (*redirectOutput, error) {
	client := clientFrom(ctx)
	var current *Actor
	if actor, ok := ActorFrom(ctx); ok {
		current = &actor
	}
	result, err := s.FinishSSO(ctx, SSOCallback{
		Provider: in.Provider, State: in.State, CookieState: in.Cookie, Code: in.Code, Error: in.Error,
	}, current, client)
	clear := s.stateCookie("")
	switch {
	case err != nil && current != nil:
		return s.redirect("/", url.Values{"account": {"identities"}, "error": {ssoCode(err)}}, clear), nil
	case err != nil:
		return s.redirect("/sign-in", url.Values{"error": {ssoCode(err)}}, clear), nil
	case result.Linked:
		return s.redirect("/", url.Values{"account": {"identities"}, "linked": {s.providerName(in.Provider)}}, clear), nil
	case result.Pending != nil:
		return s.redirect("/sign-in", url.Values{"step": {"second-factor"}}, clear,
			s.mfaCookieHeader(result.Pending.Token)), nil
	}
	return s.redirect("/", result.Invitation.query(), clear,
		s.cookieHeader(result.Session.Token, int(s.cfg.SessionIdle.Seconds()))), nil
}

func (s *Service) proxySignIn(ctx context.Context, _ *Empty) (*signInOutput, error) {
	outcome, err := s.ProxySignIn(ctx, clientFrom(ctx))
	if err != nil {
		var refused *SSOError
		if errors.As(err, &refused) {
			return nil, httpx.Err(ssoProblem(refused))
		}
		return nil, httpx.Err(err)
	}
	return s.signInAnswer(ctx, outcome)
}

type identitiesOutput struct {
	Body api.AccountIdentities
}

func (s *Service) listIdentities(ctx context.Context, _ *Empty, actor Actor) (*identitiesOutput, error) {
	out, err := s.Identities(ctx, actor.UserID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &identitiesOutput{Body: out}, nil
}

type linkStartOutput struct {
	SetCookie string `header:"Set-Cookie"`
	Body      api.LinkStart
}

func (s *Service) linkStart(ctx context.Context, in *providerPath, actor Actor) (*linkStartOutput, error) {
	if err := requireRecent(actor); err != nil {
		return nil, httpx.Err(err)
	}
	target, state, err := s.StartSSO(ctx, in.Provider, &actor.UserID, nil)
	if err != nil {
		var refused *SSOError
		if errors.As(err, &refused) {
			return nil, httpx.Err(ssoProblem(refused))
		}
		return nil, httpx.Err(err)
	}
	return &linkStartOutput{SetCookie: s.stateCookie(state), Body: api.LinkStart{RedirectURL: target}}, nil
}

type unlinkInput struct {
	ID uuid.UUID `path:"id"`
}

func (s *Service) unlink(ctx context.Context, in *unlinkInput, actor Actor) (*httpx.NoContent, error) {
	if err := s.Unlink(ctx, actor, in.ID, clientFrom(ctx)); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

// ssoProblem turns a refusal into an error the JSON API answers with.
func ssoProblem(e *SSOError) error {
	switch e.Code {
	case ssoUnverifiedEmail:
		return kernel.Rejected("The provider did not confirm a verified email address for this identity.")
	case ssoLinkRequired:
		return kernel.Conflict("An account with this email already exists. Sign in another way, then link this identity in your account settings.")
	case ssoRegistrationClosed:
		return kernel.Rejected("No account belongs to this identity, and new accounts are not open to it.")
	case ssoInvitationInvalid:
		return kernel.Rejected("The invitation does not admit this identity. It may have expired or have been sent to another email address.")
	case ssoIdentityInUse:
		return kernel.Conflict("This identity is already linked to another account.")
	case ssoDisabled:
		return kernel.Rejected("This account is disabled.")
	case ssoUnavailable:
		return huma.Error503ServiceUnavailable("The sign-in provider cannot be reached. Try again later.")
	}
	return kernel.Rejected("Sign-in did not complete. Try again.")
}
