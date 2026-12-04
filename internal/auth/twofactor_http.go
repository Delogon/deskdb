package auth

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/httpx"
)

// registerTwoFactor mounts the second-factor and passkey endpoints. Signing in
// is open to anyone; managing factors takes a session, never an API token.
func (s *Service) registerTwoFactor(srv *httpx.Server) {
	p := httpx.APIPrefix

	httpx.Register(srv,
		httpx.Operation(http.MethodGet, p+"/auth/sign-in/second-factor", "getPendingSignIn",
			"List the second factors a pending sign-in may use"),
		s.pendingSignIn)

	complete := httpx.Operation(http.MethodPost, p+"/auth/sign-in/second-factor", "completeSignIn",
		"Finish a pending sign-in with a second factor")
	complete.Description = "Takes a code from the authenticator app, a recovery code, or a passkey answer to " +
		"`POST /auth/sign-in/second-factor/passkey`. Five wrong answers end the pending sign-in."
	httpx.Register(srv, complete, s.completeSignIn)

	httpx.Register(srv,
		httpx.Operation(http.MethodPost, p+"/auth/sign-in/second-factor/passkey", "startSecondFactorPasskey",
			"Start a passkey ceremony for a pending sign-in"),
		s.secondFactorPasskey)

	httpx.Register(srv,
		httpx.Operation(http.MethodPost, p+"/auth/passkey/options", "startPasskeySignIn",
			"Start signing in with a passkey alone"),
		s.passkeySignInOptions)

	httpx.Register(srv,
		httpx.Operation(http.MethodPost, p+"/auth/passkey/sign-in", "passkeySignIn", "Sign in with a passkey alone"),
		s.passkeySignIn)

	httpx.Register(srv,
		httpx.SessionOperation(http.MethodGet, p+"/auth/two-factor", "getTwoFactor",
			"Describe your second factors and how this session was signed in"),
		SessionOnly(s.twoFactorStatus))

	httpx.Register(srv,
		httpx.SessionOperation(http.MethodPost, p+"/auth/two-factor/totp", "startTotp",
			"Start setting up an authenticator app"),
		SessionOnly(s.startTOTP))

	httpx.Register(srv,
		httpx.SessionOperation(http.MethodPost, p+"/auth/two-factor/totp/confirm", "confirmTotp",
			"Confirm an authenticator app with one of its codes"),
		SessionOnly(s.confirmTOTP))

	disable := httpx.SessionOperation(http.MethodDelete, p+"/auth/two-factor/totp", "disableTotp",
		"Remove your authenticator app")
	disable.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, disable, SessionOnly(s.disableTOTP))

	httpx.Register(srv,
		httpx.SessionOperation(http.MethodPost, p+"/auth/two-factor/recovery-codes", "replaceRecoveryCodes",
			"Replace your recovery codes. The new codes are shown only in this answer"),
		SessionOnly(s.replaceRecoveryCodes))

	httpx.Register(srv,
		httpx.SessionOperation(http.MethodPost, p+"/auth/passkeys/options", "startPasskeyRegistration",
			"Start adding a passkey"),
		SessionOnly(s.passkeyRegistrationOptions))

	create := httpx.SessionOperation(http.MethodPost, p+"/auth/passkeys", "createPasskey", "Add a passkey")
	create.DefaultStatus = http.StatusCreated
	httpx.Register(srv, create, SessionOnly(s.createPasskey))

	httpx.Register(srv,
		httpx.SessionOperation(http.MethodPatch, p+"/auth/passkeys/{passkeyId}", "renamePasskey", "Rename a passkey"),
		SessionOnly(s.renamePasskey))

	remove := httpx.SessionOperation(http.MethodDelete, p+"/auth/passkeys/{passkeyId}", "deletePasskey",
		"Remove a passkey")
	remove.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, remove, SessionOnly(s.deletePasskey))

	httpx.Register(srv,
		httpx.SessionOperation(http.MethodPost, p+"/auth/reauthenticate/options", "startReauthentication",
			"Start confirming who you are with a passkey"),
		SessionOnly(s.reauthOptions))

	reauth := httpx.SessionOperation(http.MethodPost, p+"/auth/reauthenticate", "reauthenticate",
		"Confirm who you are before a sensitive action")
	reauth.Description = "Changing second factors and creating API tokens need a session that proved who the person " +
		"is in the last 15 minutes. They answer 403 with the problem type " +
		"`urn:deskdb:problem:reauthentication-required` otherwise."
	httpx.Register(srv, reauth, SessionOnly(s.reauthenticate))
}

// mfaCookieHeader carries a pending sign-in, or removes it when token is "".
func (s *Service) mfaCookieHeader(token string) string {
	c := &http.Cookie{
		Name: mfaCookie, Value: token, Path: httpx.APIPrefix + "/auth/",
		HttpOnly: true, Secure: s.cfg.SecureCookies, SameSite: http.SameSiteLaxMode,
		MaxAge: int(secondFactorTTL.Seconds()),
	}
	if token == "" {
		c.MaxAge, c.Expires = -1, time.Unix(1, 0).UTC()
	}
	return c.String()
}

type pendingInput struct {
	Cookie string `cookie:"deskdb_mfa"`
}

type pendingOutput struct {
	Body api.SecondFactorChallenge
}

func (s *Service) pendingSignIn(ctx context.Context, in *pendingInput) (*pendingOutput, error) {
	methods, err := s.PendingMethods(ctx, in.Cookie)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &pendingOutput{Body: api.SecondFactorChallenge{Methods: methods}}, nil
}

type completeInput struct {
	Cookie string `cookie:"deskdb_mfa"`
	Body   api.SecondFactorInput
}

// signedInOutput carries the new session and removes the pending sign-in.
type signedInOutput struct {
	SetCookie []string `header:"Set-Cookie"`
	Body      api.SessionInfo
}

func (s *Service) signedIn(ctx context.Context, session Session) (*signedInOutput, error) {
	info, err := SessionInfoFor(ctx, s.pool, session.Actor)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &signedInOutput{
		SetCookie: []string{
			s.cookieHeader(session.Token, int(s.cfg.SessionIdle.Seconds())),
			s.mfaCookieHeader(""),
		},
		Body: info,
	}, nil
}

func (s *Service) completeSignIn(ctx context.Context, in *completeInput) (*signedInOutput, error) {
	session, err := s.CompleteSecondFactor(ctx, in.Cookie, in.Body, clientFrom(ctx))
	if err != nil {
		return nil, httpx.Err(err)
	}
	return s.signedIn(ctx, session)
}

type passkeyOptionsOutput struct {
	SetCookie string `header:"Set-Cookie"`
	Body      api.PasskeyOptions
}

func (s *Service) secondFactorPasskey(ctx context.Context, in *pendingInput) (*passkeyOptionsOutput, error) {
	out, err := s.BeginSecondFactorPasskey(ctx, in.Cookie)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &passkeyOptionsOutput{Body: out}, nil
}

func (s *Service) passkeySignInOptions(ctx context.Context, _ *Empty) (*passkeyOptionsOutput, error) {
	out, token, err := s.BeginPasskeySignIn(ctx, clientFrom(ctx))
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &passkeyOptionsOutput{SetCookie: s.mfaCookieHeader(token), Body: out}, nil
}

type passkeySignInInput struct {
	Cookie string `cookie:"deskdb_mfa"`
	Body   api.PasskeySignIn
}

func (s *Service) passkeySignIn(ctx context.Context, in *passkeySignInInput) (*signedInOutput, error) {
	session, err := s.FinishPasskeySignIn(ctx, in.Cookie, in.Body.Credential, clientFrom(ctx))
	if err != nil {
		return nil, httpx.Err(err)
	}
	return s.signedIn(ctx, session)
}

type twoFactorOutput struct {
	Body api.TwoFactorStatus
}

func (s *Service) twoFactorStatus(ctx context.Context, _ *Empty, actor Actor) (*twoFactorOutput, error) {
	out, err := s.TwoFactorStatus(ctx, actor)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &twoFactorOutput{Body: out}, nil
}

type totpOutput struct {
	Body api.TOTPEnrolment
}

func (s *Service) startTOTP(ctx context.Context, _ *Empty, actor Actor) (*totpOutput, error) {
	out, err := s.StartTOTP(ctx, actor)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &totpOutput{Body: out}, nil
}

type confirmTOTPInput struct {
	Body api.TOTPConfirm
}

type recoveryCodesOutput struct {
	Body api.RecoveryCodes
}

func (s *Service) confirmTOTP(ctx context.Context, in *confirmTOTPInput, actor Actor) (*recoveryCodesOutput, error) {
	codes, err := s.ConfirmTOTP(ctx, actor, in.Body.Code)
	if err != nil {
		return nil, httpx.Err(err)
	}
	if codes == nil {
		codes = []string{}
	}
	return &recoveryCodesOutput{Body: api.RecoveryCodes{Codes: codes}}, nil
}

func (s *Service) disableTOTP(ctx context.Context, _ *Empty, actor Actor) (*httpx.NoContent, error) {
	if err := s.DisableTOTP(ctx, actor); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

func (s *Service) replaceRecoveryCodes(ctx context.Context, _ *Empty, actor Actor) (*recoveryCodesOutput, error) {
	codes, err := s.RegenerateRecoveryCodes(ctx, actor)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &recoveryCodesOutput{Body: api.RecoveryCodes{Codes: codes}}, nil
}

func (s *Service) passkeyRegistrationOptions(ctx context.Context, _ *Empty, actor Actor) (*passkeyOptionsOutput, error) {
	out, err := s.BeginPasskeyRegistration(ctx, actor)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &passkeyOptionsOutput{Body: out}, nil
}

type createPasskeyInput struct {
	Body api.PasskeyCreate
}

type passkeyCreatedOutput struct {
	Body api.PasskeyCreated
}

func (s *Service) createPasskey(ctx context.Context, in *createPasskeyInput, actor Actor) (*passkeyCreatedOutput, error) {
	out, err := s.FinishPasskeyRegistration(ctx, actor, in.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &passkeyCreatedOutput{Body: out}, nil
}

type passkeyPath struct {
	PasskeyID uuid.UUID `path:"passkeyId"`
}

type renamePasskeyInput struct {
	PasskeyID uuid.UUID `path:"passkeyId"`
	Body      api.PasskeyUpdate
}

type passkeyOutput struct {
	Body api.Passkey
}

func (s *Service) renamePasskey(ctx context.Context, in *renamePasskeyInput, actor Actor) (*passkeyOutput, error) {
	out, err := s.RenamePasskey(ctx, actor, in.PasskeyID, in.Body.Name)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &passkeyOutput{Body: out}, nil
}

func (s *Service) deletePasskey(ctx context.Context, in *passkeyPath, actor Actor) (*httpx.NoContent, error) {
	if err := s.DeletePasskey(ctx, actor, in.PasskeyID); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

func (s *Service) reauthOptions(ctx context.Context, _ *Empty, actor Actor) (*passkeyOptionsOutput, error) {
	out, err := s.BeginReauthPasskey(ctx, actor)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &passkeyOptionsOutput{Body: out}, nil
}

type reauthInput struct {
	Body api.ReauthenticateInput
}

type securityOutput struct {
	Body api.SessionSecurity
}

func (s *Service) reauthenticate(ctx context.Context, in *reauthInput, actor Actor) (*securityOutput, error) {
	updated, err := s.Reauthenticate(ctx, actor, in.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	out, err := s.SecurityFor(ctx, updated)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &securityOutput{Body: out}, nil
}
