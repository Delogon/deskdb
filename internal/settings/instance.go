package settings

import (
	"context"
	"slices"
	"strings"

	"github.com/Delogon/deskdb/internal/kernel"
)

// The keys of the settings this package declares (DefineInstance).
const (
	// KeyRegistrationMode is closed (invitations only), open, or domains
	// (open for people whose verified e-mail is in KeyRegistrationDomains).
	KeyRegistrationMode    = "registration.mode"
	KeyRegistrationDomains = "registration.domains"
	// The defaults apply to every workspace without limits of its own.
	// 0 means unlimited.
	KeyQuotaDefaultBases           = "quota.default_bases"
	KeyQuotaDefaultAttachmentBytes = "quota.default_attachment_bytes"
	// KeyQuotaWorkspacesPerUser is how many workspaces one person may own.
	// 0 means unlimited. Each new workspace starts with the default quotas, so
	// with open registration this is what limits what one sign-up can use.
	KeyQuotaWorkspacesPerUser = "quota.workspaces_per_user"
)

// Registration modes.
const (
	RegistrationClosed  = "closed"
	RegistrationOpen    = "open"
	RegistrationDomains = "domains"
)

// DefineInstance declares the settings of the admin foundation: the
// registration policy and the default quotas.
func DefineInstance(s *Store) {
	s.Define(Def{
		Key: KeyRegistrationMode, Kind: KindEnum, Default: RegistrationClosed,
		Choices: []string{RegistrationClosed, RegistrationOpen, RegistrationDomains},
		Env:     "DESKDB_REGISTRATION",
		Description: "Who may open an account: nobody without an invitation (closed), anybody (open), " +
			"or people with a verified e-mail in the listed domains (domains).",
	})
	s.Define(Def{
		Key: KeyRegistrationDomains, Kind: KindStrings, Default: []string{}, Check: CleanDomains,
		Env:         "DESKDB_SSO_ALLOWED_DOMAINS",
		Description: "The e-mail domains that may open an account when the mode is domains.",
	})
	s.Define(Def{
		Key: KeyQuotaDefaultBases, Kind: KindInt, Default: int64(0), Min: 0, Max: 100000,
		Description: "Most bases a workspace may have unless it has its own limit. 0 is unlimited.",
	})
	s.Define(Def{
		Key: KeyQuotaDefaultAttachmentBytes, Kind: KindInt, Default: int64(0), Min: 0, Max: 1 << 50,
		Description: "Most attachment storage in bytes a workspace may use unless it has its own limit. 0 is unlimited.",
	})
	s.Define(Def{
		Key: KeyQuotaWorkspacesPerUser, Kind: KindInt, Default: int64(0), Min: 0, Max: 100000,
		Description: "Most workspaces one person may own. 0 is unlimited. Every new workspace gets the default quotas, " +
			"so with open registration, set this to keep one sign-up from multiplying them.",
	})
}

// LocksFromConfig returns the settings the environment forces. An instance
// started with DESKDB_SSO_ALLOWED_DOMAINS keeps admitting those domains, as
// it did before the panel could change the policy.
func LocksFromConfig(cfg *kernel.Config) map[string]Lock {
	locks := map[string]Lock{}
	domains := cfg.SSO.AllowedDomains
	if len(domains) > 0 {
		locks[KeyRegistrationDomains] = Lock{Env: "DESKDB_SSO_ALLOWED_DOMAINS", Value: slices.Clone(domains)}
	}
	switch {
	case cfg.RegistrationMode != "":
		locks[KeyRegistrationMode] = Lock{Env: "DESKDB_REGISTRATION", Value: cfg.RegistrationMode}
	case len(domains) > 0:
		locks[KeyRegistrationMode] = Lock{Env: "DESKDB_SSO_ALLOWED_DOMAINS", Value: RegistrationDomains}
	}
	return locks
}

// Registration returns the policy for opening accounts.
func (s *Store) Registration(ctx context.Context) (mode string, domains []string, err error) {
	if mode, err = s.String(ctx, KeyRegistrationMode); err != nil {
		return "", nil, err
	}
	if domains, err = s.Strings(ctx, KeyRegistrationDomains); err != nil {
		return "", nil, err
	}
	return mode, domains, nil
}

// AdmitsRegistration reports whether the policy lets a person open an
// account. verifiedEmail says whether the provider has vouched for the
// address, as a single-sign-on provider does: only a verified address can
// be held to a domain list, so a password sign-up is admitted in open mode
// only.
func (s *Store) AdmitsRegistration(ctx context.Context, email string, verifiedEmail bool) (bool, error) {
	mode, domains, err := s.Registration(ctx)
	if err != nil {
		return false, err
	}
	switch mode {
	case RegistrationOpen:
		return true, nil
	case RegistrationDomains:
		_, domain, ok := strings.Cut(strings.ToLower(email), "@")
		return verifiedEmail && ok && slices.Contains(domains, domain), nil
	}
	return false, nil
}
