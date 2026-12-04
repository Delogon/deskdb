package auth

import (
	"context"
	"net/http"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Register mounts the identity endpoints.
func (s *Service) Register(srv *httpx.Server) {
	prefix := httpx.APIPrefix

	httpx.Register(srv,
		httpx.Operation(http.MethodGet, prefix+"/setup", "getSetupStatus", "Report whether initial setup is needed"),
		s.setupStatus)

	httpx.Register(srv,
		httpx.Operation(http.MethodPost, prefix+"/setup", "setup", "Create the first admin account"),
		s.setup)

	signIn := httpx.Operation(http.MethodPost, prefix+"/auth/sign-in", "signIn", "Sign in with email and password")
	signIn.Description = "Signs the person in, or, when the account has a second factor, answers " +
		"`second_factor_required` and keeps the pending sign-in in a cookie for `POST /auth/sign-in/second-factor`."
	httpx.Register(srv, signIn, s.signIn)

	signOut := httpx.SessionOperation(http.MethodPost, prefix+"/auth/sign-out", "signOut", "End the session")
	signOut.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, signOut, SessionOnly(s.signOut))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, prefix+"/auth/session", "getSession", "Describe the current session"),
		Protected(s.session))

	s.registerLocale(srv) // #90 languages

	s.registerTokens(srv)

	s.registerTwoFactor(srv)

	s.registerSSO(srv)

	s.registerRegistration(srv) // #77 admin
}

// clientFrom describes the caller of a request.
func clientFrom(ctx context.Context) Client {
	info := httpx.InfoFromContext(ctx)
	if info == nil {
		return Client{}
	}
	return Client{IP: CleanIP(info.ClientIP), UserAgent: clipText(info.UserAgent, 256)}
}

// sessionOutput carries a session in a cookie and the user in the body.
type sessionOutput struct {
	SetCookie string `header:"Set-Cookie"`
	Body      api.SessionInfo
}

type setupBody struct {
	Token         string `json:"token" minLength:"20" maxLength:"200" doc:"Setup token printed to the server log at first start."`
	Email         string `json:"email" maxLength:"254" doc:"Email address of the first admin."`
	Name          string `json:"name" minLength:"1" maxLength:"80" doc:"Display name of the first admin."`
	Password      string `json:"password" minLength:"12" maxLength:"256" doc:"Password, at least 12 characters."`
	WorkspaceName string `json:"workspaceName,omitempty" maxLength:"120" doc:"Name of the first workspace. Defaults to \"<name>'s workspace\"."`
}

type setupInput struct {
	Body setupBody
}

type setupStatusOutput struct {
	Body api.SetupStatus
}

func (s *Service) setupStatus(ctx context.Context, _ *Empty) (*setupStatusOutput, error) {
	needs, err := s.NeedsSetup(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &setupStatusOutput{Body: api.SetupStatus{NeedsSetup: needs}}, nil
}

func (s *Service) setup(ctx context.Context, input *setupInput) (*sessionOutput, error) {
	client := clientFrom(ctx)
	if ok, wait := s.perSetup.Allow("setup:" + client.IP); !ok {
		return nil, httpx.Err(kernel.TooMany(wait))
	}
	body := input.Body
	session, err := s.CompleteSetup(ctx, body.Token, body.Email, body.Name, body.Password, body.WorkspaceName, client)
	if err != nil {
		return nil, httpx.Err(err)
	}
	info, err := SessionInfoFor(ctx, s.pool, session.Actor)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &sessionOutput{
		SetCookie: s.cookieHeader(session.Token, int(s.cfg.SessionIdle.Seconds())),
		Body:      info,
	}, nil
}

type signInBody struct {
	Email    string `json:"email" maxLength:"254" doc:"Email address."`
	Password string `json:"password" minLength:"1" maxLength:"256" doc:"Password."`
}

type signInInput struct {
	Body signInBody
}

// signInOutput carries a session, or a pending sign-in, in a cookie.
type signInOutput struct {
	SetCookie []string `header:"Set-Cookie"`
	Body      api.SignInResult
}

func (s *Service) signIn(ctx context.Context, input *signInInput) (*signInOutput, error) {
	client := clientFrom(ctx)
	outcome, err := s.SignIn(ctx, input.Body.Email, input.Body.Password, client)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return s.signInAnswer(ctx, outcome)
}

// signInAnswer answers a first factor: with the session, or with the
// pending sign-in in its cookie.
func (s *Service) signInAnswer(ctx context.Context, outcome SignInOutcome) (*signInOutput, error) {
	if outcome.Pending != nil {
		return &signInOutput{
			SetCookie: []string{s.mfaCookieHeader(outcome.Pending.Token)},
			Body: api.SignInResult{
				Status:       "second_factor_required",
				SecondFactor: &api.SecondFactorChallenge{Methods: outcome.Pending.Methods},
			},
		}, nil
	}
	info, err := SessionInfoFor(ctx, s.pool, outcome.Session.Actor)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &signInOutput{
		SetCookie: []string{s.cookieHeader(outcome.Session.Token, int(s.cfg.SessionIdle.Seconds()))},
		Body:      api.SignInResult{Status: "signed_in", Session: &info},
	}, nil
}

// Empty is the input of an endpoint that takes nothing from the request.
type Empty struct{}

type signOutOutput struct {
	SetCookie string `header:"Set-Cookie"`
}

func (s *Service) signOut(ctx context.Context, _ *Empty, actor Actor) (*signOutOutput, error) {
	if err := s.SignOut(ctx, actor); err != nil {
		return nil, httpx.Err(err)
	}
	return &signOutOutput{SetCookie: s.clearCookieHeader()}, nil
}

type sessionResponse struct {
	Body api.SessionInfo
}

func (s *Service) session(ctx context.Context, _ *Empty, _ Actor) (*sessionResponse, error) {
	actor, _ := ActorFrom(ctx)
	info, err := SessionInfoFor(ctx, s.pool, actor)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &sessionResponse{Body: info}, nil
}
