// Package webauthn verifies what a browser returns when a user registers or
// uses a passkey (ARCHITECTURE 10.13).
//
// It covers the part of https://www.w3.org/TR/webauthn-3/ the console needs:
// no attestation, and public keys in the SubjectPublicKeyInfo form browsers
// hand out (section 5.2.1.1), so that no CBOR has to be parsed.
package webauthn

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
)

// Algorithms the console asks for, as COSE algorithm identifiers. Browsers
// must be able to export the keys of both as SubjectPublicKeyInfo.
const (
	ES256 = -7
	RS256 = -257
)

// ErrInvalid wraps every reason to refuse a response.
var ErrInvalid = errors.New("invalid passkey response")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

const (
	flagUserPresent    = 1 << 0
	flagUserVerified   = 1 << 2
	flagAttestedData   = 1 << 6
	authDataHeader     = 32 + 1 + 4
	maxCredentialID    = 1023
	minRSABits         = 2048
	maxRSABits         = 4096
	typeRegistration   = "webauthn.create"
	typeAuthentication = "webauthn.get"
)

// RelyingParty is the site passkeys belong to.
type RelyingParty struct {
	// ID is the host name of the console.
	ID string
	// Origin is what the browser reports as the page's origin.
	Origin string
}

// NewRelyingParty derives the relying party from the console's origin. Its
// ID is the full host name: a parent domain would let every app hosted on a
// sibling subdomain ask for the console's passkeys.
func NewRelyingParty(consoleURL string) (RelyingParty, error) {
	u, err := url.Parse(consoleURL)
	if err != nil {
		return RelyingParty{}, fmt.Errorf("parse the console URL: %w", err)
	}
	if u.Hostname() == "" {
		return RelyingParty{}, fmt.Errorf("the console URL %q has no host", consoleURL)
	}
	return RelyingParty{ID: u.Hostname(), Origin: consoleURL}, nil
}

// Registration is the browser's response to navigator.credentials.create().
type Registration struct {
	ClientDataJSON    []byte
	AuthenticatorData []byte
	// PublicKey is the result of getPublicKey().
	PublicKey []byte
	// Algorithm is the result of getPublicKeyAlgorithm().
	Algorithm int
}

// Credential is a registered passkey.
type Credential struct {
	ID        []byte
	PublicKey []byte
	Algorithm int
	SignCount uint32
}

// Assertion is the browser's response to navigator.credentials.get().
type Assertion struct {
	ClientDataJSON    []byte
	AuthenticatorData []byte
	Signature         []byte
}

// VerifyRegistration checks the response to a registration challenge and
// returns the credential to store.
func (rp RelyingParty) VerifyRegistration(challenge []byte, reg Registration) (Credential, error) {
	if err := rp.checkClientData(reg.ClientDataJSON, typeRegistration, challenge); err != nil {
		return Credential{}, err
	}
	data, err := rp.parseAuthenticatorData(reg.AuthenticatorData)
	if err != nil {
		return Credential{}, err
	}
	if data.flags&flagAttestedData == 0 {
		return Credential{}, invalid("no credential in the authenticator data")
	}
	// aaguid (16 bytes), the length of the credential ID (2 bytes), the ID,
	// then the public key in COSE form, which PublicKey repeats.
	rest := data.rest
	if len(rest) < 18 {
		return Credential{}, invalid("the credential data is too short")
	}
	size := int(binary.BigEndian.Uint16(rest[16:18]))
	if size == 0 || size > maxCredentialID || len(rest) < 18+size {
		return Credential{}, invalid("the credential ID has a wrong length")
	}
	if _, err := parsePublicKey(reg.Algorithm, reg.PublicKey); err != nil {
		return Credential{}, err
	}
	return Credential{
		ID:        append([]byte(nil), rest[18:18+size]...),
		PublicKey: reg.PublicKey,
		Algorithm: reg.Algorithm,
		SignCount: data.signCount,
	}, nil
}

// VerifyAssertion checks that cred signed the challenge and returns the new
// signature counter. Comparing it with the stored one is left to
// store.UsePasskey, which does so in the write that replaces it.
func (rp RelyingParty) VerifyAssertion(challenge []byte, cred Credential, a Assertion) (uint32, error) {
	if err := rp.checkClientData(a.ClientDataJSON, typeAuthentication, challenge); err != nil {
		return 0, err
	}
	data, err := rp.parseAuthenticatorData(a.AuthenticatorData)
	if err != nil {
		return 0, err
	}
	key, err := parsePublicKey(cred.Algorithm, cred.PublicKey)
	if err != nil {
		return 0, err
	}
	clientDataHash := sha256.Sum256(a.ClientDataJSON)
	signed := append(append([]byte(nil), a.AuthenticatorData...), clientDataHash[:]...)
	digest := sha256.Sum256(signed)
	valid := false
	switch key := key.(type) {
	case *ecdsa.PublicKey:
		valid = ecdsa.VerifyASN1(key, digest[:], a.Signature)
	case *rsa.PublicKey:
		valid = rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], a.Signature) == nil
	}
	if !valid {
		return 0, invalid("the signature does not match")
	}
	return data.signCount, nil
}

func (rp RelyingParty) checkClientData(raw []byte, wantType string, challenge []byte) error {
	var data struct {
		Type        string `json:"type"`
		Challenge   string `json:"challenge"`
		Origin      string `json:"origin"`
		CrossOrigin bool   `json:"crossOrigin"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return invalid("the client data is not JSON")
	}
	if data.Type != wantType {
		return invalid("the client data is of another type")
	}
	got, err := base64.RawURLEncoding.DecodeString(data.Challenge)
	if err != nil || len(challenge) == 0 || subtle.ConstantTimeCompare(got, challenge) != 1 {
		return invalid("the challenge does not match")
	}
	if data.Origin != rp.Origin {
		return invalid("the response comes from another origin")
	}
	if data.CrossOrigin {
		return invalid("the response comes from a page embedded in another site")
	}
	return nil
}

// Challenge reads the challenge a response claims to answer, to find what
// was issued. Nothing about the response is verified yet.
func Challenge(clientDataJSON []byte) (string, error) {
	var data struct {
		Challenge string `json:"challenge"`
	}
	if err := json.Unmarshal(clientDataJSON, &data); err != nil || data.Challenge == "" {
		return "", invalid("the client data has no challenge")
	}
	return data.Challenge, nil
}

type authenticatorData struct {
	flags     byte
	signCount uint32
	rest      []byte
}

func (rp RelyingParty) parseAuthenticatorData(raw []byte) (authenticatorData, error) {
	if len(raw) < authDataHeader {
		return authenticatorData{}, invalid("the authenticator data is too short")
	}
	want := sha256.Sum256([]byte(rp.ID))
	if subtle.ConstantTimeCompare(raw[:32], want[:]) != 1 {
		return authenticatorData{}, invalid("the passkey belongs to another site")
	}
	data := authenticatorData{
		flags:     raw[32],
		signCount: binary.BigEndian.Uint32(raw[33:authDataHeader]),
		rest:      raw[authDataHeader:],
	}
	if data.flags&flagUserPresent == 0 || data.flags&flagUserVerified == 0 {
		return authenticatorData{}, invalid("the authenticator did not verify the user")
	}
	return data, nil
}

func parsePublicKey(algorithm int, spki []byte) (crypto.PublicKey, error) {
	key, err := x509.ParsePKIXPublicKey(spki)
	if err != nil {
		return nil, invalid("the public key cannot be read")
	}
	switch key := key.(type) {
	case *ecdsa.PublicKey:
		if algorithm == ES256 && key.Curve == elliptic.P256() {
			return key, nil
		}
	case *rsa.PublicKey:
		if bits := key.N.BitLen(); algorithm == RS256 && bits >= minRSABits && bits <= maxRSABits {
			return key, nil
		}
	}
	return nil, invalid("the public key does not fit an accepted algorithm")
}
