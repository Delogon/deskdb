package settings

import (
	"fmt"
	"net/mail"
	"net/url"
	"strings"

	"github.com/Delogon/deskdb/internal/kernel"
)

// M5-S11 admin sign-in defaults: the keys of the settings DefineSignIn
// declares.
const (
	// KeyAdminRequireSecondFactor makes an instance admin enrol a second
	// factor before anything else: the session of an admin without one can
	// reach only the enrolment endpoints and sign-out.
	KeyAdminRequireSecondFactor = "security.admin_second_factor"
	// KeyAdminSessionIdleHours is how long an instance admin's session may
	// stay idle before it ends.
	KeyAdminSessionIdleHours = "security.admin_session_idle_hours"
	// KeyBreachedPasswordCheck turns on the online range check of new
	// passwords against known breaches.
	KeyBreachedPasswordCheck = "security.breached_password_check"
	// KeySecurityContact is where a researcher reports a vulnerability. While
	// it is set, /.well-known/security.txt (RFC 9116) is served.
	KeySecurityContact = "security.contact"
	// KeySecurityLanguages are the languages the contact reads, for the
	// Preferred-Languages field of security.txt.
	KeySecurityLanguages = "security.preferred_languages"
)

// DefineSignIn declares the settings of the admin sign-in defaults.
func DefineSignIn(s *Store) {
	s.Define(Def{
		Key: KeyAdminRequireSecondFactor, Kind: KindBool, Default: true,
		Description: "Instance admins must set up a second factor (an authenticator app or a passkey) before they can do anything else. " +
			"Turn it off only when another system, such as the single sign-on provider, already asks for one.",
	})
	s.Define(Def{
		Key: KeyAdminSessionIdleHours, Kind: KindInt, Default: int64(12), Min: 1, Max: 24 * 30,
		Description: "Hours without activity after which an instance admin's session ends.",
	})
	s.Define(Def{
		Key: KeyBreachedPasswordCheck, Kind: KindBool, Default: false,
		Description: "Check new passwords against known breaches with the Pwned Passwords range service. Only the first five " +
			"characters of the password's SHA-1 hash leave the server. When the service cannot be reached, the password is accepted.",
	})
	s.Define(Def{
		Key: KeySecurityContact, Kind: KindString, Default: "", Check: CleanSecurityContact,
		Description: "Where to report a vulnerability: an e-mail address or an https:// link. While it is set, the server publishes " +
			"/.well-known/security.txt (RFC 9116).",
	})
	s.Define(Def{
		Key: KeySecurityLanguages, Kind: KindStrings, Default: []string{}, Check: cleanLanguages,
		Description: "The languages the security contact reads, such as en and de, for security.txt.",
	})
}

// CleanSecurityContact accepts an e-mail address, a mailto: or tel: link, or
// an https:// link, and returns it as the URI security.txt carries.
func CleanSecurityContact(v any) (any, error) {
	raw, _ := v.(string)
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	bad := kernel.Invalid("Enter an e-mail address or an https:// link.")
	if strings.ContainsAny(raw, " \t\r\n<>\"") || len(raw) > 300 {
		return nil, bad
	}
	if !strings.Contains(raw, ":") {
		addr, err := mail.ParseAddress(raw)
		if err != nil || addr.Address != raw || !strings.Contains(raw, "@") {
			return nil, bad
		}
		return "mailto:" + raw, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, bad
	}
	switch strings.ToLower(u.Scheme) {
	case "mailto":
		if _, err := mail.ParseAddress(u.Opaque); err != nil {
			return nil, bad
		}
	case "https":
		if u.Host == "" {
			return nil, bad
		}
	case "tel":
		if u.Opaque == "" {
			return nil, bad
		}
	default:
		return nil, bad
	}
	return raw, nil
}

func cleanLanguages(v any) (any, error) {
	in, _ := v.([]string)
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, tag := range in {
		tag = strings.TrimSpace(tag)
		if tag == "" || seen[tag] {
			continue
		}
		if len(tag) > 16 || strings.ContainsAny(tag, " ,;\t\r\n") {
			return nil, kernel.Invalid(fmt.Sprintf("%q is not a language tag such as en or pt-BR.", tag))
		}
		seen[tag] = true
		out = append(out, tag)
	}
	if len(out) > 8 {
		return nil, kernel.Invalid("Name at most 8 languages.")
	}
	return out, nil
}
