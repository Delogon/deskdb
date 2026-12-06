package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"

	"github.com/Delogon/deskdb/internal/kernel"
)

// Argon2id parameters. Memory is the main cost of a guess: 64 MiB is more than
// three times the OWASP minimum and still takes well under a second on a
// Raspberry Pi.
const (
	argonMemoryKiB  = 64 * 1024
	argonIterations = 2
	argonLanes      = 1
	saltLength      = 16
	keyLength       = 32
	maxStoredMemory = 1 << 20 // 1 GiB in KiB: a hash asking for more is corrupt or hostile
	maxStoredRounds = 16
)

// Password limits. The maximum keeps an oversized input from costing time and
// memory.
const (
	MinPasswordLength = 12
	MaxPasswordLength = 256
)

var errMalformedHash = errors.New("auth: malformed password hash")

// ValidatePassword applies the password policy. It asks for length and refuses
// the common passwords on the built-in block list, but has no composition
// rules, because they push people towards predictable patterns. The online
// breach check, which the admin turns on, is Service.checkPassword.
func ValidatePassword(password string) error {
	switch n := len(password); {
	case n < MinPasswordLength:
		return kernel.Invalid(fmt.Sprintf("The password must have at least %d characters.", MinPasswordLength))
	case n > MaxPasswordLength:
		return kernel.Invalid(fmt.Sprintf("The password must have at most %d characters.", MaxPasswordLength))
	case strings.TrimSpace(password) == "":
		return kernel.Invalid("The password must not consist only of spaces.")
	case IsCommonPassword(password):
		return errCommonPassword()
	}
	return nil
}

// hashPassword derives an Argon2id hash in PHC string format.
func hashPassword(password string) (string, error) {
	salt := make([]byte, saltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("auth: cannot read entropy: %w", err)
	}
	key := argon2.IDKey([]byte(password), salt, argonIterations, argonMemoryKiB, argonLanes, keyLength)
	argonDone()
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemoryKiB, argonIterations, argonLanes,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key)), nil
}

// verifyPassword reports whether the password matches a stored hash. The
// comparison runs in constant time.
func verifyPassword(encoded, password string) bool {
	p, err := decodeHash(encoded)
	if err != nil {
		return false
	}
	got := argon2.IDKey([]byte(password), p.salt, p.iterations, p.memory, p.lanes, uint32(len(p.key)))
	argonDone()
	return subtle.ConstantTimeCompare(got, p.key) == 1
}

type argonParams struct {
	memory, iterations uint32
	lanes              uint8
	salt, key          []byte
}

// decodeHash parses a PHC string such as
// $argon2id$v=19$m=65536,t=2,p=1$<salt>$<key>.
func decodeHash(encoded string) (argonParams, error) {
	var p argonParams
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return p, errMalformedHash
	}
	if parts[2] != "v="+strconv.Itoa(argon2.Version) {
		return p, errMalformedHash
	}
	for _, field := range strings.Split(parts[3], ",") {
		name, value, found := strings.Cut(field, "=")
		if !found {
			return p, errMalformedHash
		}
		n, err := strconv.ParseUint(value, 10, 32)
		if err != nil || n < 1 {
			return p, errMalformedHash
		}
		switch name {
		case "m":
			p.memory = uint32(n)
		case "t":
			p.iterations = uint32(n)
		case "p":
			if n > 255 {
				return p, errMalformedHash
			}
			p.lanes = uint8(n)
		default:
			return p, errMalformedHash
		}
	}
	if p.memory == 0 || p.iterations == 0 || p.lanes == 0 ||
		p.memory > maxStoredMemory || p.iterations > maxStoredRounds {
		return argonParams{}, errMalformedHash
	}
	var err error
	if p.salt, err = base64.RawStdEncoding.DecodeString(parts[4]); err != nil || len(p.salt) < 8 {
		return argonParams{}, errMalformedHash
	}
	if p.key, err = base64.RawStdEncoding.DecodeString(parts[5]); err != nil || len(p.key) < 16 {
		return argonParams{}, errMalformedHash
	}
	return p, nil
}

// argonRelease is how long after the last hash the memory goes back.
const argonRelease = 2 * time.Second

var (
	argonMu    sync.Mutex
	argonTimer *time.Timer
)

// argonDone hands the memory of finished hashes back to the operating system
// once hashing has paused. Each hash takes argonMemoryKiB (64 MiB) that is
// garbage the moment it returns, but the Go runtime keeps freed pages for
// reuse: without this, the one hash made at startup alone held the idle
// process at about 100 MB, against the 47 MB budget in ARCHITECTURE.md §7.
func argonDone() {
	argonMu.Lock()
	defer argonMu.Unlock()
	if argonTimer != nil {
		argonTimer.Reset(argonRelease)
		return
	}
	argonTimer = time.AfterFunc(argonRelease, debug.FreeOSMemory)
}
