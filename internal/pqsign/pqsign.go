// Package pqsign signs with two algorithms at once: Ed25519 and ML-DSA-65
// (FIPS 204). A signature is valid only when both verify, so it holds while
// either algorithm stands: a quantum computer that breaks Ed25519 cannot forge
// it, and a flaw found in the young ML-DSA cannot either.
//
// A Signature carries a format version and the algorithm identifiers, so that
// a reader knows what it is looking at and can refuse what it does not know.
// What a signature covers is bound to a purpose string (the "context"), so a
// signature made for a backup can never pass as one for an audit anchor.
package pqsign

import (
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// Version is the signature format written by this build.
const Version = 1

// The algorithm identifiers of a signature.
const (
	AlgEd25519 = "ed25519"
	AlgMLDSA65 = "ml-dsa-65"
)

// Algorithm is the identifier of the pair, as stored next to a signature in
// the audit tables.
const Algorithm = AlgEd25519 + "+" + AlgMLDSA65

// Purposes: what a signature is for.
const (
	ContextBackup = "deskdb.backup.v1"
	ContextAudit  = "deskdb.audit.v1"
)

// ErrNotSigned is returned for a signature that lacks one of the two
// algorithms.
var ErrNotSigned = errors.New("pqsign: the signature does not hold both Ed25519 and ML-DSA-65")

// Part is one algorithm's signature.
type Part struct {
	Alg string `json:"alg"`
	// Sig is base64.
	Sig []byte `json:"sig"`
}

// Signature is a hybrid signature. KeyID names the key pair that made it.
type Signature struct {
	Version int    `json:"version"`
	KeyID   string `json:"keyId"`
	Parts   []Part `json:"parts"`
}

// PublicKeys are the public halves of a key pair.
type PublicKeys struct {
	Ed25519 []byte `json:"ed25519"`
	MLDSA65 []byte `json:"mldsa65"`
}

// ID is the key pair's identifier: the first 16 bytes of the SHA-256 over both
// public keys, in hex. It is the fingerprint printed in the recovery kit.
func (p PublicKeys) ID() string {
	h := sha256.New()
	h.Write([]byte("deskdb.signing_key.v1\x00"))
	h.Write(p.Ed25519)
	h.Write(p.MLDSA65)
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// Text is the public keys as one line, "deskdb-sign-v1:<ed25519>:<ml-dsa-65>"
// (base64url), as the recovery kit prints them.
func (p PublicKeys) Text() string {
	e := base64.RawURLEncoding
	return "deskdb-sign-v1:" + e.EncodeToString(p.Ed25519) + ":" + e.EncodeToString(p.MLDSA65)
}

// ParsePublicKeys reads the line Text writes.
func ParsePublicKeys(s string) (PublicKeys, error) {
	s = strings.Join(strings.Fields(s), "")
	rest, ok := strings.CutPrefix(s, "deskdb-sign-v1:")
	if !ok {
		return PublicKeys{}, errors.New("pqsign: not a DeskDB signing key line (deskdb-sign-v1:...)")
	}
	a, b, ok := strings.Cut(rest, ":")
	if !ok {
		return PublicKeys{}, errors.New("pqsign: the signing key line lacks the ML-DSA-65 key")
	}
	e := base64.RawURLEncoding
	var p PublicKeys
	var err error
	if p.Ed25519, err = e.DecodeString(a); err != nil || len(p.Ed25519) != ed25519.PublicKeySize {
		return PublicKeys{}, errors.New("pqsign: the Ed25519 key is not valid")
	}
	if p.MLDSA65, err = e.DecodeString(b); err != nil || len(p.MLDSA65) != mldsa.MLDSA65PublicKeySize {
		return PublicKeys{}, errors.New("pqsign: the ML-DSA-65 key is not valid")
	}
	return p, nil
}

// Keys is a key pair with its private halves.
type Keys struct {
	ed   ed25519.PrivateKey
	mlds *mldsa.PrivateKey
}

// Generate makes new keys.
func Generate() (*Keys, error) {
	_, ed, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("pqsign: generate Ed25519: %w", err)
	}
	ml, err := mldsa.GenerateKey(mldsa.MLDSA65())
	if err != nil {
		return nil, fmt.Errorf("pqsign: generate ML-DSA-65: %w", err)
	}
	return &Keys{ed: ed, mlds: ml}, nil
}

// FromSeeds rebuilds keys from the private halves Seeds returns.
func FromSeeds(edSeed, mlSeed []byte) (*Keys, error) {
	if len(edSeed) != ed25519.SeedSize {
		return nil, errors.New("pqsign: the Ed25519 seed has the wrong size")
	}
	ml, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), mlSeed)
	if err != nil {
		return nil, fmt.Errorf("pqsign: ML-DSA-65 seed: %w", err)
	}
	return &Keys{ed: ed25519.NewKeyFromSeed(edSeed), mlds: ml}, nil
}

// Seeds returns the private halves (32 bytes each). They are key material.
func (k *Keys) Seeds() (edSeed, mlSeed []byte) { return k.ed.Seed(), k.mlds.Bytes() }

// Public returns the public halves.
func (k *Keys) Public() PublicKeys {
	return PublicKeys{Ed25519: []byte(k.ed.Public().(ed25519.PublicKey)), MLDSA65: k.mlds.PublicKey().Bytes()}
}

// ID is Public().ID().
func (k *Keys) ID() string { return k.Public().ID() }

// message is what both algorithms sign: a version, the purpose and the
// payload, with lengths, so no two inputs share an encoding.
func message(context string, payload []byte) []byte {
	m := fmt.Appendf(nil, "deskdb-signature/%d\x00%d:%s\x00", Version, len(context), context)
	return append(m, payload...)
}

// Sign signs payload for a purpose with both algorithms.
func (k *Keys) Sign(context string, payload []byte) (Signature, error) {
	if len(context) == 0 || len(context) > 255 {
		return Signature{}, errors.New("pqsign: the context must be 1 to 255 bytes")
	}
	msg := message(context, payload)
	ml, err := k.mlds.Sign(nil, msg, &mldsa.Options{Context: context})
	if err != nil {
		return Signature{}, fmt.Errorf("pqsign: ML-DSA-65: %w", err)
	}
	return Signature{Version: Version, KeyID: k.ID(), Parts: []Part{
		{Alg: AlgEd25519, Sig: ed25519.Sign(k.ed, msg)},
		{Alg: AlgMLDSA65, Sig: ml},
	}}, nil
}

// Verify checks a signature against the public keys: the version must be
// known, the key id must be the keys', and both algorithms must be present
// (no more, no fewer) and valid.
func Verify(pub PublicKeys, context string, payload []byte, sig Signature) error {
	if sig.Version != Version {
		return fmt.Errorf("pqsign: signature version %d is not known to this build (it reads %d)", sig.Version, Version)
	}
	var ed, ml []byte
	for _, p := range sig.Parts {
		switch p.Alg {
		case AlgEd25519:
			if ed != nil {
				return errors.New("pqsign: the Ed25519 signature appears twice")
			}
			ed = p.Sig
		case AlgMLDSA65:
			if ml != nil {
				return errors.New("pqsign: the ML-DSA-65 signature appears twice")
			}
			ml = p.Sig
		default:
			return fmt.Errorf("pqsign: unknown signature algorithm %q", p.Alg)
		}
	}
	if ed == nil || ml == nil || len(sig.Parts) != 2 {
		return ErrNotSigned
	}
	if subtle.ConstantTimeCompare([]byte(sig.KeyID), []byte(pub.ID())) != 1 {
		return fmt.Errorf("pqsign: the signature is by key %s, not %s", sig.KeyID, pub.ID())
	}
	if len(pub.Ed25519) != ed25519.PublicKeySize {
		return errors.New("pqsign: the Ed25519 public key is not valid")
	}
	msg := message(context, payload)
	if !ed25519.Verify(pub.Ed25519, msg, ed) {
		return errors.New("pqsign: the Ed25519 signature is not valid")
	}
	pk, err := mldsa.NewPublicKey(mldsa.MLDSA65(), pub.MLDSA65)
	if err != nil {
		return fmt.Errorf("pqsign: the ML-DSA-65 public key is not valid: %w", err)
	}
	if err := mldsa.Verify(pk, msg, ml, &mldsa.Options{Context: context}); err != nil {
		return errors.New("pqsign: the ML-DSA-65 signature is not valid")
	}
	return nil
}
