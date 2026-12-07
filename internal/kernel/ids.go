package kernel

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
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

// NewIDs returns n ids in increasing order. A batch of rows that are stored
// together, as a copied table's records are, thereby keeps its order when it
// is read back sorted by id, which is how a page of records is ordered by
// default.
//
// Two ids made in the same millisecond are in no particular order on their
// own, since their random part decides. When that happens the later one counts
// on from the earlier instead, which a version 7 generator may do.
func NewIDs(n int) []uuid.UUID {
	out := make([]uuid.UUID, n)
	for i := range out {
		out[i] = NewID()
		if i > 0 && bytes.Compare(out[i][:], out[i-1][:]) <= 0 {
			out[i] = countOn(out[i-1])
		}
	}
	return out
}

// countOn returns the id that sorts right after id: its random part one
// higher, with the timestamp, the version and the variant kept. The version
// lives in the low nibble of byte 6 and the variant in the high two bits of
// byte 8; neither counts.
func countOn(id uuid.UUID) uuid.UUID {
	const variantBits = 0x3f
	for i := len(id) - 1; i >= 0; i-- {
		switch {
		case i == 6:
			if id[i]&0x0f == 0x0f {
				id[i] &= 0xf0
				continue
			}
		case i == 8:
			if id[i]&variantBits == variantBits {
				id[i] &= 0xc0
				continue
			}
		case id[i] == 0xff:
			id[i] = 0
			continue
		}
		id[i]++
		return id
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

// NewToken returns a new secret: the prefix and 256 random bits as URL-safe
// base64, together with the digest the secret is stored under. The secret is
// shown to a client once; only the digest is kept.
func NewToken(prefix string) (token string, digest []byte, err error) {
	raw := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		return "", nil, fmt.Errorf("kernel: cannot read entropy: %w", err)
	}
	token = prefix + base64.RawURLEncoding.EncodeToString(raw)
	return token, TokenDigest(token), nil
}

// TokenDigest is the stored form of a token: its SHA-256. A token is 256
// random bits, so a fast hash is right: there is nothing to guess.
func TokenDigest(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// Masked replaces a secret with a form safe to log: its last four characters.
func Masked(secret string) string {
	if len(secret) <= 4 {
		return "****"
	}
	return "****" + secret[len(secret)-4:]
}
