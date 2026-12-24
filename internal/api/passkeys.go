package api

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tricknotes/koroku/internal/store"
	"github.com/tricknotes/koroku/internal/webauthn"
)

// Passkeys confirm dangerous operations in place of a new GitHub login
// (ARCHITECTURE 10.13). They never log anyone in.

const (
	// maxPasskeys bounds the passkeys of each user.
	maxPasskeys = 10
	// challengeLifetime is how long the user has to answer the browser's
	// passkey dialog.
	challengeLifetime = 5 * time.Minute
	// maxChallenges bounds the open challenges of one session.
	maxChallenges = 10
)

// What a dangerous operation asks of the user, as reported by the API.
const (
	reauthGitHub  = "github"
	reauthPasskey = "passkey"
)

type challengePurpose int

const (
	challengeRegister challengePurpose = iota + 1
	challengeConfirm
)

type issuedChallenge struct {
	session string
	purpose challengePurpose
	expires time.Time
}

// challengeSet remembers the challenges handed out until they are answered.
// It lives in memory: a restart only makes the user start over.
type challengeSet struct {
	mu   sync.Mutex
	open map[string]issuedChallenge
}

// issue returns a new challenge for one use by a session.
func (c *challengeSet) issue(session string, purpose challengePurpose, now time.Time) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	value := base64.RawURLEncoding.EncodeToString(raw)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.open == nil {
		c.open = map[string]issuedChallenge{}
	}
	count, oldest := 0, ""
	for key, ch := range c.open {
		if !now.Before(ch.expires) {
			delete(c.open, key)
			continue
		}
		if ch.session != session {
			continue
		}
		count++
		if oldest == "" || ch.expires.Before(c.open[oldest].expires) {
			oldest = key
		}
	}
	if count >= maxChallenges {
		delete(c.open, oldest)
	}
	c.open[value] = issuedChallenge{session: session, purpose: purpose, expires: now.Add(challengeLifetime)}
	return value, nil
}

// take uses up the challenge a response claims to answer. It returns nil
// unless the challenge was issued to this session for this purpose and is
// still fresh.
func (c *challengeSet) take(clientDataJSON []byte, session string, purpose challengePurpose, now time.Time) []byte {
	value, err := webauthn.Challenge(clientDataJSON)
	if err != nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, ok := c.open[value]
	if !ok || ch.session != session || ch.purpose != purpose {
		return nil
	}
	delete(c.open, value)
	if !now.Before(ch.expires) {
		return nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil
	}
	return raw
}

// base64URL is binary data in the form browsers use for WebAuthn.
type base64URL []byte

func (b base64URL) MarshalText() ([]byte, error) {
	return []byte(base64.RawURLEncoding.EncodeToString(b)), nil
}

func (b *base64URL) UnmarshalText(text []byte) error {
	raw, err := base64.RawURLEncoding.DecodeString(string(text))
	if err != nil {
		return errors.New("must be base64url without padding")
	}
	*b = raw
	return nil
}

type passkeyJSON struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

func passkeyView(p store.Passkey) passkeyJSON {
	return passkeyJSON{ID: p.ID, Name: p.Name, CreatedAt: p.CreatedAt, LastUsedAt: p.LastUsedAt}
}

// passkeySession returns the session passkeys belong to. In
// --insecure-no-auth mode there is no user to protect.
func (s *Server) passkeySession(w http.ResponseWriter, r *http.Request) (store.Session, bool) {
	sess, ok := sessionFrom(r)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "not_configured", "passkeys need the GitHub login")
	}
	return sess, ok
}

func (s *Server) relyingParty() (webauthn.RelyingParty, error) {
	return webauthn.NewRelyingParty(s.auth.ConsoleURL)
}

func (s *Server) handleListPasskeys(w http.ResponseWriter, r *http.Request) {
	who, _ := actorFrom(r)
	list, err := s.store.ListPasskeys(r.Context(), who.UserID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := []passkeyJSON{}
	for _, p := range list {
		out = append(out, passkeyView(p))
	}
	writeJSON(w, http.StatusOK, map[string]any{"passkeys": out})
}

// handlePasskeyOptions starts a registration. The first passkey needs a
// recent GitHub login and further ones a passkey, so that a stolen cookie
// cannot add its own.
func (s *Server) handlePasskeyOptions(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.passkeySession(w, r)
	if !ok || !s.requireRecentAuth(w, r) {
		return
	}
	rp, err := s.relyingParty()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	existing, err := s.store.ListPasskeys(r.Context(), sess.GitHubUserID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if len(existing) >= maxPasskeys {
		writeTooManyPasskeys(w)
		return
	}
	// The user handle must not carry personal data, not even the public
	// GitHub ID (https://www.w3.org/TR/webauthn-3/#sctn-user-handle-privacy),
	// and koroku never needs to read it back.
	handle := make([]byte, 32)
	if _, err := rand.Read(handle); err != nil {
		s.internalError(w, r, err)
		return
	}
	challenge, err := s.challenges.issue(sess.TokenHash, challengeRegister, s.clock.Now())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"challenge":              challenge,
		"rp_id":                  rp.ID,
		"user_handle":            base64URL(handle),
		"user_name":              sess.Login,
		"algorithms":             []int{webauthn.ES256, webauthn.RS256},
		"exclude_credential_ids": credentialIDs(existing),
		"timeout_ms":             challengeLifetime.Milliseconds(),
	})
}

func credentialIDs(list []store.Passkey) []base64URL {
	out := []base64URL{}
	for _, p := range list {
		out = append(out, p.CredentialID)
	}
	return out
}

func writeTooManyPasskeys(w http.ResponseWriter) {
	writeError(w, http.StatusConflict, "too_many_passkeys", "delete a passkey before registering another")
}

func writeInvalidPasskey(w http.ResponseWriter) {
	writeError(w, http.StatusUnprocessableEntity, "passkey_invalid", "the passkey response could not be verified")
}

// handleCreatePasskey finishes a registration.
func (s *Server) handleCreatePasskey(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name              string    `json:"name"`
		ClientDataJSON    base64URL `json:"client_data_json"`
		AuthenticatorData base64URL `json:"authenticator_data"`
		PublicKey         base64URL `json:"public_key"`
		Algorithm         int       `json:"algorithm"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	if msg := validTokenName(body.Name); msg != "" {
		writeValidationError(w, fieldErrors{"name": msg})
		return
	}
	sess, ok := s.passkeySession(w, r)
	// Asked again here: what the user had to pass may have changed since
	// the registration started.
	if !ok || !s.requireRecentAuth(w, r) {
		return
	}
	rp, err := s.relyingParty()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	now := s.clock.Now()
	cred, err := rp.VerifyRegistration(
		s.challenges.take(body.ClientDataJSON, sess.TokenHash, challengeRegister, now),
		webauthn.Registration{
			ClientDataJSON: body.ClientDataJSON, AuthenticatorData: body.AuthenticatorData,
			PublicKey: body.PublicKey, Algorithm: body.Algorithm,
		})
	if err != nil {
		s.log.Warn("passkey registration refused", "login", sess.Login, "error", err)
		writeInvalidPasskey(w)
		return
	}
	id, err := randomID()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	p := store.Passkey{
		ID: id, GitHubUserID: sess.GitHubUserID, Login: sess.Login, Name: body.Name,
		CredentialID: cred.ID, PublicKey: cred.PublicKey, Algorithm: cred.Algorithm, SignCount: cred.SignCount,
		CreatedAt: now,
	}
	err = s.store.AddPasskey(r.Context(), p, maxPasskeys)
	switch {
	case errors.Is(err, store.ErrTooManyPasskeys):
		writeTooManyPasskeys(w)
		return
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "passkey_exists", "this passkey is registered already")
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	s.log.Info("passkey registered", "login", sess.Login, "passkey_id", p.ID)
	// Registering verified the user. Without this the user would only have
	// to confirm once more.
	if err := s.store.ConfirmSession(r.Context(), sess.TokenHash, now); err != nil {
		s.log.Warn("confirming the session failed", "error", err)
	}
	writeJSON(w, http.StatusCreated, passkeyView(p))
}

// handleDeletePasskey removes one of the user's own passkeys. Without a
// confirmation a stolen cookie could turn the protection off.
func (s *Server) handleDeletePasskey(w http.ResponseWriter, r *http.Request) {
	if !s.requireRecentAuth(w, r) {
		return
	}
	who, _ := actorFrom(r)
	id := r.PathValue("id")
	err := s.store.DeletePasskey(r.Context(), who.UserID, id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "passkey_not_found", "no such passkey")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.log.Info("passkey deleted", "login", who.Login, "passkey_id", id)
	w.WriteHeader(http.StatusNoContent)
}

// handleConfirmOptions starts a confirmation with one of the user's passkeys.
func (s *Server) handleConfirmOptions(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.passkeySession(w, r)
	if !ok {
		return
	}
	rp, err := s.relyingParty()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	list, err := s.store.ListPasskeys(r.Context(), sess.GitHubUserID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if len(list) == 0 {
		writeError(w, http.StatusConflict, "no_passkeys", "no passkey is registered")
		return
	}
	challenge, err := s.challenges.issue(sess.TokenHash, challengeConfirm, s.clock.Now())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"challenge":      challenge,
		"rp_id":          rp.ID,
		"credential_ids": credentialIDs(list),
		"timeout_ms":     challengeLifetime.Milliseconds(),
	})
}

// handleConfirm checks the use of a passkey and opens ReauthWindow for the
// session.
func (s *Server) handleConfirm(w http.ResponseWriter, r *http.Request) {
	var body struct {
		CredentialID      base64URL `json:"credential_id"`
		ClientDataJSON    base64URL `json:"client_data_json"`
		AuthenticatorData base64URL `json:"authenticator_data"`
		Signature         base64URL `json:"signature"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	sess, ok := s.passkeySession(w, r)
	if !ok {
		return
	}
	rp, err := s.relyingParty()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	now := s.clock.Now()
	challenge := s.challenges.take(body.ClientDataJSON, sess.TokenHash, challengeConfirm, now)
	list, err := s.store.ListPasskeys(r.Context(), sess.GitHubUserID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	var used store.Passkey
	for _, p := range list {
		if string(p.CredentialID) == string(body.CredentialID) {
			used = p
		}
	}
	if used.ID == "" {
		// Deleted since the browser was asked, or not this user's.
		writeInvalidPasskey(w)
		return
	}
	count, err := rp.VerifyAssertion(challenge,
		webauthn.Credential{ID: used.CredentialID, PublicKey: used.PublicKey, Algorithm: used.Algorithm},
		webauthn.Assertion{
			ClientDataJSON: body.ClientDataJSON, AuthenticatorData: body.AuthenticatorData, Signature: body.Signature,
		})
	if err == nil {
		err = s.store.UsePasskey(r.Context(), used.ID, count, sess.TokenHash, now)
	}
	switch {
	case errors.Is(err, webauthn.ErrInvalid), errors.Is(err, store.ErrPasskeyCounter), errors.Is(err, store.ErrNotFound):
		s.log.Warn("passkey confirmation refused", "login", sess.Login, "passkey_id", used.ID, "error", err)
		writeInvalidPasskey(w)
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"reauth_until": now.Add(ReauthWindow)})
}
