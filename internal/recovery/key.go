// Package recovery holds the recovery key of an instance and the recovery kit
// that carries it (M5-S03, docs/admin/backup-checklist.md).
//
// The recovery key is 256 random bits. It wraps the keys that encrypt backup
// archives, so that an archive and the kit are enough to restore on a new
// machine. The key is stored sealed with the instance secret key; the kit is
// a text file that holds the secret key and the recovery key. Only symmetric
// cryptography is used (XChaCha20-Poly1305).
//
// The package never logs and never audits key material.
package recovery

import (
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/chacha20poly1305"
)

// KeySize is the size of a recovery key in bytes.
const KeySize = 32

// keyPrefix starts the text form of a recovery key, so that a key is
// recognisable in a kit and cannot be mistaken for the secret key.
const keyPrefix = "deskdb-rk1-"

var (
	// ErrNoKey is returned when the instance has no recovery key yet.
	ErrNoKey = errors.New("recovery: this instance has no recovery key")
	// ErrWrongKey is returned when a wrapped key does not open with the key,
	// the context, or because it was changed.
	ErrWrongKey = errors.New("recovery: the recovery key does not open this value")
)

// Key is a recovery key.
type Key struct{ b [KeySize]byte }

// GenerateKey returns a new random recovery key.
func GenerateKey() (*Key, error) {
	k := &Key{}
	if _, err := rand.Read(k.b[:]); err != nil {
		return nil, fmt.Errorf("recovery: generate key: %w", err)
	}
	return k, nil
}

// ParseKey reads the text form: "deskdb-rk1-" and the 32 bytes in unpadded
// URL-safe base64. Surrounding whitespace is ignored.
func ParseKey(s string) (*Key, error) {
	s = strings.TrimSpace(s)
	rest, ok := strings.CutPrefix(s, keyPrefix)
	if !ok {
		return nil, errors.New("recovery: not a recovery key (it starts with " + keyPrefix + ")")
	}
	raw, err := base64.RawURLEncoding.DecodeString(rest)
	if err != nil || len(raw) != KeySize {
		return nil, errors.New("recovery: the recovery key is damaged or incomplete")
	}
	k := &Key{}
	copy(k.b[:], raw)
	return k, nil
}

// String is the text form ParseKey reads. It is key material: never log it.
func (k *Key) String() string {
	return keyPrefix + base64.RawURLEncoding.EncodeToString(k.b[:])
}

// GoString keeps the key out of %#v output.
func (k *Key) GoString() string { return "recovery.Key{}" }

// Format keeps the key out of %v and %+v output; String is the one way out.
func (k *Key) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte("recovery.Key{}")) }

// ID names the key without revealing it: 16 hex characters of a SHA-256 over
// the key with a fixed label. An archive header carries it so that the right
// key can be found.
func (k *Key) ID() string {
	h := sha256.New()
	h.Write([]byte("deskdb.recovery_key.id\x00"))
	h.Write(k.b[:])
	return hex.EncodeToString(h.Sum(nil)[:8])
}

func (k *Key) aead() (cipher.AEAD, error) { return chacha20poly1305.NewX(k.b[:]) }

func wrapAD(context string) []byte { return []byte("deskdb.recovery_wrap\x00" + context) }

// Wrap encrypts dataKey with the recovery key. context binds the result to its
// purpose, for example "deskdb.backup_archive". The random 24-byte nonce comes
// first in the result.
func (k *Key) Wrap(dataKey []byte, context string) ([]byte, error) {
	aead, err := k.aead()
	if err != nil {
		return nil, err
	}
	out := make([]byte, aead.NonceSize(), aead.NonceSize()+len(dataKey)+aead.Overhead())
	if _, err := rand.Read(out); err != nil {
		return nil, fmt.Errorf("recovery: nonce: %w", err)
	}
	return aead.Seal(out, out[:aead.NonceSize()], dataKey, wrapAD(context)), nil
}

// Unwrap reverses Wrap. It returns ErrWrongKey when the key or the context is
// not the one that wrapped the value.
func (k *Key) Unwrap(wrapped []byte, context string) ([]byte, error) {
	aead, err := k.aead()
	if err != nil {
		return nil, err
	}
	if len(wrapped) < aead.NonceSize()+aead.Overhead() {
		return nil, ErrWrongKey
	}
	plain, err := aead.Open(nil, wrapped[:aead.NonceSize()], wrapped[aead.NonceSize():], wrapAD(context))
	if err != nil {
		return nil, ErrWrongKey
	}
	return plain, nil
}
