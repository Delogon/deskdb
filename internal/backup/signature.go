package backup

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/Delogon/deskdb/internal/pqsign"
)

// M5-S15: a hybrid signature (Ed25519 and ML-DSA-65, both must verify) over
// the trailer of an instance archive. The trailer lists the SHA-256 of every
// other entry, the manifest included, so the signature covers the whole
// archive. The signature carries the public keys it was made with; they prove
// that the archive is intact and was signed by whoever holds the matching
// private keys, and Assess compares their id with the key the administrator
// trusts: the one printed in the recovery kit, or the instance's own.

// ArchiveSignature is the signature in a trailer.
type ArchiveSignature struct {
	pqsign.Signature
	PublicKeys pqsign.PublicKeys `json:"publicKeys"`
}

// ArchiveSigner signs archives with the instance's signing key.
type ArchiveSigner interface {
	// SignArchive signs the payload and returns the public keys of the key.
	SignArchive(ctx context.Context, payload []byte) (pqsign.Signature, pqsign.PublicKeys, error)
	// TrustedKeyIDs are the keys this instance signs with or has signed with.
	TrustedKeyIDs(ctx context.Context) []string
}

// ErrSignature wraps every complaint about an archive's signature.
var ErrSignature = errors.New("the archive's signature is not valid")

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
	t.Signature = &ArchiveSignature{Signature: sig, PublicKeys: pub}
	return nil
}

// SignatureStatus is what an archive says about its signature.
type SignatureStatus struct {
	// Present is true when the archive carries a signature. A present
	// signature has been verified (both algorithms) when this is set; an
	// invalid one is an error instead.
	Present bool `json:"present"`
	// KeyID names the signing key (the fingerprint in the recovery kit).
	KeyID      string   `json:"keyId,omitempty"`
	Algorithms []string `json:"algorithms,omitempty"`
}

// checkSignature verifies the signature of a trailer against the keys it
// carries. A trailer without one is not an error here (see Assess).
func checkSignature(t Trailer) (SignatureStatus, error) {
	s := t.Signature
	if s == nil {
		return SignatureStatus{}, nil
	}
	payload, err := signedPayload(t)
	if err != nil {
		return SignatureStatus{}, err
	}
	if err := pqsign.Verify(s.PublicKeys, pqsign.ContextBackup, payload, s.Signature); err != nil {
		return SignatureStatus{}, fmt.Errorf("%w: %w", ErrSignature, err)
	}
	st := SignatureStatus{Present: true, KeyID: s.KeyID}
	for _, p := range s.Parts {
		st.Algorithms = append(st.Algorithms, p.Alg)
	}
	return st, nil
}

// Assess judges the signature of an archive against the signing keys the
// caller trusts (ids from the recovery kit or the instance; none when it has
// no way to know). It returns an error when the archive was signed by a key
// that is not trusted, or when it is unsigned and require is set; and a
// warning, to show but not stop for, when it cannot confirm the origin:
//
//   - no signature (an archive written before signing existed, or one whose
//     signature was removed);
//   - a signature, but no trusted key to compare it with.
func (s SignatureStatus) Assess(trusted []string, require bool) (warning string, err error) {
	switch {
	case !s.Present && require:
		return "", errors.New("the archive is not signed, and a signature is required")
	case !s.Present:
		return "the archive is not signed (it was written before signing existed, or its signature was removed): its integrity is checked, its origin cannot be", nil
	case len(trusted) == 0:
		return fmt.Sprintf("the archive is signed by key %s: compare it with the signing key in your recovery kit to confirm where it came from", s.KeyID), nil
	case !slices.Contains(trusted, s.KeyID):
		return "", fmt.Errorf("%w: it is signed by key %s, which is not the signing key of the recovery kit or instance (%s): "+
			"the archive may come from another instance or may have been replaced", ErrSignature, s.KeyID, trusted[0])
	}
	return "", nil
}
