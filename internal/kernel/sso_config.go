package kernel

import (
	"net/netip"
	"net/textproto"
	"net/url"
	"regexp"
	"strings"
)

// SSOConfig configures sign-in through identity providers. Every provider is
// off until its client ID and secret are set, and the trusted proxy is off
// until its networks are set.
type SSOConfig struct {
	// Providers are the configured identity providers, in the order the
	// sign-in page shows them.
	Providers []SSOProvider
	// AllowedDomains admits a person with a verified email in one of these
	// domains who has no account yet. Empty keeps registration closed.
	AllowedDomains []string
	// LinkByEmail lets a provider identity attach itself to the existing
	// account with the same verified email at its first sign-in. Off, the
	// person signs in another way first and links the provider from account
	// settings.
	LinkByEmail bool
	Proxy       ProxyAuthConfig
}

// Enabled reports whether any sign-in other than the password is configured.
func (c SSOConfig) Enabled() bool { return len(c.Providers) > 0 || c.Proxy.Enabled() }

// Provider returns the configured provider with the id.
func (c SSOConfig) Provider(id string) (SSOProvider, bool) {
	for _, p := range c.Providers {
		if p.ID == id {
			return p, true
		}
	}
	return SSOProvider{}, false
}

// SSOProviderKind is the protocol a provider speaks.
type SSOProviderKind string

const (
	// SSOKindOIDC is OpenID Connect: the identity comes from a signed ID token.
	SSOKindOIDC SSOProviderKind = "oidc"
	// SSOKindGitHub is GitHub's OAuth 2: the identity comes from its API.
	SSOKindGitHub SSOProviderKind = "github"
)

// SSOProvider is one configured identity provider.
type SSOProvider struct {
	// ID names the provider in URLs: oidc, google, microsoft or github.
	ID   string
	Kind SSOProviderKind
	// Name is what the sign-in button says.
	Name         string
	ClientID     string
	ClientSecret string
	Scopes       []string
	// Issuer is the OpenID Connect issuer, or GitHub's web address.
	Issuer string
	// MultiTenant accepts an issuer of the form
	// https://login.microsoftonline.com/{tid}/v2.0 for whichever tenant
	// signed the token, as Microsoft's common endpoints require.
	MultiTenant bool
	// APIURL is GitHub's REST API.
	APIURL string
}

// ProxyAuthConfig trusts a reverse proxy that has already signed the person
// in, such as Authelia, Authentik or oauth2-proxy.
type ProxyAuthConfig struct {
	// Networks are the addresses the proxy connects from. The headers are
	// ignored on a request from anywhere else.
	Networks    []netip.Prefix
	UserHeader  string
	EmailHeader string
	NameHeader  string
}

// Enabled reports whether proxy sign-in is configured.
func (c ProxyAuthConfig) Enabled() bool { return len(c.Networks) > 0 }

// Trusts reports whether a request whose direct peer is addr may sign in
// through the proxy headers.
func (c ProxyAuthConfig) Trusts(addr string) bool {
	ip, err := netip.ParseAddr(addr)
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	for _, p := range c.Networks {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// MicrosoftConsumerTenant is the tenant of personal Microsoft accounts.
const MicrosoftConsumerTenant = "9188040d-6c67-4c5b-b112-36a304b66dad"

var (
	tenantPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	domainPattern = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
	headerPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
)

func readSSOConfig(cfg *SSOConfig, env Env, get func(string) (string, bool), bad func(string, string)) {
	// An issuer reached over plain HTTP could be impersonated by anyone on
	// the path, so production asks for HTTPS. Development allows a local
	// test provider.
	validURL := func(key, raw string) (string, bool) {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
			(u.Scheme != "https" && (u.Scheme != "http" || env != EnvDevelopment)) {
			bad(key, "must be an https URL without credentials, query or fragment")
			return "", false
		}
		return strings.TrimRight(raw, "/"), true
	}
	scopes := func(key string, def []string) []string {
		v, ok := get(key)
		if !ok {
			return def
		}
		out := strings.Fields(strings.ReplaceAll(v, ",", " "))
		if len(out) == 0 {
			return def
		}
		return out
	}
	// client reads a client ID and secret. Neither alone is a configuration.
	client := func(prefix string) (id, secret string, ok bool) {
		id, hasID := get(prefix + "_CLIENT_ID")
		secret, hasSecret := get(prefix + "_CLIENT_SECRET")
		switch {
		case hasID && hasSecret:
			return id, secret, true
		case hasID:
			bad(prefix+"_CLIENT_SECRET", "is required with "+prefix+"_CLIENT_ID")
		case hasSecret:
			bad(prefix+"_CLIENT_ID", "is required with "+prefix+"_CLIENT_SECRET")
		}
		return "", "", false
	}

	if id, secret, ok := client("DESKDB_OIDC"); ok {
		issuer, has := get("DESKDB_OIDC_ISSUER")
		if !has {
			bad("DESKDB_OIDC_ISSUER", "is required with DESKDB_OIDC_CLIENT_ID")
		} else if issuer, ok := validURL("DESKDB_OIDC_ISSUER", issuer); ok {
			name, has := get("DESKDB_OIDC_NAME")
			if !has {
				name = "Single sign-on"
			}
			if len([]rune(name)) > 40 {
				bad("DESKDB_OIDC_NAME", "must have at most 40 characters")
			}
			s := scopes("DESKDB_OIDC_SCOPES", []string{"openid", "email", "profile"})
			if !containsString(s, "openid") {
				s = append([]string{"openid"}, s...)
			}
			cfg.Providers = append(cfg.Providers, SSOProvider{
				ID: "oidc", Kind: SSOKindOIDC, Name: name, ClientID: id, ClientSecret: secret,
				Scopes: s, Issuer: issuer,
			})
		}
	} else if _, has := get("DESKDB_OIDC_ISSUER"); has {
		bad("DESKDB_OIDC_CLIENT_ID", "is required with DESKDB_OIDC_ISSUER")
	}

	if id, secret, ok := client("DESKDB_GOOGLE"); ok {
		cfg.Providers = append(cfg.Providers, SSOProvider{
			ID: "google", Kind: SSOKindOIDC, Name: "Google", ClientID: id, ClientSecret: secret,
			Scopes: []string{"openid", "email", "profile"}, Issuer: "https://accounts.google.com",
		})
	}

	if id, secret, ok := client("DESKDB_MICROSOFT"); ok {
		tenant, has := get("DESKDB_MICROSOFT_TENANT")
		if !has {
			tenant = "organizations"
		}
		p := SSOProvider{
			ID: "microsoft", Kind: SSOKindOIDC, Name: "Microsoft", ClientID: id, ClientSecret: secret,
			Scopes: []string{"openid", "email", "profile"},
		}
		switch {
		case tenant == "common" || tenant == "organizations" || tenant == "consumers":
			p.Issuer = "https://login.microsoftonline.com/" + tenant + "/v2.0"
			p.MultiTenant = true
		case tenantPattern.MatchString(tenant):
			p.Issuer = "https://login.microsoftonline.com/" + strings.ToLower(tenant) + "/v2.0"
		default:
			bad("DESKDB_MICROSOFT_TENANT", `must be a tenant ID, "organizations", "consumers" or "common"`)
		}
		if base, has := get("DESKDB_MICROSOFT_AUTHORITY"); has && p.Issuer != "" {
			// A sovereign cloud, or a local provider in tests.
			if base, ok := validURL("DESKDB_MICROSOFT_AUTHORITY", base); ok {
				p.Issuer = base + strings.TrimPrefix(p.Issuer, "https://login.microsoftonline.com")
			}
		}
		if p.Issuer != "" {
			cfg.Providers = append(cfg.Providers, p)
		}
	}

	if id, secret, ok := client("DESKDB_GITHUB"); ok {
		web := "https://github.com"
		if v, has := get("DESKDB_GITHUB_URL"); has {
			web, _ = validURL("DESKDB_GITHUB_URL", v)
		}
		if web != "" {
			apiURL := web + "/api/v3"
			if web == "https://github.com" {
				apiURL = "https://api.github.com"
			}
			cfg.Providers = append(cfg.Providers, SSOProvider{
				ID: "github", Kind: SSOKindGitHub, Name: "GitHub", ClientID: id, ClientSecret: secret,
				Scopes: []string{"read:user", "user:email"}, Issuer: web, APIURL: apiURL,
			})
		}
	}

	if v, ok := get("DESKDB_SSO_ALLOWED_DOMAINS"); ok {
		for _, part := range strings.Split(v, ",") {
			d := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(part), "@"))
			if d == "" {
				continue
			}
			if !domainPattern.MatchString(d) {
				bad("DESKDB_SSO_ALLOWED_DOMAINS", "entries must be domain names such as example.org")
				continue
			}
			cfg.AllowedDomains = append(cfg.AllowedDomains, d)
		}
	}
	if v, ok := get("DESKDB_SSO_LINK_BY_EMAIL"); ok {
		switch strings.ToLower(v) {
		case "true", "1", "yes":
			cfg.LinkByEmail = true
		case "false", "0", "no":
			cfg.LinkByEmail = false
		default:
			bad("DESKDB_SSO_LINK_BY_EMAIL", `must be "true" or "false"`)
		}
	}

	cfg.Proxy = ProxyAuthConfig{UserHeader: "Remote-User", EmailHeader: "Remote-Email", NameHeader: "Remote-Name"}
	if v, ok := get("DESKDB_PROXY_AUTH_NETWORKS"); ok {
		for _, part := range strings.Split(v, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			prefix, err := parsePrefix(part)
			if err != nil {
				bad("DESKDB_PROXY_AUTH_NETWORKS", "entries must be IP addresses or CIDR ranges such as 172.18.0.0/16")
				continue
			}
			cfg.Proxy.Networks = append(cfg.Proxy.Networks, prefix.Masked())
		}
	}
	header := func(key string, target *string) {
		if v, ok := get(key); ok {
			if !headerPattern.MatchString(v) {
				bad(key, "must be an HTTP header name such as Remote-User")
				return
			}
			*target = textproto.CanonicalMIMEHeaderKey(v)
		}
	}
	header("DESKDB_PROXY_AUTH_USER_HEADER", &cfg.Proxy.UserHeader)
	header("DESKDB_PROXY_AUTH_EMAIL_HEADER", &cfg.Proxy.EmailHeader)
	header("DESKDB_PROXY_AUTH_NAME_HEADER", &cfg.Proxy.NameHeader)
}

// ssoSettings are the variables readSSOConfig understands.
var ssoSettings = []string{
	"DESKDB_OIDC_ISSUER", "DESKDB_OIDC_CLIENT_ID", "DESKDB_OIDC_CLIENT_SECRET", "DESKDB_OIDC_SCOPES", "DESKDB_OIDC_NAME",
	"DESKDB_GOOGLE_CLIENT_ID", "DESKDB_GOOGLE_CLIENT_SECRET",
	"DESKDB_MICROSOFT_CLIENT_ID", "DESKDB_MICROSOFT_CLIENT_SECRET", "DESKDB_MICROSOFT_TENANT", "DESKDB_MICROSOFT_AUTHORITY",
	"DESKDB_GITHUB_CLIENT_ID", "DESKDB_GITHUB_CLIENT_SECRET", "DESKDB_GITHUB_URL",
	"DESKDB_SSO_ALLOWED_DOMAINS", "DESKDB_SSO_LINK_BY_EMAIL",
	"DESKDB_PROXY_AUTH_NETWORKS", "DESKDB_PROXY_AUTH_USER_HEADER", "DESKDB_PROXY_AUTH_EMAIL_HEADER", "DESKDB_PROXY_AUTH_NAME_HEADER",
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
