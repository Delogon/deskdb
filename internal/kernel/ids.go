package kernel

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"

	"github.com/google/uuid"
)

// NewID returns a time-ordered UUIDv7. Records sort by creation time without a
// separate sort key, and the ids are not guessable in sequence.
func NewID() uuid.UUID {
	id, err := uuid.NewV7()
	if err != nil {
		// NewV7 only fails when the operating system refuses to supply entropy.
		panic("kernel: cannot generate id: " + err.Error())
	}
	return id
}

// shortAlphabet leaves out characters that are easy to confuse: i, l, o, 0, 1.
const shortAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"

// shortLimit is the largest multiple of len(shortAlphabet) that fits in a byte.
// Bytes at or above it are rejected so every character is equally likely.
const shortLimit = 256 - 256%len(shortAlphabet)

// NewShortID returns a random identifier of the given length from shortAlphabet.
func NewShortID(n int) (string, error) {
	if n <= 0 {
		return "", errors.New("kernel: id length must be positive")
	}
	out := make([]byte, 0, n)
	buf := make([]byte, n)
	for len(out) < n {
		chunk := buf[:n-len(out)]
		if _, err := io.ReadFull(rand.Reader, chunk); err != nil {
			return "", fmt.Errorf("kernel: cannot read entropy: %w", err)
		}
		for _, b := range chunk {
			if int(b) < shortLimit {
				out = append(out, shortAlphabet[int(b)%len(shortAlphabet)])
			}
		}
	}
	return string(out), nil
}

// NewToken returns 256 random bits as a URL-safe string, together with the raw
// bytes. A token is shown to a client once; only a hash of the raw bytes is
// stored.
func NewToken() (string, []byte, error) {
	raw := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		return "", nil, fmt.Errorf("kernel: cannot read entropy: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), raw, nil
}

// Masked replaces a secret with a form safe to log: its last four characters.
func Masked(secret string) string {
	if len(secret) <= 4 {
		return "****"
	}
	return "****" + secret[len(secret)-4:]
}
