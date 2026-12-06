package secrets

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// Pseudonyms (M6-A20, docs/PERMISSIONS.md "Reduced forms"). A pseudonym is a
// stable code for a value, made with HMAC-SHA-256 under a key that is
// derived, with HKDF, from the instance key for one field of one base. The
// same value therefore has different codes in different fields and in
// different bases, and a base that is forked or copied (new base and field
// ids) gets new codes. Without the instance key a code cannot be recomputed
// or reversed. A pseudonym is still personal data: whoever knows one
// person's record can find the same code in other records of the field.
//
// The derivation uses the current key of the keyring. Rotating the key gives
// new codes.

// pseudonymInfo is the HKDF context of the derivation. The version lets a
// later change of the scheme give other keys.
const pseudonymInfo = "deskdb pseudonym v1"

// PseudonymPrefix starts every code; a code is the prefix and CodeLength
// upper-case hexadecimal digits.
const (
	PseudonymPrefix = "P-"
	CodeLength      = 10
)

// hmacBlock is the block size of SHA-256, which HMAC pads its key to.
const hmacBlock = 64

// PseudonymKey is the key of one field of one base. It is derived from the
// instance key, so it needs no storage and follows the instance key. A
// keyring without a key returns ErrNoKey.
type PseudonymKey struct {
	key []byte
}

// PseudonymKey derives the key for the given base and field (as text, for
// example their ids) from the keyring's current key.
func (k *Keyring) PseudonymKey(baseID, fieldID string) (PseudonymKey, error) {
	if k == nil || len(k.raw) == 0 {
		return PseudonymKey{}, ErrNoKey
	}
	key, err := hkdf.Key(sha256.New, k.raw, nil, pseudonymInfo+"/base/"+baseID+"/field/"+fieldID, sha256.Size)
	if err != nil {
		return PseudonymKey{}, err
	}
	return PseudonymKey{key: key}, nil
}

// Code returns the pseudonym of a value.
func (p PseudonymKey) Code(value string) string {
	mac := hmac.New(sha256.New, p.key)
	mac.Write([]byte(value))
	return PseudonymPrefix + strings.ToUpper(hex.EncodeToString(mac.Sum(nil)))[:CodeLength]
}

// Pads returns the inner and outer padded keys of HMAC-SHA-256, so that
// PostgreSQL can compute the same code over a column with its sha256
// function: sha256(outer || sha256(inner || value)) is the HMAC. The code is
// the upper-case hexadecimal form of its first CodeLength digits.
func (p PseudonymKey) Pads() (inner, outer []byte) {
	block := make([]byte, hmacBlock)
	copy(block, p.key)
	inner, outer = make([]byte, hmacBlock), make([]byte, hmacBlock)
	for i, b := range block {
		inner[i], outer[i] = b^0x36, b^0x5c
	}
	return inner, outer
}

// IsCode reports whether s has the form of a pseudonym.
func IsCode(s string) bool {
	if len(s) != len(PseudonymPrefix)+CodeLength || !strings.HasPrefix(s, PseudonymPrefix) {
		return false
	}
	for _, c := range s[len(PseudonymPrefix):] {
		if (c < '0' || c > '9') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}
