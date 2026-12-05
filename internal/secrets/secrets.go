// Package secrets encrypts values that the server must store and read back,
// such as webhook signing secrets, OAuth client secrets and MFA seeds
// (ARCHITECTURE.md §6). It uses XChaCha20-Poly1305, which needs no hardware
// AES support and so is fast on older Raspberry Pis, under a 32-byte key from
// DESKDB_SECRET_KEY or the file named by DESKDB_SECRET_KEY_FILE.
//
// Every sealed value starts with a header that names the key version, so a
// key can be rotated later: a new key gets a new version, values sealed under
// the old one still open, and they are re-sealed at leisure.
//
// Sealed value layout:
//
//	byte  0      format, currently 1
//	bytes 1..4   key version, big-endian
//	bytes 5..28  random 24-byte nonce
//	bytes 29..   ciphertext followed by the 16-byte tag
//
// The header and a caller-chosen context string are authenticated, so a value
// copied to another row or another purpose fails to open.
//
// The package never logs.
package secrets

import (
	"bytes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"

	"golang.org/x/crypto/chacha20poly1305"
)

// KeySize is the length of a key in bytes.
const KeySize = chacha20poly1305.KeySize

const (
	format     = 1
	headerSize = 1 + 4
	nonceSize  = chacha20poly1305.NonceSizeX
	overhead   = headerSize + nonceSize + chacha20poly1305.Overhead
)

var (
	// ErrNoKey is returned when a value must be sealed or opened but the
	// server has no key. Features that store secrets report it as a
	// configuration problem.
	ErrNoKey = errors.New("secrets: no key is configured; set DESKDB_SECRET_KEY or DESKDB_SECRET_KEY_FILE")
	// ErrUnknownKey is returned when a value was sealed under a key version
	// the keyring does not hold.
	ErrUnknownKey = errors.New("secrets: the value was sealed with a key that is not configured")
	// ErrTooLarge is returned when a value is too large to seal.
	ErrTooLarge = errors.New("secrets: the value is too large to seal")
	// ErrInvalid is returned for a value that is malformed, was sealed under
	// a different key or context, or was changed after sealing.
	ErrInvalid = errors.New("secrets: the value cannot be opened: wrong key, wrong context or tampered")
)

// Keyring seals with its current key and opens with any key it holds. A nil
// *Keyring is valid and holds no key: every operation returns ErrNoKey.
type Keyring struct {
	current uint32
	keys    map[uint32]cipher.AEAD
	// raw is the current key, kept only so that the recovery kit can show it
	// (KeyText). It is never logged.
	raw []byte
}

// NewKeyring returns a keyring that seals with key under version. Versions
// start at 1.
func NewKeyring(version uint32, key []byte) (*Keyring, error) {
	k := &Keyring{keys: map[uint32]cipher.AEAD{}}
	if err := k.add(version, key); err != nil {
		return nil, err
	}
	k.current = version
	k.raw = bytes.Clone(key)
	return k, nil
}

func (k *Keyring) add(version uint32, key []byte) error {
	if version == 0 {
		return errors.New("key version must be 1 or higher")
	}
	if len(key) != KeySize {
		return fmt.Errorf("key must be %d bytes, got %d", KeySize, len(key))
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return err
	}
	k.keys[version] = aead
	return nil
}

// Load builds the keyring from the configured key or key file. Both empty
// returns a nil keyring and no error: the server runs without encrypted
// secrets. Errors name the setting but never echo the key.
func Load(key, keyFile string) (*Keyring, error) {
	setting := "DESKDB_SECRET_KEY"
	switch {
	case key != "" && keyFile != "":
		return nil, errors.New("set only one of DESKDB_SECRET_KEY and DESKDB_SECRET_KEY_FILE")
	case keyFile != "":
		setting = "DESKDB_SECRET_KEY_FILE"
		raw, err := os.ReadFile(keyFile)
		if err != nil {
			return nil, fmt.Errorf("DESKDB_SECRET_KEY_FILE: %w", err)
		}
		key = strings.TrimSpace(string(raw))
		if key == "" {
			return nil, fmt.Errorf("DESKDB_SECRET_KEY_FILE: %s is empty", keyFile)
		}
	case key == "":
		return nil, nil
	}
	version, raw, err := ParseKey(key)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", setting, err)
	}
	return NewKeyring(version, raw)
}

// ParseKey reads a key written as "[version:]key", where key is 32 bytes in
// base64 (standard or URL alphabet, padding optional) or 64 hex digits, and
// version defaults to 1.
func ParseKey(s string) (uint32, []byte, error) {
	s = strings.TrimSpace(s)
	version := uint32(1)
	if v, rest, ok := strings.Cut(s, ":"); ok {
		n, err := strconv.ParseUint(v, 10, 31)
		if err != nil || n == 0 {
			return 0, nil, errors.New("the key version before the colon must be a whole number from 1")
		}
		version, s = uint32(n), rest
	}
	if len(s) == 2*KeySize {
		if b, err := hex.DecodeString(s); err == nil {
			return version, b, nil
		}
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			if len(b) != KeySize {
				return 0, nil, fmt.Errorf("the key must be %d bytes, got %d; generate one with `deskdb secret-key`", KeySize, len(b))
			}
			return version, b, nil
		}
	}
	return 0, nil, errors.New("the key must be base64 or hex; generate one with `deskdb secret-key`")
}

// GenerateKey returns a new random key in the form ParseKey reads.
func GenerateKey() string {
	b := make([]byte, KeySize)
	_, _ = rand.Read(b) // crypto/rand.Read never fails.
	return base64.StdEncoding.EncodeToString(b)
}

// Version is the key version new values are sealed with, or 0 without a key.
func (k *Keyring) Version() uint32 {
	if k == nil {
		return 0
	}
	return k.current
}

// Has reports whether the keyring holds a key version.
func (k *Keyring) Has(version uint32) bool {
	if k == nil {
		return false
	}
	_, ok := k.keys[version]
	return ok
}

// Seal encrypts plaintext under the current key. context binds the value to
// its purpose and owner, for example "webhook:<id>:secret"; the same context
// must be passed to Open.
func (k *Keyring) Seal(plaintext []byte, context string) ([]byte, error) {
	if k == nil {
		return nil, ErrNoKey
	}
	if len(plaintext) > math.MaxInt-overhead {
		return nil, ErrTooLarge
	}
	out := make([]byte, headerSize+nonceSize, overhead+len(plaintext))
	out[0] = format
	binary.BigEndian.PutUint32(out[1:headerSize], k.current)
	_, _ = rand.Read(out[headerSize:]) // crypto/rand.Read never fails.
	nonce := out[headerSize : headerSize+nonceSize]
	return k.keys[k.current].Seal(out, nonce, plaintext, additional(out[:headerSize], context)), nil
}

// Open decrypts a value Seal produced with the same context.
func (k *Keyring) Open(sealed []byte, context string) ([]byte, error) {
	if k == nil {
		return nil, ErrNoKey
	}
	version, err := KeyVersion(sealed)
	if err != nil {
		return nil, err
	}
	aead, ok := k.keys[version]
	if !ok {
		return nil, fmt.Errorf("%w (version %d)", ErrUnknownKey, version)
	}
	nonce := sealed[headerSize : headerSize+nonceSize]
	plain, err := aead.Open(nil, nonce, sealed[headerSize+nonceSize:], additional(sealed[:headerSize], context))
	if err != nil {
		return nil, ErrInvalid
	}
	return plain, nil
}

// KeyVersion reads the key version from a sealed value without opening it,
// so a rotation can find the values that still use an old key.
func KeyVersion(sealed []byte) (uint32, error) {
	if len(sealed) < overhead || sealed[0] != format {
		return 0, ErrInvalid
	}
	return binary.BigEndian.Uint32(sealed[1:headerSize]), nil
}

func additional(header []byte, context string) []byte {
	ad := make([]byte, 0, len(header)+len(context))
	ad = append(ad, header...)
	return append(ad, context...)
}

// KeyText is the current key in the form ParseKey reads and DESKDB_SECRET_KEY
// accepts: base64, with a "version:" prefix when the version is not 1. It
// exists for the recovery kit; callers must never log it.
func (k *Keyring) KeyText() string {
	if k == nil || k.raw == nil {
		return ""
	}
	text := base64.StdEncoding.EncodeToString(k.raw)
	if k.current != 1 {
		return strconv.FormatUint(uint64(k.current), 10) + ":" + text
	}
	return text
}
