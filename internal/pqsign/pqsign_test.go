package pqsign

import (
	"errors"
	"slices"
	"testing"
)

func TestHybridSignature(t *testing.T) {
	k, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	pub := k.Public()
	payload := []byte("manifest bytes")
	sig, err := k.Sign(ContextBackup, payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify(pub, ContextBackup, payload, sig); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}

	t.Run("tampered payload", func(t *testing.T) {
		if err := Verify(pub, ContextBackup, []byte("manifest byteS"), sig); err == nil {
			t.Fatal("tampered payload accepted")
		}
	})
	t.Run("other purpose", func(t *testing.T) {
		if err := Verify(pub, ContextAudit, payload, sig); err == nil {
			t.Fatal("a backup signature passed as an audit signature")
		}
	})
	for _, drop := range []string{AlgEd25519, AlgMLDSA65} {
		t.Run("only without "+drop, func(t *testing.T) {
			one := sig
			one.Parts = slices.DeleteFunc(slices.Clone(sig.Parts), func(p Part) bool { return p.Alg == drop })
			if err := Verify(pub, ContextBackup, payload, one); !errors.Is(err, ErrNotSigned) {
				t.Fatalf("a signature with one algorithm: err = %v, want ErrNotSigned", err)
			}
		})
	}
	for _, bad := range []string{AlgEd25519, AlgMLDSA65} {
		t.Run("corrupt "+bad, func(t *testing.T) {
			c := sig
			c.Parts = slices.Clone(sig.Parts)
			for i := range c.Parts {
				if c.Parts[i].Alg == bad {
					c.Parts[i].Sig = slices.Clone(c.Parts[i].Sig)
					c.Parts[i].Sig[3] ^= 1
				}
			}
			if err := Verify(pub, ContextBackup, payload, c); err == nil {
				t.Fatalf("a signature with a corrupt %s part was accepted", bad)
			}
		})
	}
	t.Run("another key", func(t *testing.T) {
		other, _ := Generate()
		if err := Verify(other.Public(), ContextBackup, payload, sig); err == nil {
			t.Fatal("a signature by another key was accepted")
		}
	})
	t.Run("unknown version", func(t *testing.T) {
		v := sig
		v.Version = 2
		if err := Verify(pub, ContextBackup, payload, v); err == nil {
			t.Fatal("unknown version accepted")
		}
	})
}

func TestPublicKeysText(t *testing.T) {
	k, _ := Generate()
	got, err := ParsePublicKeys(" " + k.Public().Text() + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID() != k.ID() {
		t.Fatal("round trip changed the key")
	}
	if _, err := ParsePublicKeys("deskdb-sign-v1:AAAA:BBBB"); err == nil {
		t.Fatal("short keys accepted")
	}
}

func TestSeedsRoundTrip(t *testing.T) {
	k, _ := Generate()
	a, b := k.Seeds()
	k2, err := FromSeeds(a, b)
	if err != nil {
		t.Fatal(err)
	}
	if k2.ID() != k.ID() {
		t.Fatal("seeds do not restore the key")
	}
}
