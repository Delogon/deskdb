package integration

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"testing"
)

// authenticator is a software WebAuthn authenticator: it makes a P-256 passkey
// and answers ceremonies the way a browser hands them to the server, in the
// JSON form of PublicKeyCredential. It attests with "none", as a passkey
// provider does.
type authenticator struct {
	t      *testing.T
	origin string
	key    *ecdsa.PrivateKey
	id     []byte
	user   []byte
	count  uint32
	// verifies says whether the authenticator verifies the person (a PIN or
	// a fingerprint).
	verifies bool
}

func newAuthenticator(t *testing.T, origin string) *authenticator {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	return &authenticator{t: t, origin: origin, key: key, id: id, verifies: true}
}

var b64 = base64.RawURLEncoding

// clientData is the client data JSON of a ceremony.
func (a *authenticator) clientData(typ, challenge string) []byte {
	data, _ := json.Marshal(map[string]any{
		"type": typ, "challenge": challenge, "origin": a.origin, "crossOrigin": false,
	})
	return data
}

// authData is the authenticator data for the relying party, with the
// attested credential when attested is set.
func (a *authenticator) authData(rpID string, attested bool) []byte {
	rpHash := sha256.Sum256([]byte(rpID))
	flags := byte(0x01) // user present
	if a.verifies {
		flags |= 0x04
	}
	if attested {
		flags |= 0x40
	}
	out := append([]byte{}, rpHash[:]...)
	out = append(out, flags)
	out = binary.BigEndian.AppendUint32(out, a.count)
	if attested {
		out = append(out, make([]byte, 16)...) // AAGUID
		out = binary.BigEndian.AppendUint16(out, uint16(len(a.id)))
		out = append(out, a.id...)
		x, y := a.key.X.FillBytes(make([]byte, 32)), a.key.Y.FillBytes(make([]byte, 32))
		// COSE_Key: kty EC2, alg ES256, crv P-256, x, y.
		out = append(out, cborMap(
			cborInt(1), cborInt(2),
			cborInt(3), cborInt(-7),
			cborInt(-1), cborInt(1),
			cborInt(-2), cborBytes(x),
			cborInt(-3), cborBytes(y),
		)...)
	}
	return out
}

// create answers navigator.credentials.create() with the options the server
// sent.
func (a *authenticator) create(options map[string]any) map[string]any {
	a.t.Helper()
	rp, _ := options["rp"].(map[string]any)
	user, _ := options["user"].(map[string]any)
	challenge, _ := options["challenge"].(string)
	rpID, _ := rp["id"].(string)
	userID, _ := user["id"].(string)
	if rpID == "" || userID == "" || challenge == "" {
		a.t.Fatalf("incomplete creation options: %v", options)
	}
	handle, err := b64.DecodeString(userID)
	if err != nil {
		a.t.Fatal(err)
	}
	a.user = handle
	attestation := cborMap(
		cborText("fmt"), cborText("none"),
		cborText("attStmt"), cborMap(),
		cborText("authData"), cborBytes(a.authData(rpID, true)),
	)
	return map[string]any{
		"id": b64.EncodeToString(a.id), "rawId": b64.EncodeToString(a.id), "type": "public-key",
		"authenticatorAttachment": "platform",
		"response": map[string]any{
			"clientDataJSON":    b64.EncodeToString(a.clientData("webauthn.create", challenge)),
			"attestationObject": b64.EncodeToString(attestation),
			"transports":        []string{"internal"},
		},
		"clientExtensionResults": map[string]any{},
	}
}

// get answers navigator.credentials.get() with the options the server sent.
func (a *authenticator) get(options map[string]any) map[string]any {
	a.t.Helper()
	challenge, _ := options["challenge"].(string)
	rpID, _ := options["rpId"].(string)
	if rpID == "" || challenge == "" {
		a.t.Fatalf("incomplete request options: %v", options)
	}
	a.count++
	authData := a.authData(rpID, false)
	clientData := a.clientData("webauthn.get", challenge)
	digest := sha256.Sum256(clientData)
	signed := sha256.Sum256(append(append([]byte{}, authData...), digest[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, a.key, signed[:])
	if err != nil {
		a.t.Fatal(err)
	}
	return map[string]any{
		"id": b64.EncodeToString(a.id), "rawId": b64.EncodeToString(a.id), "type": "public-key",
		"authenticatorAttachment": "platform",
		"response": map[string]any{
			"clientDataJSON":    b64.EncodeToString(clientData),
			"authenticatorData": b64.EncodeToString(authData),
			"signature":         b64.EncodeToString(sig),
			"userHandle":        b64.EncodeToString(a.user),
		},
		"clientExtensionResults": map[string]any{},
	}
}

// A little CBOR (RFC 8949), enough for an attestation object and a COSE key.

func cborHead(major byte, n uint64) []byte {
	switch {
	case n < 24:
		return []byte{major<<5 | byte(n)}
	case n < 1<<8:
		return []byte{major<<5 | 24, byte(n)}
	case n < 1<<16:
		return binary.BigEndian.AppendUint16([]byte{major<<5 | 25}, uint16(n))
	default:
		return binary.BigEndian.AppendUint32([]byte{major<<5 | 26}, uint32(n))
	}
}

func cborInt(n int) []byte {
	if n < 0 {
		return cborHead(1, uint64(-1-n))
	}
	return cborHead(0, uint64(n))
}

func cborBytes(b []byte) []byte { return append(cborHead(2, uint64(len(b))), b...) }

func cborText(s string) []byte { return append(cborHead(3, uint64(len(s))), s...) }

// cborMap encodes a map from alternating keys and values.
func cborMap(kv ...[]byte) []byte {
	out := cborHead(5, uint64(len(kv)/2))
	for _, item := range kv {
		out = append(out, item...)
	}
	return out
}
