package auth

import (
	"bufio"
	"context"
	"crypto/sha1" //nolint:gosec // the range service is keyed by SHA-1; it is not used for security here
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/settings"
)

// Admin sign-in defaults (M5-S11): the settings the sign-in rules read, the
// password checks beyond length, and the second-factor requirement for
// instance admins.

// SignInSettings is what the service reads of the instance settings.
// *settings.Store implements it.
type SignInSettings interface {
	Bool(ctx context.Context, key string) (bool, error)
	Int(ctx context.Context, key string) (int64, error)
}

// SetSignInSettings connects the instance settings. Until it is set, the
// defaults apply: instance admins must have a second factor, and their
// sessions end after 12 idle hours.
func (s *Service) SetSignInSettings(p SignInSettings) { s.signInCfg = p }

// HTTPDoer sends a request. *outbound.Client implements it, so the breached
// password check goes through the guarded client.
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// SetBreachClient gives the service the client that asks the breached
// password service. Without one the check never runs.
func (s *Service) SetBreachClient(c HTTPDoer) { s.breach = c }

// defaultAdminIdle is how long an instance admin's session may stay idle.
const defaultAdminIdle = 12 * time.Hour

// adminIdle is how long an instance admin's session may stay idle.
func (s *Service) adminIdle(ctx context.Context) time.Duration {
	if s.signInCfg != nil {
		if hours, err := s.signInCfg.Int(ctx, settings.KeyAdminSessionIdleHours); err == nil && hours > 0 {
			return min(time.Duration(hours)*time.Hour, s.cfg.SessionIdle)
		}
	}
	return min(defaultAdminIdle, s.cfg.SessionIdle)
}

// requireAdminSecondFactor reports whether an instance admin must have a
// second factor. A setting that cannot be read counts as on.
func (s *Service) requireAdminSecondFactor(ctx context.Context) bool {
	if s.signInCfg == nil {
		return true
	}
	on, err := s.signInCfg.Bool(ctx, settings.KeyAdminRequireSecondFactor)
	return err != nil || on
}

// errCommonPassword is the refusal of a password on the block list. The web
// app recognises its code and shows the sentence in the person's language.
func errCommonPassword() error {
	return kernel.InvalidWithCode(kernel.CodeCommonPassword, "body.password",
		"This password is one of the most common ones and is easy to guess. Choose another.")
}

func errBreachedPassword() error {
	return kernel.InvalidWithCode(kernel.CodeBreachedPassword, "body.password",
		"This password appeared in a known data breach. Choose another.")
}

// checkPassword applies the whole password policy to a new password: the
// length rules, the block list of common passwords and, when the admin turned
// it on, the online check against known breaches.
func (s *Service) checkPassword(ctx context.Context, password string) error {
	if err := ValidatePassword(password); err != nil {
		return err
	}
	if s.breach == nil || s.signInCfg == nil {
		return nil
	}
	if on, err := s.signInCfg.Bool(ctx, settings.KeyBreachedPasswordCheck); err != nil || !on {
		return nil
	}
	if s.pwned(ctx, password) {
		return errBreachedPassword()
	}
	return nil
}

// breachEndpoint is the range service. Only the first five hex characters of
// the SHA-1 of the password are sent (k-anonymity).
const breachEndpoint = "https://api.pwnedpasswords.com/range/"

// pwned reports whether the password is in a known breach. It fails open: when
// the service cannot be reached, it logs a line and says no, so a closed
// network never keeps anyone from setting a password.
func (s *Service) pwned(ctx context.Context, password string) bool {
	sum := sha1.Sum([]byte(password)) //nolint:gosec // see the import
	hash := strings.ToUpper(hex.EncodeToString(sum[:]))
	prefix, suffix := hash[:5], hash[5:]

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	found, err := func() (bool, error) {
		endpoint := s.breachURL
		if endpoint == "" {
			endpoint = breachEndpoint
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+prefix, nil)
		if err != nil {
			return false, err
		}
		req.Header.Set("Add-Padding", "true") // padded answers hide how many hashes share the prefix
		req.Header.Set("User-Agent", "deskdb")
		resp, err := s.breach.Do(req)
		if err != nil {
			return false, err
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return false, fmt.Errorf("status %d", resp.StatusCode)
		}
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			line, count, ok := strings.Cut(strings.TrimSpace(sc.Text()), ":")
			if ok && strings.EqualFold(line, suffix) && strings.TrimSpace(count) != "0" {
				return true, nil
			}
		}
		return false, sc.Err()
	}()
	if err != nil {
		slog.Default().Warn("the breached-password check could not be made; the password was accepted without it", "err", err)
		return false
	}
	return found
}
