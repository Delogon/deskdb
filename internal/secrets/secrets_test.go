package secrets

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testKey(b byte) []byte { return bytes.Repeat([]byte{b}, KeySize) }

func mustKeyring(t *testing.T, version uint32, key []byte) *Keyring {
	t.Helper()
	k, err := NewKeyring(version, key)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestSealOpen(t *testing.T) {
	k := mustKeyring(t, 1, testKey(1))
	sealed, err := k.Seal([]byte("whsec_abc"), "webhook:1:secret")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("whsec_abc")) {
		t.Fatal("the sealed value contains the plaintext")
	}
	if len(sealed) != overhead+len("whsec_abc") {
		t.Fatalf("sealed length = %d", len(sealed))
	}
	got, err := k.Open(sealed, "webhook:1:secret")
	if err != nil || string(got) != "whsec_abc" {
		t.Fatalf("Open = %q, %v", got, err)
	}

	again, _ := k.Seal([]byte("whsec_abc"), "webhook:1:secret")
	if bytes.Equal(sealed, again) {
		t.Fatal("two seals of the same value are identical; the nonce is not random")
	}

	empty, err := k.Seal(nil, "c")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := k.Open(empty, "c"); err != nil || len(got) != 0 {
		t.Fatalf("empty value: %q, %v", got, err)
	}
}

func TestKeyVersionTag(t *testing.T) {
	k := mustKeyring(t, 7, testKey(1))
	sealed, _ := k.Seal([]byte("x"), "c")
	if v, err := KeyVersion(sealed); err != nil || v != 7 {
		t.Fatalf("KeyVersion = %d, %v", v, err)
	}

	// A keyring with only another version cannot open it, and says so.
	other := mustKeyring(t, 8, testKey(1))
	if _, err := other.Open(sealed, "c"); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("err = %v, want ErrUnknownKey", err)
	}

	// Rewriting the version byte to one the keyring has fails
	// authentication, because the header is authenticated.
	forged := bytes.Clone(sealed)
	forged[4] = 8
	if _, err := other.Open(forged, "c"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("forged version: err = %v, want ErrInvalid", err)
	}
}

func TestWrongKey(t *testing.T) {
	sealed, _ := mustKeyring(t, 1, testKey(1)).Seal([]byte("secret"), "c")
	if _, err := mustKeyring(t, 1, testKey(2)).Open(sealed, "c"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
}

func TestWrongContext(t *testing.T) {
	k := mustKeyring(t, 1, testKey(1))
	sealed, _ := k.Seal([]byte("secret"), "webhook:1:secret")
	if _, err := k.Open(sealed, "webhook:2:secret"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
}

func TestTamperedCiphertext(t *testing.T) {
	k := mustKeyring(t, 1, testKey(1))
	sealed, _ := k.Seal([]byte("secret value"), "c")
	for i := range sealed {
		changed := bytes.Clone(sealed)
		changed[i] ^= 0x01
		if _, err := k.Open(changed, "c"); err == nil {
			t.Fatalf("a value with byte %d flipped opened", i)
		}
	}
	for _, cut := range []int{0, 1, headerSize, headerSize + nonceSize, len(sealed) - 1} {
		if _, err := k.Open(sealed[:cut], "c"); !errors.Is(err, ErrInvalid) {
			t.Fatalf("truncated to %d: err = %v, want ErrInvalid", cut, err)
		}
	}
	if _, err := k.Open(append(bytes.Clone(sealed), 0), "c"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("extended: err = %v, want ErrInvalid", err)
	}
}

func TestNilKeyring(t *testing.T) {
	var k *Keyring
	if _, err := k.Seal([]byte("x"), "c"); !errors.Is(err, ErrNoKey) {
		t.Fatalf("Seal: err = %v", err)
	}
	if _, err := k.Open([]byte("x"), "c"); !errors.Is(err, ErrNoKey) {
		t.Fatalf("Open: err = %v", err)
	}
	if k.Version() != 0 || k.Has(1) {
		t.Fatal("a nil keyring reports a key")
	}
}

func TestParseKey(t *testing.T) {
	raw := testKey(0xAB)
	for _, in := range []string{
		base64.StdEncoding.EncodeToString(raw),
		base64.RawStdEncoding.EncodeToString(raw),
		base64.URLEncoding.EncodeToString(raw),
		base64.RawURLEncoding.EncodeToString(raw),
		hex.EncodeToString(raw),
		"  " + base64.StdEncoding.EncodeToString(raw) + "\n",
	} {
		v, b, err := ParseKey(in)
		if err != nil || v != 1 || !bytes.Equal(b, raw) {
			t.Errorf("ParseKey(%q) = %d, %x, %v", in, v, b, err)
		}
	}
	v, b, err := ParseKey("3:" + base64.StdEncoding.EncodeToString(raw))
	if err != nil || v != 3 || !bytes.Equal(b, raw) {
		t.Fatalf("versioned: %d, %v", v, err)
	}

	short := base64.StdEncoding.EncodeToString(raw[:16])
	for _, in := range []string{"", "not a key!", short, "0:" + base64.StdEncoding.EncodeToString(raw), "x:" + short} {
		_, _, err := ParseKey(in)
		if err == nil {
			t.Errorf("ParseKey(%q) accepted", in)
			continue
		}
		if in != "" && strings.Contains(err.Error(), in) {
			t.Errorf("the error repeats the key: %v", err)
		}
	}

	if _, b, err := ParseKey(GenerateKey()); err != nil || len(b) != KeySize {
		t.Fatalf("a generated key does not parse: %v", err)
	}
	if a, b := GenerateKey(), GenerateKey(); a == b {
		t.Fatal("generated keys repeat")
	}
}

func TestLoad(t *testing.T) {
	key := GenerateKey()

	k, err := Load("", "")
	if err != nil || k != nil {
		t.Fatalf("no key: %v, %v", k, err)
	}
	if k, err := Load(key, ""); err != nil || k.Version() != 1 {
		t.Fatalf("from the variable: %v", err)
	}

	file := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(file, []byte(key+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fromFile, err := Load("", file)
	if err != nil {
		t.Fatal(err)
	}
	fromVar, _ := Load(key, "")
	sealed, _ := fromVar.Seal([]byte("x"), "c")
	if _, err := fromFile.Open(sealed, "c"); err != nil {
		t.Fatalf("the file and the variable give different keys: %v", err)
	}

	if _, err := Load(key, file); err == nil {
		t.Fatal("both settings accepted")
	}
	if _, err := Load("", filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("a missing key file accepted")
	}
	emptyFile := filepath.Join(t.TempDir(), "empty")
	_ = os.WriteFile(emptyFile, nil, 0o600)
	if _, err := Load("", emptyFile); err == nil {
		t.Fatal("an empty key file accepted")
	}
	if _, err := Load("tooshort", ""); err == nil || !strings.Contains(err.Error(), "DESKDB_SECRET_KEY") {
		t.Fatalf("a bad key: err = %v, want it to name the setting", err)
	}
}
