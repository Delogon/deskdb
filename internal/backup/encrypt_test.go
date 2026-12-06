package backup

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/recovery"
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
	} else if !strings.Contains(err.Error(), "passphrase") || !strings.Contains(err.Error(), "damaged") {
		t.Fatalf("wrong passphrase message: %v", err)
	}
	if _, err := decrypt(enc, KeySource{}); err == nil || !strings.Contains(err.Error(), "passphrase") {
		t.Fatalf("no passphrase: %v", err)
	}
	enc = encrypt(t, plain, KeySource{Keyring: testKeyring(t, 1)})
	if _, err := decrypt(enc, KeySource{Keyring: testKeyring(t, 2)}); !errors.Is(err, ErrWrongKey) {
		t.Fatalf("wrong instance key: %v", err)
	} else if !strings.Contains(err.Error(), "instance secret key") || !strings.Contains(err.Error(), "damaged") {
		t.Fatalf("wrong instance key message: %v", err)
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

// M5-S04: the recovery key mode and format version 2.

func testRecoveryKey(t *testing.T) *recovery.Key {
	t.Helper()
	k, err := recovery.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestRecoveryKeyArchivesRoundTripAndNeedNothingElse(t *testing.T) {
	rk := testRecoveryKey(t)
	for _, size := range []int{0, 1, encChunkSize, 3*encChunkSize + 17} {
		plain := make([]byte, size)
		_, _ = rand.Read(plain)
		enc := encrypt(t, plain, KeySource{RecoveryKeys: []*recovery.Key{rk}})
		if !bytes.HasPrefix(enc, []byte("DESKDBENC\x02")) {
			t.Fatalf("a new archive does not start with the version 2 magic: %q", enc[:10])
		}
		h, ok, err := IsEncrypted(bytes.NewReader(enc))
		if err != nil || !ok || h.Mode != EncryptionRecoveryKey || h.RecoveryKeyID != rk.ID() || len(h.WrappedKey) == 0 {
			t.Fatalf("header: %+v %v %v", h, ok, err)
		}
		// Only the key is needed: no secret key, no passphrase.
		got, err := decrypt(enc, KeySource{RecoveryKeys: []*recovery.Key{rk}})
		if err != nil || !bytes.Equal(got, plain) {
			t.Fatalf("%d: %v, equal %v", size, err, bytes.Equal(got, plain))
		}
	}
}

func TestEveryArchiveHasItsOwnKeyAndOlderKeysStillOpenOlderArchives(t *testing.T) {
	old, current := testRecoveryKey(t), testRecoveryKey(t)
	a := encrypt(t, []byte("one"), KeySource{RecoveryKeys: []*recovery.Key{old}})
	b := encrypt(t, []byte("one"), KeySource{RecoveryKeys: []*recovery.Key{old}})
	ha, _, _ := IsEncrypted(bytes.NewReader(a))
	hb, _, _ := IsEncrypted(bytes.NewReader(b))
	if bytes.Equal(ha.WrappedKey, hb.WrappedKey) {
		t.Fatal("two archives share a wrapped key")
	}
	// All keys are given, current first: the archive's own is found by id.
	got, err := decrypt(a, KeySource{RecoveryKeys: []*recovery.Key{current, old}})
	if err != nil || string(got) != "one" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestAWrongRecoveryKeyIsRefusedAndNamed(t *testing.T) {
	rk, other := testRecoveryKey(t), testRecoveryKey(t)
	enc := encrypt(t, []byte("x"), KeySource{RecoveryKeys: []*recovery.Key{rk}})
	_, err := decrypt(enc, KeySource{RecoveryKeys: []*recovery.Key{other}})
	if !errors.Is(err, ErrNoRecoveryKey) || !strings.Contains(err.Error(), rk.ID()) {
		t.Fatalf("a key with another id: %v", err)
	}
	if _, err := decrypt(enc, KeySource{}); !errors.Is(err, ErrNoRecoveryKey) {
		t.Fatalf("no key: %v", err)
	}
	// A header that names the right id but wraps the key under another key.
	h, _, _ := IsEncrypted(bytes.NewReader(enc))
	h.WrappedKey[len(h.WrappedKey)-1] ^= 1
	_, err = (KeySource{RecoveryKeys: []*recovery.Key{rk}}).deriveKey(h)
	if !errors.Is(err, ErrWrongKey) {
		t.Fatalf("a damaged wrapped key: %v", err)
	}
	if !strings.Contains(err.Error(), "recovery key "+rk.ID()) || !strings.Contains(err.Error(), "damaged") || strings.Contains(err.Error(), "instance secret key") {
		t.Fatalf("the message does not name the recovery key mode: %v", err)
	}
}

func TestVersionOneArchivesAreStillRead(t *testing.T) {
	lowKDF(t)
	// Version 1 archives differ only in the magic, which the chunks are bound
	// to, so make one by writing the header by hand.
	for name, k := range map[string]KeySource{"passphrase": {Passphrase: "pw"}, "instance key": {Keyring: testKeyring(t, 3)}} {
		v2 := encrypt(t, []byte("old archive"), k)
		v1 := downgradeToVersionOne(t, v2, k)
		if v1[len(encMagicBase)] != 1 {
			t.Fatal("not version 1")
		}
		got, err := decrypt(v1, k)
		if err != nil || string(got) != "old archive" {
			t.Fatalf("%s: %q %v", name, got, err)
		}
		if h, ok, err := IsEncrypted(bytes.NewReader(v1)); err != nil || !ok || h.Mode == "" {
			t.Fatalf("%s: %+v %v %v", name, h, ok, err)
		}
	}
	// A recovery_key header is not valid under version 1.
	rk := testRecoveryKey(t)
	v2 := encrypt(t, []byte("x"), KeySource{RecoveryKeys: []*recovery.Key{rk}})
	bad := append([]byte(nil), v2...)
	bad[len(encMagicBase)] = 1
	if _, err := decrypt(bad, KeySource{RecoveryKeys: []*recovery.Key{rk}}); err == nil {
		t.Fatal("a recovery_key header with the version 1 magic was accepted")
	}
	// An unknown version is refused with its number.
	bad[len(encMagicBase)] = 9
	if _, ok, _ := IsEncrypted(bytes.NewReader(bad)); ok {
		t.Fatal("version 9 looked like an archive")
	}
}

// downgradeToVersionOne re-encrypts the plain text of a version 2 archive the
// way a version 1 writer did: the same layout with the old magic.
func downgradeToVersionOne(t *testing.T, v2 []byte, k KeySource) []byte {
	t.Helper()
	plain, err := decrypt(v2, k)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	w, err := NewEncryptWriter(&out, k)
	if err != nil {
		t.Fatal(err)
	}
	// Rebuild: copy the header, change the magic, and seal chunks bound to it.
	head := out.Bytes()
	hl := len(encMagic) + 2 + int(head[len(encMagic)])<<8 + int(head[len(encMagic)+1])
	head = append([]byte(nil), head[:hl]...)
	head[len(encMagicBase)] = 1
	h, bound, err := readEncryptionHeader(bytes.NewReader(head))
	if err != nil {
		t.Fatal(err)
	}
	_ = h
	w.bound = bound
	var res bytes.Buffer
	res.Write(head)
	w.w = &res
	if _, err := w.Write(plain); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return res.Bytes()
}
