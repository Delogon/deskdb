// Package secretstest builds keyrings for tests of the packages that seal
// secrets. Only tests import it.
package secretstest

import (
	"bytes"
	"testing"

	"github.com/Delogon/deskdb/internal/secrets"
)

// Keyring is a keyring of one key whose bytes all equal seed: the same seed
// gives the same key, so a test can open what another keyring sealed.
func Keyring(t testing.TB, seed byte) *secrets.Keyring {
	t.Helper()
	k, err := secrets.NewKeyring(1, bytes.Repeat([]byte{seed}, secrets.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// RandomKeyring is a keyring with a key of its own.
func RandomKeyring(t testing.TB) *secrets.Keyring {
	t.Helper()
	k, err := secrets.Load(secrets.GenerateKey(), "")
	if err != nil {
		t.Fatal(err)
	}
	return k
}
