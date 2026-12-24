// Package webauthntest plays the browser and the authenticator for tests of
// passkeys.
package webauthntest

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"testing"

	"github.com/tricknotes/koroku/internal/webauthn"
)

// Authenticator holds one passkey. Its fields may be changed between calls
// to produce responses that must be refused.
type Authenticator struct {
	t   testing.TB
	key crypto.Signer

	CredentialID []byte
	Algorithm    int
	RPID         string
	Origin       string
	CrossOrigin  bool
	// Flags are user present and user verified unless changed.
	Flags byte
	// Counter is reported as it is; synced passkeys keep it at zero.
	Counter uint32
}

// New returns an authenticator with an ES256 key.
func New(t testing.TB, rp webauthn.RelyingParty) *Authenticator {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return newAuthenticator(t, rp, key, webauthn.ES256)
}

// NewRSA returns an authenticator with an RS256 key.
func NewRSA(t testing.TB, rp webauthn.RelyingParty, bits int) *Authenticator {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		t.Fatal(err)
	}
	return newAuthenticator(t, rp, key, webauthn.RS256)
}

func newAuthenticator(t testing.TB, rp webauthn.RelyingParty, key crypto.Signer, alg int) *Authenticator {
	id := make([]byte, 32)
	if _, err := rand.Read(id); err != nil {
		t.Fatal(err)
	}
	return &Authenticator{
		t: t, key: key, CredentialID: id, Algorithm: alg,
		RPID: rp.ID, Origin: rp.Origin, Flags: 0x05,
	}
}

func (a *Authenticator) clientData(kind string, challenge []byte) []byte {
	raw, err := json.Marshal(map[string]any{
		"type":        kind,
		"challenge":   base64.RawURLEncoding.EncodeToString(challenge),
		"origin":      a.Origin,
		"crossOrigin": a.CrossOrigin,
	})
	if err != nil {
		a.t.Fatal(err)
	}
	return raw
}

func (a *Authenticator) authData(flags byte) []byte {
	hash := sha256.Sum256([]byte(a.RPID))
	out := append(hash[:], flags)
	return binary.BigEndian.AppendUint32(out, a.Counter)
}

// Create answers navigator.credentials.create().
func (a *Authenticator) Create(challenge []byte) webauthn.Registration {
	a.t.Helper()
	spki, err := x509.MarshalPKIXPublicKey(a.key.Public())
	if err != nil {
		a.t.Fatal(err)
	}
	data := append(a.authData(a.Flags|0x40), make([]byte, 16)...)
	data = binary.BigEndian.AppendUint16(data, uint16(len(a.CredentialID)))
	data = append(data, a.CredentialID...)
	return webauthn.Registration{
		ClientDataJSON:    a.clientData("webauthn.create", challenge),
		AuthenticatorData: append(data, 0xa0), // an empty COSE map: the server reads PublicKey
		PublicKey:         spki,
		Algorithm:         a.Algorithm,
	}
}

// Get answers navigator.credentials.get().
func (a *Authenticator) Get(challenge []byte) webauthn.Assertion {
	a.t.Helper()
	out := webauthn.Assertion{
		ClientDataJSON:    a.clientData("webauthn.get", challenge),
		AuthenticatorData: a.authData(a.Flags),
	}
	hash := sha256.Sum256(out.ClientDataJSON)
	digest := sha256.Sum256(append(append([]byte(nil), out.AuthenticatorData...), hash[:]...))
	sig, err := a.key.Sign(rand.Reader, digest[:], crypto.SHA256)
	if err != nil {
		a.t.Fatal(err)
	}
	out.Signature = sig
	return out
}
