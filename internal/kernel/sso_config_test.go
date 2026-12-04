package kernel

import (
	"strings"
	"testing"
)

func ssoEnv(extra ...string) []string {
	return append([]string{
		"DESKDB_DATABASE_URL=postgres://x@localhost/x",
		"DESKDB_PUBLIC_ORIGIN=https://db.example.org",
	}, extra...)
}

func TestSSOIsOffUntilConfigured(t *testing.T) {
	cfg, err := FromEnviron(ssoEnv())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SSO.Enabled() || cfg.SSO.LinkByEmail || len(cfg.SSO.AllowedDomains) != 0 {
		t.Fatalf("SSO is on by default: %+v", cfg.SSO)
	}
	if cfg.SSO.Proxy.UserHeader != "Remote-User" || cfg.SSO.Proxy.EmailHeader != "Remote-Email" {
		t.Fatalf("proxy header defaults %+v", cfg.SSO.Proxy)
	}
}

func TestSSOProvidersAreReadFromTheEnvironment(t *testing.T) {
	cfg, err := FromEnviron(ssoEnv(
		"DESKDB_OIDC_ISSUER=https://id.example.org/realms/main/",
		"DESKDB_OIDC_CLIENT_ID=deskdb", "DESKDB_OIDC_CLIENT_SECRET=s1",
		"DESKDB_OIDC_SCOPES=email profile groups", "DESKDB_OIDC_NAME=Keycloak",
		"DESKDB_GOOGLE_CLIENT_ID=g", "DESKDB_GOOGLE_CLIENT_SECRET=s2",
		"DESKDB_MICROSOFT_CLIENT_ID=m", "DESKDB_MICROSOFT_CLIENT_SECRET=s3",
		"DESKDB_MICROSOFT_TENANT=6D3BDC4F-0D4E-4C1B-9F3B-2B8F0E5D7A11",
		"DESKDB_GITHUB_CLIENT_ID=h", "DESKDB_GITHUB_CLIENT_SECRET=s4",
		"DESKDB_SSO_ALLOWED_DOMAINS=Example.org, @example.com",
		"DESKDB_SSO_LINK_BY_EMAIL=true",
		"DESKDB_PROXY_AUTH_NETWORKS=172.18.0.0/16, 10.1.2.3",
		"DESKDB_PROXY_AUTH_USER_HEADER=x-authentik-username",
	))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, p := range cfg.SSO.Providers {
		ids = append(ids, p.ID)
	}
	if strings.Join(ids, ",") != "oidc,google,microsoft,github" {
		t.Fatalf("providers %v", ids)
	}
	oidc, _ := cfg.SSO.Provider("oidc")
	if oidc.Issuer != "https://id.example.org/realms/main" || oidc.Name != "Keycloak" ||
		strings.Join(oidc.Scopes, " ") != "openid email profile groups" {
		t.Fatalf("generic provider %+v", oidc)
	}
	ms, _ := cfg.SSO.Provider("microsoft")
	if ms.Issuer != "https://login.microsoftonline.com/6d3bdc4f-0d4e-4c1b-9f3b-2b8f0e5d7a11/v2.0" || ms.MultiTenant {
		t.Fatalf("microsoft %+v", ms)
	}
	gh, _ := cfg.SSO.Provider("github")
	if gh.Issuer != "https://github.com" || gh.APIURL != "https://api.github.com" {
		t.Fatalf("github %+v", gh)
	}
	if strings.Join(cfg.SSO.AllowedDomains, ",") != "example.org,example.com" || !cfg.SSO.LinkByEmail {
		t.Fatalf("registration %+v", cfg.SSO)
	}
	if !cfg.SSO.Proxy.Trusts("172.18.4.5") || !cfg.SSO.Proxy.Trusts("10.1.2.3") || cfg.SSO.Proxy.Trusts("10.1.2.4") ||
		cfg.SSO.Proxy.Trusts("") || cfg.SSO.Proxy.UserHeader != "X-Authentik-Username" {
		t.Fatalf("proxy %+v", cfg.SSO.Proxy)
	}
}

func TestMicrosoftSharedTenantsAndGitHubEnterprise(t *testing.T) {
	cfg, err := FromEnviron(ssoEnv(
		"DESKDB_MICROSOFT_CLIENT_ID=m", "DESKDB_MICROSOFT_CLIENT_SECRET=s",
		"DESKDB_GITHUB_CLIENT_ID=h", "DESKDB_GITHUB_CLIENT_SECRET=s", "DESKDB_GITHUB_URL=https://git.example.org/",
	))
	if err != nil {
		t.Fatal(err)
	}
	ms, _ := cfg.SSO.Provider("microsoft")
	if ms.Issuer != "https://login.microsoftonline.com/organizations/v2.0" || !ms.MultiTenant {
		t.Fatalf("microsoft %+v", ms)
	}
	gh, _ := cfg.SSO.Provider("github")
	if gh.Issuer != "https://git.example.org" || gh.APIURL != "https://git.example.org/api/v3" {
		t.Fatalf("github %+v", gh)
	}
}

func TestBadSSOSettingsAreReported(t *testing.T) {
	for setting, env := range map[string][]string{
		"DESKDB_OIDC_CLIENT_SECRET":     {"DESKDB_OIDC_CLIENT_ID=x", "DESKDB_OIDC_ISSUER=https://id.example.org"},
		"DESKDB_OIDC_ISSUER":            {"DESKDB_OIDC_CLIENT_ID=x", "DESKDB_OIDC_CLIENT_SECRET=y", "DESKDB_OIDC_ISSUER=http://id.example.org"},
		"DESKDB_OIDC_CLIENT_ID":         {"DESKDB_OIDC_ISSUER=https://id.example.org"},
		"DESKDB_GOOGLE_CLIENT_ID":       {"DESKDB_GOOGLE_CLIENT_SECRET=y"},
		"DESKDB_MICROSOFT_TENANT":       {"DESKDB_MICROSOFT_CLIENT_ID=x", "DESKDB_MICROSOFT_CLIENT_SECRET=y", "DESKDB_MICROSOFT_TENANT=contoso.com"},
		"DESKDB_SSO_ALLOWED_DOMAINS":    {"DESKDB_SSO_ALLOWED_DOMAINS=not a domain"},
		"DESKDB_SSO_LINK_BY_EMAIL":      {"DESKDB_SSO_LINK_BY_EMAIL=maybe"},
		"DESKDB_PROXY_AUTH_NETWORKS":    {"DESKDB_PROXY_AUTH_NETWORKS=everywhere"},
		"DESKDB_PROXY_AUTH_USER_HEADER": {"DESKDB_PROXY_AUTH_USER_HEADER=Remote User"},
	} {
		_, err := FromEnviron(ssoEnv(env...))
		if err == nil || !strings.Contains(err.Error(), setting) {
			t.Errorf("%v: error %v, want one about %s", env, err, setting)
		}
	}
}
