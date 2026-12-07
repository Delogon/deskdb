package backup

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/pqsign"
)

// The signature of an instance archive covers its trailer (crypt.Verify);
// this file decides what of the trailer is signed.

// signedPayload is what the signature covers: a hash of the trailer without
// its signature.
func signedPayload(t Trailer) ([]byte, error) {
	t.Signature = nil
	b, err := json.Marshal(t)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(b)
	return sum[:], nil
}

// signTrailer adds the signature to t when a signer is set.
func (e *Engine) signTrailer(ctx context.Context, t *Trailer) error {
	if e.Signer == nil {
		return nil
	}
	payload, err := signedPayload(*t)
	if err != nil {
		return err
	}
	sig, pub, err := e.Signer.SignArchive(ctx, payload)
	if errors.Is(err, pqsign.ErrNoKey) {
		// The key is made by a process with the owner role (`deskdb
		// maintain`, M5 review S1); until it exists archives stay unsigned,
		// which the read-back reports as a warning.
		e.log().Warn("the archive is written without a signature: this instance has no signing key yet")
		return nil
	}
	if err != nil {
		return fmt.Errorf("backup: sign the archive: %w", err)
	}
	t.Signature = &crypt.ArchiveSignature{Signature: sig, PublicKeys: pub}
	return nil
}

// checkSignature verifies the signature of a trailer against the keys it
// carries. A trailer without one is not an error here (see Assess).
func checkSignature(t Trailer) (crypt.SignatureStatus, error) {
	if t.Signature == nil {
		return crypt.SignatureStatus{}, nil
	}
	payload, err := signedPayload(t)
	if err != nil {
		return crypt.SignatureStatus{}, err
	}
	return crypt.Verify(t.Signature, payload)
}
