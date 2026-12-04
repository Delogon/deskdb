package backup

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/secrets"
)

func lowKDF(t *testing.T) {
	t.Helper()
	oldT, oldM := kdfTime, kdfMemoryKiB
	kdfTime, kdfMemoryKiB = 1, 64
	t.Cleanup(func() { kdfTime, kdfMemoryKiB = oldT, oldM })
}

func testKeyring(t *testing.T, seed byte) *secrets.Keyring {
	t.Helper()
	k, err := secrets.NewKeyring(1, bytes.Repeat([]byte{seed}, secrets.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func encrypt(t *testing.T, plain []byte, k KeySource) []byte {
	t.Helper()
	var out bytes.Buffer
	w, err := NewEncryptWriter(&out, k)
	if err != nil {
		t.Fatal(err)
	}
	// Uneven writes, so chunk boundaries fall inside writes.
	for rest := plain; len(rest) > 0; {
		n := min(len(rest), 10007)
		if _, err := w.Write(rest[:n]); err != nil {
			t.Fatal(err)
		}
		rest = rest[n:]
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func decrypt(enc []byte, k KeySource) ([]byte, error) {
	var out bytes.Buffer
	err := DecryptTo(&out, bytes.NewReader(enc), k)
	return out.Bytes(), err
}

func TestEncryptedArchivesRoundTrip(t *testing.T) {
	lowKDF(t)
	for _, size := range []int{0, 1, encChunkSize - 1, encChunkSize, encChunkSize + 1, 3*encChunkSize + 17, 3 * encChunkSize} {
		plain := make([]byte, size)
		_, _ = rand.Read(plain)
		for name, k := range map[string]KeySource{
			"passphrase":   {Passphrase: "correct horse"},
			"instance key": {Keyring: testKeyring(t, 7)},
		} {
			enc := encrypt(t, plain, k)
			if size >= 16 && bytes.Contains(enc, plain[:min(size, 64)]) {
				t.Fatalf("%s/%d: plaintext in the output", name, size)
			}
			got, err := decrypt(enc, k)
			if err != nil || !bytes.Equal(got, plain) {
				t.Fatalf("%s/%d: %v, equal %v", name, size, err, bytes.Equal(got, plain))
			}
		}
	}
}

func TestEncryptedArchiveHeaderIsDetected(t *testing.T) {
	lowKDF(t)
	enc := encrypt(t, []byte("hello"), KeySource{Passphrase: "pw"})
	h, ok, err := IsEncrypted(bytes.NewReader(enc))
	if err != nil || !ok || h.Mode != EncryptionPassphrase || h.KDF != "argon2id" {
		t.Fatalf("%+v %v %v", h, ok, err)
	}
	enc = encrypt(t, []byte("hello"), KeySource{Keyring: testKeyring(t, 1)})
	if h, ok, _ := IsEncrypted(bytes.NewReader(enc)); !ok || h.Mode != EncryptionInstanceKey {
		t.Fatalf("%+v %v", h, ok)
	}
	if _, ok, err := IsEncrypted(bytes.NewReader([]byte{0x1f, 0x8b, 8, 0, 0})); ok || err != nil {
		t.Fatalf("a gzip file looked encrypted: %v %v", ok, err)
	}
	if _, ok, err := IsEncrypted(bytes.NewReader(nil)); ok || err != nil {
		t.Fatalf("an empty file: %v %v", ok, err)
	}
}

func TestWrongKeysAreRefused(t *testing.T) {
	lowKDF(t)
	plain := bytes.Repeat([]byte("data"), 50000)
	enc := encrypt(t, plain, KeySource{Passphrase: "right"})
	if _, err := decrypt(enc, KeySource{Passphrase: "wrong"}); !errors.Is(err, ErrWrongKey) {
		t.Fatalf("wrong passphrase: %v", err)
	}
	if _, err := decrypt(enc, KeySource{}); err == nil || !strings.Contains(err.Error(), "passphrase") {
		t.Fatalf("no passphrase: %v", err)
	}
	enc = encrypt(t, plain, KeySource{Keyring: testKeyring(t, 1)})
	if _, err := decrypt(enc, KeySource{Keyring: testKeyring(t, 2)}); !errors.Is(err, ErrWrongKey) {
		t.Fatalf("wrong instance key: %v", err)
	}
	if _, err := decrypt(enc, KeySource{}); err == nil || !strings.Contains(err.Error(), "DESKDB_SECRET_KEY") {
		t.Fatalf("no instance key: %v", err)
	}
	if _, err := NewEncryptWriter(io.Discard, KeySource{}); !errors.Is(err, secrets.ErrNoKey) {
		t.Fatalf("encrypting with no key at all: %v", err)
	}
}

func TestTamperingTruncationAndReorderingAreDetected(t *testing.T) {
	lowKDF(t)
	k := KeySource{Passphrase: "pw"}
	plain := make([]byte, 4*encChunkSize+100)
	_, _ = rand.Read(plain)
	enc := encrypt(t, plain, k)
	sealed := encChunkSize + 16
	body := len(enc) - (4*sealed + 100 + 16) // header length

	flip := append([]byte(nil), enc...)
	flip[body+2*sealed+5] ^= 1
	if _, err := decrypt(flip, k); err == nil {
		t.Fatal("a flipped bit was not detected")
	}
	// Cut at a chunk boundary: no final chunk any more.
	if _, err := decrypt(enc[:body+2*sealed], k); err == nil {
		t.Fatal("truncation at a chunk boundary was not detected")
	}
	// Cut inside a chunk.
	if _, err := decrypt(enc[:len(enc)-30], k); err == nil {
		t.Fatal("truncation inside a chunk was not detected")
	}
	// Swap two chunks.
	swapped := append([]byte(nil), enc...)
	copy(swapped[body+sealed:body+2*sealed], enc[body+2*sealed:body+3*sealed])
	copy(swapped[body+2*sealed:body+3*sealed], enc[body+sealed:body+2*sealed])
	if _, err := decrypt(swapped, k); err == nil {
		t.Fatal("reordered chunks were not detected")
	}
	// A different header (another archive's) does not open the chunks.
	other := encrypt(t, plain, k)
	mixed := append(append([]byte(nil), other[:body]...), enc[body:]...)
	if _, err := decrypt(mixed, k); err == nil {
		t.Fatal("chunks of another archive were accepted")
	}
}

func TestHostileKeyDerivationParametersAreRefused(t *testing.T) {
	lowKDF(t)
	enc := encrypt(t, []byte("x"), KeySource{Passphrase: "pw"})
	h, _, err := IsEncrypted(bytes.NewReader(enc))
	if err != nil {
		t.Fatal(err)
	}
	h.MemoryKiB = maxKDFMemoryKiB + 1 // a restore must not allocate what a crafted header asks for
	if _, err := (KeySource{Passphrase: "pw"}).deriveKey(h); err == nil {
		t.Fatal("excessive memory cost accepted")
	}
}
