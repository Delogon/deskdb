package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" // #nosec G505 -- RFC 6238 TOTP is HMAC-SHA1, which every authenticator app implements.
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"image/color"
	"net/url"
	"strings"
	"time"

	"github.com/boombuler/barcode/qr"
)

// Time-based one-time passwords (RFC 6238) with the parameters every
// authenticator app supports: HMAC-SHA1, six digits, a 30-second step. The
// standard library does the work; a code is the HMAC of the step number.

const (
	totpDigits     = 6
	totpPeriod     = 30
	totpSecretSize = 20 // 160 bits, as RFC 4226 recommends
	// totpSkew is how many steps before and after the current one are still
	// accepted, for a phone whose clock is a little off.
	totpSkew = 1
)

var totpEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// newTOTPSecret returns a fresh random secret.
func newTOTPSecret() ([]byte, error) {
	secret := make([]byte, totpSecretSize)
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("auth: cannot read entropy: %w", err)
	}
	return secret, nil
}

// totpStep is the time step a moment falls in.
func totpStep(at time.Time) int64 { return at.Unix() / totpPeriod }

// totpCode is the code for one time step.
func totpCode(secret []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step)) // #nosec G115 -- steps are positive.
	mac := hmac.New(sha1.New, secret)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff
	return fmt.Sprintf("%0*d", totpDigits, value%1_000_000)
}

// normalizeCode strips the spaces and dashes people type into a code.
func normalizeCode(code string) string {
	return strings.Map(func(r rune) rune {
		if r == ' ' || r == '-' || r == '\t' {
			return -1
		}
		return r
	}, strings.TrimSpace(code))
}

// matchTOTP returns the step whose code equals code, looking at the steps
// around now, and whether one did. Steps at or before notAfter are never
// matched, so a code that was used once is refused the second time.
func matchTOTP(secret []byte, code string, now time.Time, notAfter int64) (int64, bool) {
	code = normalizeCode(code)
	if len(code) != totpDigits {
		return 0, false
	}
	current := totpStep(now)
	found, step := false, int64(0)
	// Every candidate is compared, so the time taken does not say which one
	// matched.
	for delta := int64(-totpSkew); delta <= totpSkew; delta++ {
		s := current + delta
		if s <= notAfter {
			continue
		}
		if hmac.Equal([]byte(totpCode(secret, s)), []byte(code)) && !found {
			found, step = true, s
		}
	}
	return step, found
}

// totpURI is the otpauth:// address an authenticator app reads from the QR
// code. The issuer names this server, so two installations are told apart.
func totpURI(issuer, account string, secret []byte) string {
	label := url.PathEscape(issuer) + ":" + url.PathEscape(account)
	q := url.Values{}
	q.Set("secret", totpEncoding.EncodeToString(secret))
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", fmt.Sprint(totpDigits))
	q.Set("period", fmt.Sprint(totpPeriod))
	return "otpauth://totp/" + label + "?" + q.Encode()
}

// qrSVG draws text as a QR code in an SVG image, returned as a data URL for
// an <img>. Every dark module is one unit square, with the four-module quiet
// zone the standard asks for.
func qrSVG(text string) (string, error) {
	code, err := qr.Encode(text, qr.M, qr.Auto)
	if err != nil {
		return "", fmt.Errorf("auth: draw the QR code: %w", err)
	}
	const quiet = 4
	b := code.Bounds()
	size := b.Dx() + 2*quiet
	var path strings.Builder
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if gray, ok := color.GrayModel.Convert(code.At(x, y)).(color.Gray); ok && gray.Y < 128 {
				fmt.Fprintf(&path, "M%d %dh1v1h-1z", x-b.Min.X+quiet, y-b.Min.Y+quiet)
			}
		}
	}
	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges">`+
		`<rect width="%d" height="%d" fill="#fff"/><path fill="#000" d="%s"/></svg>`,
		size, size, size, size, path.String())
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg)), nil
}
