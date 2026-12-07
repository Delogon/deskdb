package auth

import (
	"context"
	"testing"

	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/scorecard/scorecardtest"
)

func TestPersonalIdleTokenDecides(t *testing.T) {
	if r, _ := decidePersonalIdleToken(0); r.Status != scorecard.StatusPass {
		t.Errorf("no idle token: %s", r.Status)
	}
	if r, _ := decidePersonalIdleToken(1); r.Status != scorecard.StatusWarning {
		t.Errorf("idle token: %s", r.Status)
	}
}

func TestAuthRowsAreTranslated(t *testing.T) {
	checks := append(AdminChecks(), PersonalChecks()...)
	for _, c := range checks {
		if _, ok := scorecardtest.GermanTitle(checks, c.ID); !ok {
			t.Errorf("%s has no German title", c.ID)
		}
	}
	for _, n := range []int{0, 1} {
		r, _ := decidePersonalIdleToken(n)
		if _, ok := scorecardtest.GermanFinding(checks, "personal_idle_token/"+r.Code); !ok {
			t.Errorf("personal_idle_token/%s has no German sentence", r.Code)
		}
	}
}

func TestAdmin2FACheck(t *testing.T) {
	c := scorecardtest.New(t, AdminChecks())
	ctx := context.Background()
	first := c.AddAdmin("one@example.org")
	c.Want("admin_2fa", scorecard.StatusWarning, "missing")
	second := c.AddAdmin("two@example.org")
	// One admin with an authenticator app, one with a passkey.
	if _, err := c.Pool.Exec(ctx, `INSERT INTO deskdb.user_totp (user_id, secret, confirmed_at) VALUES ($1, '\x00', now())`, first); err != nil {
		t.Fatal(err)
	}
	c.Want("admin_2fa", scorecard.StatusWarning, "missing")
	if _, err := c.Pool.Exec(ctx, `
		INSERT INTO deskdb.user_passkeys (user_id, credential_id, name, data) VALUES ($1, '\x01', 'key', '{}')`, second); err != nil {
		t.Fatal(err)
	}
	c.Want("admin_2fa", scorecard.StatusPass, "ok")
	// An unconfirmed authenticator does not count, and neither does a disabled admin.
	if _, err := c.Pool.Exec(ctx, `UPDATE deskdb.user_totp SET confirmed_at = NULL`); err != nil {
		t.Fatal(err)
	}
	c.Want("admin_2fa", scorecard.StatusWarning, "missing")
	if _, err := c.Pool.Exec(ctx, `UPDATE deskdb.users SET disabled_at = now() WHERE id = $1`, first); err != nil {
		t.Fatal(err)
	}
	c.Want("admin_2fa", scorecard.StatusPass, "ok")
}
