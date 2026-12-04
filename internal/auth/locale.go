package auth

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// localeFormat is the shape of a stored language: a language such as "de",
// optionally with a region such as "pt-BR". The database holds the same rule.
var localeFormat = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8})?$`)

func (s *Service) registerLocale(srv *httpx.Server) {
	op := httpx.SessionOperation(http.MethodPut, httpx.APIPrefix+"/auth/locale", "setLocale",
		"Set the language of your e-mails")
	op.Description = "The web app sends the language the person chose, so that e-mail the server " +
		"sends them (alerts, digests) is written in it. A language without translations falls back to English."
	op.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, op, SessionOnly(s.setLocale))
}

type setLocaleInput struct {
	Body struct {
		Locale string `json:"locale" maxLength:"16" doc:"A language tag such as en or de. Empty clears the choice."`
	}
}

func (s *Service) setLocale(ctx context.Context, in *setLocaleInput, actor Actor) (*httpx.NoContent, error) {
	locale := strings.TrimSpace(in.Body.Locale)
	if locale != "" && !localeFormat.MatchString(locale) {
		return nil, httpx.Err(kernel.Invalid("The language must look like en or pt-BR."))
	}
	if _, err := s.pool.Exec(ctx, `UPDATE deskdb.users SET locale = $2 WHERE id = $1 AND locale <> $2`, actor.UserID, locale); err != nil {
		return nil, httpx.Err(fmt.Errorf("auth: set locale: %w", err))
	}
	return &httpx.NoContent{}, nil
}
