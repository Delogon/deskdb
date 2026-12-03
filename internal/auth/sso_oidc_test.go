package auth

import (
	"encoding/json"
	"testing"

	"github.com/Delogon/deskdb/internal/kernel"
)

func TestMicrosoftTokensMustComeFromTheirOwnTenant(t *testing.T) {
	const (
		org   = "https://login.microsoftonline.com/organizations/v2.0"
		cons  = "https://login.microsoftonline.com/consumers/v2.0"
		comm  = "https://login.microsoftonline.com/common/v2.0"
		work  = "6d3bdc4f-0d4e-4c1b-9f3b-2b8f0e5d7a11"
		other = "11111111-0d4e-4c1b-9f3b-2b8f0e5d7a11"
	)
	iss := func(tid string) string { return "https://login.microsoftonline.com/" + tid + "/v2.0" }
	for _, c := range []struct {
		configured, issuer, tenant string
		ok                         bool
	}{
		{org, iss(work), work, true},
		{org, iss(other), work, false},
		{org, iss(work), "", false},
		{org, iss(kernel.MicrosoftConsumerTenant), kernel.MicrosoftConsumerTenant, false},
		{cons, iss(kernel.MicrosoftConsumerTenant), kernel.MicrosoftConsumerTenant, true},
		{cons, iss(work), work, false},
		{comm, iss(work), work, true},
		{comm, iss(kernel.MicrosoftConsumerTenant), kernel.MicrosoftConsumerTenant, true},
		{comm, "https://evil.example/" + work + "/v2.0", work, false},
	} {
		if err := checkTenantIssuer(c.configured, c.issuer, c.tenant); (err == nil) != c.ok {
			t.Errorf("%s with issuer %s and tenant %q: %v, want ok=%v", c.configured, c.issuer, c.tenant, err, c.ok)
		}
	}
	if got := discoveredMultiTenantIssuer(org); got != "https://login.microsoftonline.com/{tenantid}/v2.0" {
		t.Errorf("discovered issuer %s", got)
	}
	if got := discoveredMultiTenantIssuer(cons); got != iss(kernel.MicrosoftConsumerTenant) {
		t.Errorf("discovered consumer issuer %s", got)
	}
}

func TestEmailVerifiedIsReadInEveryShape(t *testing.T) {
	for raw, want := range map[string]bool{
		`{"email_verified":true}`: true, `{"email_verified":"true"}`: true, `{"xms_edov":1}`: true,
		`{"xms_edov":"1"}`: true, `{"email_verified":false}`: false, `{"email_verified":"false"}`: false, `{}`: false,
	} {
		var c oidcClaims
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			t.Fatal(err)
		}
		if got := bool(c.EmailVerified) || bool(c.DomainVerified); got != want {
			t.Errorf("%s: verified %v, want %v", raw, got, want)
		}
	}
}
