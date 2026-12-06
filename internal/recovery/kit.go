package recovery

import (
	"bufio"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// Kit is what an administrator keeps outside the server: with the kit and a
// backup archive, an instance can be restored on a new machine.
type Kit struct {
	Instance    string
	Created     time.Time
	SecretKey   string
	RecoveryKey *Key
	CheckCode   string
	// SigningKey is the public half of the instance's signing key (M5-S15), as
	// pqsign.PublicKeys.Text writes it, and SigningKeyID its fingerprint. Empty
	// in a kit made before signing existed.
	SigningKey   string
	SigningKeyID string
}

// crockford is the base32 alphabet without I, L, O and U: no letter is
// mistaken for a digit when the code is typed from paper.
const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// CheckCode is the short code the administrator types to show that the kit
// was saved and is readable: 8 characters, "XXXX-XXXX", from an HMAC over the
// secret key under the recovery key. It changes when either key changes.
func CheckCode(secretKey string, rk *Key) string {
	mac := hmac.New(sha256.New, rk.b[:])
	mac.Write([]byte("deskdb.kit.check\x00" + secretKey))
	sum := mac.Sum(nil)
	var bits uint64
	for _, b := range sum[:5] {
		bits = bits<<8 | uint64(b)
	}
	var out [9]byte
	for i := 0; i < 8; i++ {
		out[i+i/4] = crockford[(bits>>(35-5*uint(i)))&31]
	}
	out[4] = '-'
	return string(out[:])
}

// NormalizeCode upper-cases a typed check code and drops the dash and spaces.
// Like Crockford's encoding it reads O as 0 and I and L as 1.
func NormalizeCode(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		switch r {
		case '-', ' ', '\t', '\r', '\n':
		case 'O':
			b.WriteRune('0')
		case 'I', 'L':
			b.WriteRune('1')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// CodesEqual compares two check codes, ignoring case, the dash and spaces.
func CodesEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(NormalizeCode(a)), []byte(NormalizeCode(b))) == 1
}

func codeHash(code string) []byte {
	sum := sha256.Sum256([]byte("deskdb.kit.check_hash\x00" + NormalizeCode(code)))
	return sum[:]
}

// Text is the kit as a plain text file. The labels "Secret key:",
// "Recovery key:" and "Check code:" are stable: ParseKit reads them.
func (k Kit) Text() string {
	var b strings.Builder
	w := func(format string, args ...any) { _, _ = fmt.Fprintf(&b, format+"\n", args...) }
	w("DeskDB recovery kit")
	w("===================")
	w("")
	w("Keep this file offline and apart from the server and its backups, for example")
	w("in a password manager or printed in a safe. Anyone who holds this file and a")
	w("backup archive can read the archive. Without it, an encrypted backup cannot")
	w("be restored after the server's disk is lost.")
	w("")
	w("Instance:      %s", k.Instance)
	w("Created:       %s", k.Created.UTC().Format(time.RFC3339))
	w("Secret key:    %s", k.SecretKey)
	w("Recovery key:  %s", k.RecoveryKey.String())
	w("Recovery key ID: %s", k.RecoveryKey.ID())
	w("Check code:    %s", k.CheckCode)
	if k.SigningKey != "" {
		// Public keys: they let a restore check where a backup came from. They
		// are not secret, and the long line is meant to be copied, not typed.
		w("Signing key ID: %s", k.SigningKeyID)
		w("Signing key:   %s", k.SigningKey)
	}
	w("")
	w("How to restore on a new machine")
	w("--------------------------------")
	w("1. Install DeskDB and an empty PostgreSQL database. Set DESKDB_OWNER_DATABASE_URL to")
	w("   the connection of the database owner role (deskdb_owner); restore does not work")
	w("   with the server's own role (deskdb_app). An install with a single database role")
	w("   sets DESKDB_DATABASE_URL instead. With compose, run the command of step 3 in the")
	w("   deskdb-maintain service: docker compose run --rm deskdb-maintain restore ...")
	w("2. Copy the backup archive to the machine.")
	w("3. Save this file as kit.txt and run:")
	w("       deskdb restore --kit kit.txt <archive>")
	w("   The archive's key is unwrapped with the recovery key from this file. The command")
	w("   also checks the archive's signature against the signing key below.")
	w("4. The restore writes the secret key from this file to secret.key in")
	w("   DESKDB_DATA_DIR itself on a fresh install, and says so before it asks you to")
	w("   confirm. Set the key yourself only if you run with a key of your own")
	w("   (DESKDB_SECRET_KEY, or a file named by DESKDB_SECRET_KEY_FILE) or if the target")
	w("   database already holds data: then restore stops and tells you. Stored")
	w("   passwords and credentials open only with this key.")
	w("")
	w("The signing key (Ed25519 and ML-DSA-65, both must verify) is public. `deskdb restore`")
	w("and `deskdb backup verify` read it from this file and refuse an archive that")
	w("another key signed. Archives written before signing existed are accepted with a")
	w("warning.")
	w("")
	w("If the recovery key is ever replaced (`deskdb kit rotate`), archives made")
	w("before the change still need the kit that was current then; keep old kits")
	w("until those archives are gone. A new kit must be saved and confirmed.")
	return b.String()
}

// ParseKit reads a kit written by Text. It tolerates CRLF line ends and
// surrounding whitespace, and needs at least the Recovery key line.
func ParseKit(r io.Reader) (*Kit, error) {
	var kit Kit
	var haveKey bool
	sc := bufio.NewScanner(io.LimitReader(r, 1<<20))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		label, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.ToLower(strings.TrimSpace(label)) {
		case "instance":
			if kit.Instance == "" {
				kit.Instance = value
			}
		case "created":
			if t, err := time.Parse(time.RFC3339, value); err == nil && kit.Created.IsZero() {
				kit.Created = t
			}
		case "secret key":
			if kit.SecretKey == "" {
				kit.SecretKey = value
			}
		case "recovery key":
			if haveKey {
				continue
			}
			key, err := ParseKey(value)
			if err != nil {
				return nil, err
			}
			kit.RecoveryKey, haveKey = key, true
		case "signing key id":
			if kit.SigningKeyID == "" {
				kit.SigningKeyID = value
			}
		case "signing key":
			if kit.SigningKey == "" {
				kit.SigningKey = strings.TrimSpace(line[strings.Index(line, ":")+1:])
			}
		case "check code":
			if kit.CheckCode == "" {
				kit.CheckCode = value
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("recovery: read the kit: %w", err)
	}
	if !haveKey {
		return nil, errors.New("recovery: the file has no \"Recovery key:\" line; is it a DeskDB recovery kit?")
	}
	return &kit, nil
}
