package auth

import (
	"encoding/base64"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// The test vectors of RFC 6238, appendix B, for SHA-1. The RFC prints eight
// digits; a six-digit code is their last six.
func TestTOTPMatchesRFC6238(t *testing.T) {
	secret := []byte("12345678901234567890")
	for _, tc := range []struct {
		unix int64
		want string
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1111111111, "050471"},
		{1234567890, "005924"},
		{2000000000, "279037"},
		{20000000000, "353130"},
	} {
		if got := totpCode(secret, totpStep(time.Unix(tc.unix, 0))); got != tc.want {
			t.Errorf("at %d: code %s, want %s", tc.unix, got, tc.want)
		}
	}
}

func TestTOTPAllowsOneStepOfClockSkew(t *testing.T) {
	secret := []byte("12345678901234567890")
	now := time.Unix(1_800_000_015, 0)
	step := totpStep(now)

	for delta := int64(-1); delta <= 1; delta++ {
		got, ok := matchTOTP(secret, totpCode(secret, step+delta), now, 0)
		if !ok || got != step+delta {
			t.Errorf("a code %d steps off is refused (%d, %v)", delta, got, ok)
		}
	}
	for _, delta := range []int64{-3, -2, 2, 3} {
		if _, ok := matchTOTP(secret, totpCode(secret, step+delta), now, 0); ok {
			t.Errorf("a code %d steps off is accepted", delta)
		}
	}
	// A phone 29 seconds fast or slow still works; the step boundary is
	// what counts, not the seconds.
	for _, skew := range []time.Duration{-29 * time.Second, 29 * time.Second} {
		code := totpCode(secret, totpStep(now.Add(skew)))
		if _, ok := matchTOTP(secret, code, now, 0); !ok {
			t.Errorf("a phone %v off is refused", skew)
		}
	}
}

func TestTOTPCodeWorksOnce(t *testing.T) {
	secret := []byte("12345678901234567890")
	now := time.Unix(1_800_000_000, 0)
	code := totpCode(secret, totpStep(now))
	used, ok := matchTOTP(secret, code, now, 0)
	if !ok {
		t.Fatal("a current code is refused")
	}
	if _, ok := matchTOTP(secret, code, now, used); ok {
		t.Fatal("a used code is accepted again")
	}
	// An older code is refused once a newer one was used, even within the
	// skew window.
	older := totpCode(secret, used-1)
	if _, ok := matchTOTP(secret, older, now, used); ok {
		t.Fatal("a code older than the last used one is accepted")
	}
	// The next one still works.
	if _, ok := matchTOTP(secret, totpCode(secret, used+1), now, used); !ok {
		t.Fatal("the next code is refused")
	}
}

func TestTOTPInputIsForgiving(t *testing.T) {
	secret := []byte("12345678901234567890")
	now := time.Unix(1_800_000_000, 0)
	code := totpCode(secret, totpStep(now))
	for _, typed := range []string{code, " " + code + " ", code[:3] + " " + code[3:], code[:3] + "-" + code[3:]} {
		if _, ok := matchTOTP(secret, typed, now, 0); !ok {
			t.Errorf("%q is refused", typed)
		}
	}
	for _, bad := range []string{"", "12345", "1234567", "abcdef"} {
		if _, ok := matchTOTP(secret, bad, now, 0); ok {
			t.Errorf("%q is accepted", bad)
		}
	}
}

func TestTOTPEnrolmentURIAndQRCode(t *testing.T) {
	secret := []byte("12345678901234567890")
	uri := totpURI("DeskDB (db.example.org)", "ada@example.org", secret)
	u, err := url.Parse(uri)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if u.Scheme != "otpauth" || u.Host != "totp" || q.Get("secret") != "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" ||
		q.Get("issuer") != "DeskDB (db.example.org)" || q.Get("digits") != "6" || q.Get("period") != "30" {
		t.Fatalf("the enrolment address is %s", uri)
	}
	if !strings.Contains(u.Path, "ada@example.org") {
		t.Fatalf("the label does not name the account: %s", u.Path)
	}

	img, err := qrSVG(uri)
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "data:image/svg+xml;base64,"
	if !strings.HasPrefix(img, prefix) {
		t.Fatalf("not an SVG data URL: %.40s", img)
	}
	svg, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(img, prefix))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(svg), "<svg") || strings.Count(string(svg), "h1v1h-1z") < 100 {
		t.Fatalf("the QR code is not drawn: %.200s", svg)
	}
	if strings.Contains(string(svg), "<script") {
		t.Fatal("the QR code carries a script")
	}
}

func TestRecoveryCodes(t *testing.T) {
	user := uuid.New()
	seen := map[string]bool{}
	for range 50 {
		code, err := newRecoveryCode()
		if err != nil {
			t.Fatal(err)
		}
		if len(code) != 19 || strings.Count(code, "-") != 3 || code != strings.ToLower(code) {
			t.Fatalf("recovery code %q is not four groups of four", code)
		}
		if seen[code] {
			t.Fatalf("recovery code %q came twice", code)
		}
		seen[code] = true
		typed := strings.ToUpper(strings.ReplaceAll(code, "-", " "))
		if string(recoveryHash(user, typed)) != string(recoveryHash(user, code)) {
			t.Fatalf("%q typed as %q does not match", code, typed)
		}
		if string(recoveryHash(uuid.New(), code)) == string(recoveryHash(user, code)) {
			t.Fatal("the same code hashes alike for two accounts")
		}
	}
}

func TestRecentAuthentication(t *testing.T) {
	if err := requireRecent(Actor{AuthenticatedAt: time.Now().Add(-time.Minute)}); err != nil {
		t.Fatalf("a fresh sign-in is not recent: %v", err)
	}
	err := requireRecent(Actor{AuthenticatedAt: time.Now().Add(-recentAuthWindow - time.Second)})
	if err == nil || !strings.Contains(err.Error(), "Confirm it is you") {
		t.Fatalf("an old sign-in counts as recent: %v", err)
	}
	if err := requireRecent(Actor{TokenID: uuid.New(), AuthenticatedAt: time.Now()}); err == nil {
		t.Fatal("an API token passes as a recent sign-in")
	}
}
