package webauthn_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"errors"
	"testing"

	"github.com/tricknotes/koroku/internal/webauthn"
	"github.com/tricknotes/koroku/internal/webauthn/webauthntest"
)

var (
	challenge = []byte("0123456789abcdef0123456789abcdef")
	rp        = webauthn.RelyingParty{ID: "console.dev.example.com", Origin: "https://console.dev.example.com"}
)

func TestNewRelyingParty(t *testing.T) {
	got, err := webauthn.NewRelyingParty("https://console.dev.example.com:8443")
	if err != nil {
		t.Fatal(err)
	}
	// Not dev.example.com: the hosted apps live under it.
	if got.ID != "console.dev.example.com" || got.Origin != "https://console.dev.example.com:8443" {
		t.Errorf("relying party = %+v", got)
	}
	if _, err := webauthn.NewRelyingParty(""); err == nil {
		t.Error("an empty console URL was accepted")
	}
}

func TestRegisterAndConfirm(t *testing.T) {
	for name, auth := range map[string]*webauthntest.Authenticator{
		"ES256": webauthntest.New(t, rp),
		"RS256": webauthntest.NewRSA(t, rp, 2048),
	} {
		t.Run(name, func(t *testing.T) {
			auth.Counter = 7
			cred, err := rp.VerifyRegistration(challenge, auth.Create(challenge))
			if err != nil {
				t.Fatal(err)
			}
			if string(cred.ID) != string(auth.CredentialID) || cred.SignCount != 7 || cred.Algorithm != auth.Algorithm {
				t.Errorf("credential = %+v", cred)
			}
			auth.Counter = 8
			count, err := rp.VerifyAssertion(challenge, cred, auth.Get(challenge))
			if err != nil || count != 8 {
				t.Errorf("assertion: %d, %v", count, err)
			}
		})
	}
}

// Both ceremonies refuse a response that was made elsewhere, for another
// challenge or without checking who is at the authenticator.
func TestRefusedResponses(t *testing.T) {
	for name, change := range map[string]func(*webauthntest.Authenticator){
		"another origin":    func(a *webauthntest.Authenticator) { a.Origin = "https://blog.dev.example.com" },
		"plain HTTP":        func(a *webauthntest.Authenticator) { a.Origin = "http://console.dev.example.com" },
		"another site":      func(a *webauthntest.Authenticator) { a.RPID = "dev.example.com" },
		"embedded page":     func(a *webauthntest.Authenticator) { a.CrossOrigin = true },
		"no user present":   func(a *webauthntest.Authenticator) { a.Flags = 0x04 },
		"user not verified": func(a *webauthntest.Authenticator) { a.Flags = 0x01 },
	} {
		t.Run(name, func(t *testing.T) {
			auth := webauthntest.New(t, rp)
			cred, err := rp.VerifyRegistration(challenge, auth.Create(challenge))
			if err != nil {
				t.Fatal(err)
			}
			change(auth)
			if _, err := rp.VerifyRegistration(challenge, auth.Create(challenge)); !errors.Is(err, webauthn.ErrInvalid) {
				t.Errorf("registration: %v", err)
			}
			if _, err := rp.VerifyAssertion(challenge, cred, auth.Get(challenge)); !errors.Is(err, webauthn.ErrInvalid) {
				t.Errorf("assertion: %v", err)
			}
		})
	}
}

func TestRefusedChallengesAndTypes(t *testing.T) {
	auth := webauthntest.New(t, rp)
	reg := auth.Create(challenge)
	cred, err := rp.VerifyRegistration(challenge, reg)
	if err != nil {
		t.Fatal(err)
	}
	other := []byte("another challenge")
	if _, err := rp.VerifyRegistration(other, reg); !errors.Is(err, webauthn.ErrInvalid) {
		t.Errorf("registration for another challenge: %v", err)
	}
	if _, err := rp.VerifyAssertion(other, cred, auth.Get(challenge)); !errors.Is(err, webauthn.ErrInvalid) {
		t.Errorf("assertion for another challenge: %v", err)
	}
	if _, err := rp.VerifyAssertion(nil, cred, auth.Get(nil)); !errors.Is(err, webauthn.ErrInvalid) {
		t.Errorf("assertion for an empty challenge: %v", err)
	}
	// The response to one ceremony does not serve for the other.
	swapped := reg
	swapped.ClientDataJSON = auth.Get(challenge).ClientDataJSON
	if _, err := rp.VerifyRegistration(challenge, swapped); !errors.Is(err, webauthn.ErrInvalid) {
		t.Errorf("registration with assertion client data: %v", err)
	}
	get := auth.Get(challenge)
	get.ClientDataJSON = reg.ClientDataJSON
	if _, err := rp.VerifyAssertion(challenge, cred, get); !errors.Is(err, webauthn.ErrInvalid) {
		t.Errorf("assertion with registration client data: %v", err)
	}
}

func TestRefusedSignatures(t *testing.T) {
	auth, other := webauthntest.New(t, rp), webauthntest.New(t, rp)
	cred, err := rp.VerifyRegistration(challenge, auth.Create(challenge))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rp.VerifyAssertion(challenge, cred, other.Get(challenge)); !errors.Is(err, webauthn.ErrInvalid) {
		t.Errorf("another passkey's signature: %v", err)
	}
	// The counter is covered by the signature.
	tampered := auth.Get(challenge)
	tampered.AuthenticatorData[36]++
	if _, err := rp.VerifyAssertion(challenge, cred, tampered); !errors.Is(err, webauthn.ErrInvalid) {
		t.Errorf("changed authenticator data: %v", err)
	}
	empty := auth.Get(challenge)
	empty.Signature = nil
	if _, err := rp.VerifyAssertion(challenge, cred, empty); !errors.Is(err, webauthn.ErrInvalid) {
		t.Errorf("no signature: %v", err)
	}
}

func TestRefusedKeysAndTruncatedData(t *testing.T) {
	auth := webauthntest.New(t, rp)
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	wrongCurve, err := x509.MarshalPKIXPublicKey(p384.Public())
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*webauthn.Registration){
		"unknown algorithm":   func(r *webauthn.Registration) { r.Algorithm = -8 },
		"mismatched key type": func(r *webauthn.Registration) { r.Algorithm = webauthn.RS256 },
		"another curve":       func(r *webauthn.Registration) { r.PublicKey = wrongCurve },
		"no key":              func(r *webauthn.Registration) { r.PublicKey = nil },
		"client data":         func(r *webauthn.Registration) { r.ClientDataJSON = []byte("{") },
		"no credential flag":  func(r *webauthn.Registration) { r.AuthenticatorData[32] &^= 0x40 },
	} {
		reg := auth.Create(challenge)
		change(&reg)
		if _, err := rp.VerifyRegistration(challenge, reg); !errors.Is(err, webauthn.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Every shorter prefix up to the end of the credential ID is refused
	// without a panic.
	whole := auth.Create(challenge)
	for n := range 37 + 18 + len(auth.CredentialID) {
		reg := whole
		reg.AuthenticatorData = whole.AuthenticatorData[:n]
		if _, err := rp.VerifyRegistration(challenge, reg); !errors.Is(err, webauthn.ErrInvalid) {
			t.Fatalf("%d bytes of authenticator data: %v", n, err)
		}
	}
	weak := webauthntest.NewRSA(t, rp, 1024)
	if _, err := rp.VerifyRegistration(challenge, weak.Create(challenge)); !errors.Is(err, webauthn.ErrInvalid) {
		t.Errorf("a 1024 bit RSA key: %v", err)
	}
}
