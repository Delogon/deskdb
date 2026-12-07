package webhooks

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"github.com/Delogon/deskdb/internal/kernel"
	"strconv"
	"strings"
	"time"
)

// Request headers. docs/WEBHOOKS.md describes them for receivers.
const (
	HeaderDelivery  = "Deskdb-Delivery"
	HeaderEvent     = "Deskdb-Event"
	HeaderWebhook   = "Deskdb-Webhook"
	HeaderTimestamp = "Deskdb-Timestamp"
	HeaderSignature = "Deskdb-Signature"
	// HeaderIdempotency carries the delivery id again under the name many
	// receivers already look for.
	HeaderIdempotency = "Idempotency-Key"
)

// secretPrefix marks a webhook signing secret, so one that leaks is easy to
// recognise.
const secretPrefix = "whsec_"

// NewSigningSecret returns a new signing secret: the prefix and 256 random
// bits. Alerts' webhook channel signs with the same format.
func NewSigningSecret() (string, error) {
	secret, _, err := kernel.NewToken(secretPrefix)
	return secret, err
}

// hint is the end of a secret, enough to tell two apart.
func hint(secret string) string {
	if len(secret) <= 4 {
		return ""
	}
	return secret[len(secret)-4:]
}

// Sign returns the signature header value for a body sent at timestamp:
// "v1=" and the hex HMAC-SHA256, keyed with the whole secret, of the
// timestamp in Unix seconds, a full stop and the body.
func Sign(secret string, timestamp int64, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strconv.FormatInt(timestamp, 10)))
	mac.Write([]byte{'.'})
	mac.Write(body)
	return "v1=" + hex.EncodeToString(mac.Sum(nil))
}

// Errors of Verify.
var (
	ErrBadSignature = errors.New("webhooks: the signature does not match")
	ErrStale        = errors.New("webhooks: the timestamp is too old or in the future")
)

// Verify checks a request as a receiver should: the signature header must
// hold a v1 signature of the body at the timestamp header, and the timestamp
// must be within tolerance of now. It is what docs/WEBHOOKS.md describes, in
// Go, and what the tests use.
func Verify(secret, signatureHeader, timestampHeader string, body []byte, now time.Time, tolerance time.Duration) error {
	ts, err := strconv.ParseInt(strings.TrimSpace(timestampHeader), 10, 64)
	if err != nil {
		return ErrBadSignature
	}
	if d := now.Sub(time.Unix(ts, 0)); d > tolerance || d < -tolerance {
		return ErrStale
	}
	want := Sign(secret, ts, body)
	// The header may carry several signatures separated by commas or spaces.
	for _, part := range strings.FieldsFunc(signatureHeader, func(r rune) bool { return r == ',' || r == ' ' }) {
		if hmac.Equal([]byte(part), []byte(want)) {
			return nil
		}
	}
	return ErrBadSignature
}
