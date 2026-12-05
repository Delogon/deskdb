package backup

import (
	"bytes"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/recovery"
)

// validArchive is a small archive made by the writer: a manifest, one data
// entry and the trailer.
func validArchive(tb testing.TB) []byte {
	tb.Helper()
	var buf bytes.Buffer
	w := newArchiveWriter(&buf, time.Unix(1_700_000_000, 0).UTC())
	if err := w.jsonEntry(manifestName, Manifest{Kind: Kind, Format: FormatVersion}); err != nil {
		tb.Fatal(err)
	}
	if err := w.bytesEntry(dataDir+"deskdb.users.0.copy", []byte("1\tada\n"), 1); err != nil {
		tb.Fatal(err)
	}
	if err := w.jsonEntry(trailerName, Trailer{Entries: w.entries}); err != nil {
		tb.Fatal(err)
	}
	if err := w.close(); err != nil {
		tb.Fatal(err)
	}
	return buf.Bytes()
}

func TestTheFuzzSeedArchiveIsAcceptedAndItsDamageIsNot(t *testing.T) {
	valid := validArchive(t)
	if _, err := verifyArchive(bytes.NewReader(valid)); err != nil {
		t.Fatalf("the valid seed: %v", err)
	}
	if _, err := verifyArchive(bytes.NewReader(valid[:len(valid)/2])); err == nil {
		t.Fatal("half an archive was accepted")
	}
}

// FuzzVerifyArchive reads arbitrary bytes as a backup archive, the way a
// restore of an uploaded or damaged file does. Whatever they are, reading
// must not panic or run away, and a stream that is accepted is complete.
//
// `go test -fuzz FuzzVerifyArchive ./internal/backup` explores beyond the seeds.
func FuzzVerifyArchive(f *testing.F) {
	valid := validArchive(f)
	f.Add(valid)
	f.Add(valid[:len(valid)/2])
	f.Add([]byte{})
	f.Add([]byte{0x1f, 0x8b, 8, 0})
	f.Add([]byte("not an archive"))
	f.Fuzz(func(t *testing.T, data []byte) {
		sum, err := verifyArchive(bytes.NewReader(data))
		if err == nil && (sum == nil || sum.manifest.Kind != Kind) {
			t.Fatalf("an archive without a manifest was accepted: %+v", sum)
		}
	})
}

// FuzzEncryptedArchive reads arbitrary bytes as an encrypted archive. Nothing
// but the real key opens one, and no input makes the reader panic.
//
// `go test -fuzz FuzzEncryptedArchive ./internal/backup` explores beyond the seeds.
func FuzzEncryptedArchive(f *testing.F) {
	oldT, oldM := kdfTime, kdfMemoryKiB
	kdfTime, kdfMemoryKiB = 1, 64
	f.Cleanup(func() { kdfTime, kdfMemoryKiB = oldT, oldM })

	plain := []byte("the archive")
	rk, err := recovery.GenerateKey()
	if err != nil {
		f.Fatal(err)
	}
	// Reading takes the passphrase and the recovery key together; each archive
	// uses the one its header names.
	keys := KeySource{Passphrase: "pw", RecoveryKeys: []*recovery.Key{rk}}
	seal := func(k KeySource) []byte {
		var enc bytes.Buffer
		w, err := NewEncryptWriter(&enc, k)
		if err != nil {
			f.Fatal(err)
		}
		if _, err := w.Write(plain); err != nil {
			f.Fatal(err)
		}
		if err := w.Close(); err != nil {
			f.Fatal(err)
		}
		return enc.Bytes()
	}
	valid := seal(KeySource{Passphrase: "pw"})
	f.Add(valid)
	f.Add(valid[:len(valid)-3])
	// Format version 2 with the recovery key: the header carries the key id
	// and the wrapped archive key.
	v2 := seal(KeySource{RecoveryKeys: []*recovery.Key{rk}})
	f.Add(v2)
	f.Add(v2[:len(v2)-3])
	f.Add(v2[:len(encMagic)+4])
	// The same stream with the version 1 magic: a recovery_key header is not
	// valid there, and the chunks are bound to the magic.
	v1 := append([]byte(nil), v2...)
	v1[len(encMagicBase)] = 1
	f.Add(v1)
	f.Add([]byte(encMagic))
	f.Add([]byte(encMagicBase + "\x01"))
	f.Add([]byte{})
	f.Add(append([]byte(encMagic), 0xff, 0xff))

	f.Fuzz(func(t *testing.T, data []byte) {
		h, ok, err := IsEncrypted(bytes.NewReader(data))
		if ok && err == nil && h.MemoryKiB > 4096 {
			// A header may ask for up to the bound; do not pay for it here.
			return
		}
		var out bytes.Buffer
		err = DecryptTo(&out, bytes.NewReader(data), keys)
		if err == nil && !bytes.Equal(out.Bytes(), plain) {
			// Only a stream written under this key opens, and the one that
			// does is the one the seed holds, or another the fuzzer could
			// not have made without the key.
			t.Fatalf("a stream decrypted to %q without the key's own output", out.Bytes())
		}
	})
}
