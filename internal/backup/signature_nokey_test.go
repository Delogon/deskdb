package backup

import (
	"context"
	"errors"
	"testing"

	"github.com/Delogon/deskdb/internal/pqsign"
)

type signerWithoutKey struct{ err error }

func (s signerWithoutKey) SignArchive(context.Context, []byte) (pqsign.Signature, pqsign.PublicKeys, error) {
	return pqsign.Signature{}, pqsign.PublicKeys{}, s.err
}
func (signerWithoutKey) TrustedKeyIDs(context.Context) []string { return nil }

// M5 review S1: the server may not create the signing key; until `deskdb
// maintain` has, archives are written unsigned instead of failing.
func TestAnArchiveIsUnsignedUntilTheKeyExists(t *testing.T) {
	e := &Engine{Signer: signerWithoutKey{pqsign.ErrNoKey}}
	var tr Trailer
	if err := e.signTrailer(context.Background(), &tr); err != nil || tr.Signature != nil {
		t.Fatalf("no key: %v %+v", err, tr.Signature)
	}
	e.Signer = signerWithoutKey{errors.New("broken")}
	if err := e.signTrailer(context.Background(), &tr); err == nil {
		t.Fatal("another signing error was ignored")
	}
}
