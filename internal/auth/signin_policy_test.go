package auth

import (
	"context"
	"crypto/sha1" //nolint:gosec // the range service is keyed by SHA-1
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/settings"
)

type fakeBreachService struct {
	body   string
	status int
	err    error
	asked  []string
	header http.Header
}

func (f *fakeBreachService) Do(req *http.Request) (*http.Response, error) {
	f.asked = append(f.asked, req.URL.String())
	f.header = req.Header
	if f.err != nil {
		return nil, f.err
	}
	return &http.Response{StatusCode: f.status, Body: io.NopCloser(strings.NewReader(f.body))}, nil
}

type fakeSettings map[string]any

func (f fakeSettings) Bool(_ context.Context, key string) (bool, error) {
	v, _ := f[key].(bool)
	return v, nil
}

func (f fakeSettings) Int(_ context.Context, key string) (int64, error) {
	v, _ := f[key].(int64)
	return v, nil
}

func sha1Parts(p string) (string, string) {
	sum := sha1.Sum([]byte(p)) //nolint:gosec // see the import
	h := strings.ToUpper(hex.EncodeToString(sum[:]))
	return h[:5], h[5:]
}

func TestBreachedPasswordCheckSendsOnlyThePrefixAndFailsOpen(t *testing.T) {
	const pw = "a long unique passphrase 123"
	prefix, suffix := sha1Parts(pw)
	fake := &fakeBreachService{status: 200, body: "0018A45C4D1DEF81644B54AB7F969B88D65:0\r\n" + suffix + ":42\r\nFFFFF00000000000000000000000000000A:3\r\n"}
	s := &Service{breach: fake, signInCfg: fakeSettings{settings.KeyBreachedPasswordCheck: true}}

	err := s.checkPassword(context.Background(), pw)
	var invalid *kernel.InvalidError
	if !errors.As(err, &invalid) || invalid.Code != kernel.CodeBreachedPassword {
		t.Fatalf("a breached password: %v", err)
	}
	if len(fake.asked) != 1 || !strings.HasSuffix(fake.asked[0], "/range/"+prefix) || strings.Contains(fake.asked[0], suffix) {
		t.Fatalf("the request leaked more than the prefix: %v", fake.asked)
	}
	if fake.header.Get("Add-Padding") != "true" {
		t.Error("the request did not ask for padding")
	}

	// A padded entry (count 0) is not a hit.
	fake.body = suffix + ":0\r\n"
	if err := s.checkPassword(context.Background(), pw); err != nil {
		t.Errorf("a padding entry counted as a breach: %v", err)
	}

	// Unreachable or failing: the password is accepted.
	fake.err = errors.New("no route to host")
	if err := s.checkPassword(context.Background(), pw); err != nil {
		t.Errorf("an unreachable service refused the password: %v", err)
	}
	fake.err, fake.status = nil, 503
	if err := s.checkPassword(context.Background(), pw); err != nil {
		t.Errorf("a failing service refused the password: %v", err)
	}
}

func TestBreachedPasswordCheckIsOffByDefault(t *testing.T) {
	fake := &fakeBreachService{status: 200, body: ""}
	s := &Service{breach: fake, signInCfg: fakeSettings{}}
	if err := s.checkPassword(context.Background(), "a long unique passphrase 123"); err != nil || len(fake.asked) != 0 {
		t.Fatalf("with the setting off the service was asked: %v %v", err, fake.asked)
	}
	s = &Service{breach: fake} // no settings connected
	if err := s.checkPassword(context.Background(), "a long unique passphrase 123"); err != nil || len(fake.asked) != 0 {
		t.Fatalf("without settings the service was asked: %v %v", err, fake.asked)
	}
}

func TestEnrolmentRoutes(t *testing.T) {
	for path, want := range map[string]bool{
		"/api/v1/auth/session":              true,
		"/api/v1/auth/sign-out":             true,
		"/api/v1/auth/two-factor/totp":      true,
		"/api/v1/auth/passkeys/options":     true,
		"/api/v1/auth/reauthenticate":       true,
		"/api/v1/tokens":                    false,
		"/api/v1/workspaces":                false,
		"/api/v1/admin/users":               false,
		"/api/v1/admin/recovery-kit/show":   false,
		"/api/v1/auth/identities":           true,
		"/api/v1/auth/identities/github":    false,
		"/api/v1/auth/passkeys/some-id":     false,
		"/api/v1/auth/two-factor/../tokens": false,
	} {
		r, _ := http.NewRequest(http.MethodGet, path, nil)
		if got := mayEnrol(r); got != want {
			t.Errorf("mayEnrol(%s) = %v, want %v", path, got, want)
		}
	}
}
