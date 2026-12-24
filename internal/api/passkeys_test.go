package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tricknotes/koroku/internal/webauthn"
	"github.com/tricknotes/koroku/internal/webauthn/webauthntest"
)

var consoleRP = webauthn.RelyingParty{ID: "console.dev.example.com", Origin: consoleURL}

func encoded(raw []byte) string { return base64.RawURLEncoding.EncodeToString(raw) }

func encodeJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// challengeOf reads the challenge of an options response.
func challengeOf(t *testing.T, rec *httptest.ResponseRecorder) []byte {
	t.Helper()
	var body struct {
		Challenge string `json:"challenge"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("options: %d %s", rec.Code, rec.Body)
	}
	raw, err := base64.RawURLEncoding.DecodeString(body.Challenge)
	if err != nil || len(raw) != 32 {
		t.Fatalf("challenge %q: %v", body.Challenge, err)
	}
	return raw
}

func registrationBody(t *testing.T, name string, reg webauthn.Registration) string {
	return encodeJSON(t, map[string]any{
		"name": name, "client_data_json": encoded(reg.ClientDataJSON),
		"authenticator_data": encoded(reg.AuthenticatorData),
		"public_key":         encoded(reg.PublicKey), "algorithm": reg.Algorithm,
	})
}

func confirmBody(t *testing.T, id []byte, a webauthn.Assertion) string {
	return encodeJSON(t, map[string]any{
		"credential_id": encoded(id), "client_data_json": encoded(a.ClientDataJSON),
		"authenticator_data": encoded(a.AuthenticatorData), "signature": encoded(a.Signature),
	})
}

// register runs a whole registration and returns the passkey.
func (b *browser) register(auth *webauthntest.Authenticator, name string) passkeyJSON {
	b.t.Helper()
	challenge := challengeOf(b.t, b.do(http.MethodPost, "/api/passkeys/options", "", originHeader))
	rec := b.do(http.MethodPost, "/api/passkeys", registrationBody(b.t, name, auth.Create(challenge)), originHeader)
	var p passkeyJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != http.StatusCreated {
		b.t.Fatalf("register: %d %s", rec.Code, rec.Body)
	}
	return p
}

// confirm answers a confirmation challenge with auth.
func (b *browser) confirm(auth *webauthntest.Authenticator) *httptest.ResponseRecorder {
	b.t.Helper()
	challenge := challengeOf(b.t, b.do(http.MethodPost, "/api/passkeys/confirm/options", "", originHeader))
	return b.do(http.MethodPost, "/api/passkeys/confirm", confirmBody(b.t, auth.CredentialID, auth.Get(challenge)), originHeader)
}

// needsReauth tries a dangerous operation and returns what it asks for, or
// "" when it goes through.
func (b *browser) needsReauth() string {
	b.t.Helper()
	rec := b.do(http.MethodPut, "/api/apps/blog/env", `{"vars":[]}`, originHeader)
	if rec.Code == http.StatusOK {
		return ""
	}
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Details struct {
				Method string `json:"method"`
			} `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusForbidden || body.Error.Code != "reauth_required" {
		b.t.Fatalf("dangerous operation: %d %s", rec.Code, rec.Body)
	}
	return body.Error.Details.Method
}

func (b *browser) reauthState() (until time.Time, method string) {
	b.t.Helper()
	var body struct {
		Until  time.Time `json:"reauth_until"`
		Method string    `json:"reauth_method"`
	}
	rec := b.do(http.MethodGet, "/api/session", "", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		b.t.Fatalf("session: %s", rec.Body)
	}
	return body.Until, body.Method
}

// A user with a passkey confirms with it, and a new GitHub login no longer
// opens the window.
func TestPasskeyReplacesLoggingInAgain(t *testing.T) {
	f := newRoleFixture(t)
	b := f.owner
	if got := b.needsReauth(); got != "" {
		t.Fatalf("right after the login: asked for %q", got)
	}
	f.clk.Advance(ReauthWindow)
	if got := b.needsReauth(); got != reauthGitHub {
		t.Errorf("without a passkey: asked for %q", got)
	}
	if rec := b.do(http.MethodPost, "/api/passkeys/options", "", originHeader); errorCode(t, rec) != "reauth_required" {
		t.Errorf("registering with an old login: %d %s", rec.Code, rec.Body)
	}

	b.login("code-owner")
	auth := webauthntest.New(t, consoleRP)
	p := b.register(auth, "  ノート PC ")
	if p.Name != "ノート PC" || p.LastUsedAt != nil {
		t.Errorf("passkey = %+v", p)
	}
	// Registering verified the user already.
	if got := b.needsReauth(); got != "" {
		t.Errorf("after registering: asked for %q", got)
	}
	if until, method := b.reauthState(); method != reauthPasskey || !until.Equal(f.clk.Now().Add(ReauthWindow)) {
		t.Errorf("session after registering: %v %q", until, method)
	}

	f.clk.Advance(ReauthWindow)
	if got := b.needsReauth(); got != reauthPasskey {
		t.Errorf("after the window: asked for %q", got)
	}
	b.login("code-owner")
	if got := b.needsReauth(); got != reauthPasskey {
		t.Errorf("after a GitHub login: asked for %q", got)
	}
	if until, method := b.reauthState(); method != reauthPasskey || until.After(f.clk.Now()) {
		t.Errorf("session after a GitHub login: %v %q", until, method)
	}

	if rec := b.confirm(auth); rec.Code != http.StatusOK {
		t.Fatalf("confirm: %d %s", rec.Code, rec.Body)
	}
	if got := b.needsReauth(); got != "" {
		t.Errorf("after confirming: asked for %q", got)
	}
	// The confirmation covers one session, not the user's others.
	other := newBrowser(t, f.h)
	other.login("code-owner")
	if got := other.needsReauth(); got != reauthPasskey {
		t.Errorf("another session: asked for %q", got)
	}
	f.clk.Advance(ReauthWindow)
	if got := b.needsReauth(); got != reauthPasskey {
		t.Errorf("after the confirmation expired: asked for %q", got)
	}
	// Other users keep logging in again.
	if until, method := f.as[managerID].reauthState(); method != reauthGitHub || until.IsZero() {
		t.Errorf("a member without a passkey: %v %q", until, method)
	}
}

// Neither adding a passkey nor removing the last one is possible with only
// the GitHub login of the user.
func TestPasskeysAreManagedWithAPasskey(t *testing.T) {
	f := newRoleFixture(t)
	b := f.owner
	first := webauthntest.New(t, consoleRP)
	p := b.register(first, "first")
	b.login("code-owner")

	refused := map[string]*httptest.ResponseRecorder{
		"options": b.do(http.MethodPost, "/api/passkeys/options", "", originHeader),
		"create": b.do(http.MethodPost, "/api/passkeys",
			registrationBody(t, "mine", webauthntest.New(t, consoleRP).Create([]byte("x"))), originHeader),
		"delete": b.do(http.MethodDelete, "/api/passkeys/"+p.ID, "", originHeader),
	}
	for name, rec := range refused {
		if rec.Code != http.StatusForbidden || errorCode(t, rec) != "reauth_required" {
			t.Errorf("%s after a GitHub login: %d %s", name, rec.Code, rec.Body)
		}
	}

	if rec := b.confirm(first); rec.Code != http.StatusOK {
		t.Fatalf("confirm: %d %s", rec.Code, rec.Body)
	}
	f.clk.Advance(time.Second)
	b.register(webauthntest.New(t, consoleRP), "second")
	var list struct {
		Passkeys []passkeyJSON `json:"passkeys"`
	}
	rec := b.do(http.MethodGet, "/api/passkeys", "", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Passkeys) != 2 || list.Passkeys[0].LastUsedAt == nil {
		t.Fatalf("list: %s", rec.Body)
	}
	for _, item := range list.Passkeys {
		if rec := b.do(http.MethodDelete, "/api/passkeys/"+item.ID, "", originHeader); rec.Code != http.StatusNoContent {
			t.Errorf("delete %s: %d %s", item.Name, rec.Code, rec.Body)
		}
	}
	// Back to the GitHub login.
	if _, method := b.reauthState(); method != reauthGitHub {
		t.Errorf("after deleting all: %q", method)
	}
}

// A registration started before the first passkey existed cannot finish with
// only a GitHub login afterwards.
func TestPasskeyRegistrationChecksAgainAtTheEnd(t *testing.T) {
	f := newRoleFixture(t)
	thief := newBrowser(t, f.h)
	thief.login("code-owner")
	challenge := challengeOf(t, thief.do(http.MethodPost, "/api/passkeys/options", "", originHeader))
	f.owner.register(webauthntest.New(t, consoleRP), "real")
	body := registrationBody(t, "stolen", webauthntest.New(t, consoleRP).Create(challenge))
	if rec := thief.do(http.MethodPost, "/api/passkeys", body, originHeader); errorCode(t, rec) != "reauth_required" {
		t.Errorf("late registration: %d %s", rec.Code, rec.Body)
	}
}

func TestPasskeyConfirmationsRefused(t *testing.T) {
	f := newRoleFixture(t)
	b := f.owner
	auth := webauthntest.New(t, consoleRP)
	auth.Counter = 1
	b.register(auth, "key")
	b.login("code-owner")
	options := func(b *browser) []byte {
		return challengeOf(t, b.do(http.MethodPost, "/api/passkeys/confirm/options", "", originHeader))
	}
	send := func(b *browser, id []byte, a webauthn.Assertion) *httptest.ResponseRecorder {
		return b.do(http.MethodPost, "/api/passkeys/confirm", confirmBody(t, id, a), originHeader)
	}
	refuse := func(name string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code != http.StatusUnprocessableEntity || errorCode(t, rec) != "passkey_invalid" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
		if got := b.needsReauth(); got != reauthPasskey {
			t.Errorf("%s: the window opened", name)
		}
	}

	auth.Counter = 2
	refuse("a challenge koroku did not issue", send(b, auth.CredentialID, auth.Get([]byte("made up"))))
	other := newBrowser(t, f.h)
	other.login("code-owner")
	refuse("another session's challenge", send(b, auth.CredentialID, auth.Get(options(other))))
	expired := options(b)
	f.clk.Advance(challengeLifetime)
	refuse("an expired challenge", send(b, auth.CredentialID, auth.Get(expired)))
	stranger := webauthntest.New(t, consoleRP)
	refuse("an unregistered passkey", send(b, stranger.CredentialID, stranger.Get(options(b))))
	refuse("another key's signature", send(b, auth.CredentialID, stranger.Get(options(b))))
	auth.Counter = 1
	refuse("a counter that stands still", send(b, auth.CredentialID, auth.Get(options(b))))
	// A member's passkey is no use in the owner's session.
	member := webauthntest.New(t, consoleRP)
	f.as[managerID].login("code-max")
	f.as[managerID].register(member, "member")
	refuse("another user's passkey", send(b, member.CredentialID, member.Get(options(b))))

	auth.Counter = 3
	if rec := b.confirm(auth); rec.Code != http.StatusOK {
		t.Fatalf("a good answer: %d %s", rec.Code, rec.Body)
	}
	// Synced passkeys have no counter, so only the challenge stops a replay.
	synced := webauthntest.New(t, consoleRP)
	b.register(synced, "synced")
	answer := synced.Get(options(b))
	if rec := send(b, synced.CredentialID, answer); rec.Code != http.StatusOK {
		t.Fatalf("a good answer of a synced passkey: %d %s", rec.Code, rec.Body)
	}
	// Within the challenge's lifetime, in a session not confirmed yet.
	if err := f.srv.store.ConfirmSession(t.Context(), hashToken(b.cookies[secureSessionCookie].Value), f.clk.Now().Add(-ReauthWindow)); err != nil {
		t.Fatal(err)
	}
	refuse("the same answer again", send(b, synced.CredentialID, answer))

	if rec := f.as[viewerID].do(http.MethodPost, "/api/passkeys/confirm/options", "", originHeader); rec.Code != http.StatusConflict ||
		errorCode(t, rec) != "no_passkeys" {
		t.Errorf("confirm without passkeys: %d %s", rec.Code, rec.Body)
	}
}

func TestPasskeyRegistrationsRefused(t *testing.T) {
	f := newRoleFixture(t)
	b := f.owner
	options := func() []byte {
		return challengeOf(t, b.do(http.MethodPost, "/api/passkeys/options", "", originHeader))
	}
	auth := webauthntest.New(t, consoleRP)
	if rec := b.do(http.MethodPost, "/api/passkeys", registrationBody(t, " ", auth.Create(options())), originHeader); errorCode(t, rec) != "validation_failed" {
		t.Errorf("no name: %d %s", rec.Code, rec.Body)
	}
	if rec := b.do(http.MethodPost, "/api/passkeys", registrationBody(t, "x", auth.Create([]byte("made up"))), originHeader); errorCode(t, rec) != "passkey_invalid" {
		t.Errorf("a made-up challenge: %d %s", rec.Code, rec.Body)
	}
	sibling := webauthntest.New(t, webauthn.RelyingParty{ID: "console.dev.example.com", Origin: "https://blog.dev.example.com"})
	if rec := b.do(http.MethodPost, "/api/passkeys", registrationBody(t, "x", sibling.Create(options())), originHeader); errorCode(t, rec) != "passkey_invalid" {
		t.Errorf("a hosted app's page: %d %s", rec.Code, rec.Body)
	}
	b.register(auth, "key")
	if rec := b.do(http.MethodPost, "/api/passkeys", registrationBody(t, "again", auth.Create(options())), originHeader); rec.Code != http.StatusConflict ||
		errorCode(t, rec) != "passkey_exists" {
		t.Errorf("the same passkey: %d %s", rec.Code, rec.Body)
	}
	for range maxPasskeys - 1 {
		b.register(webauthntest.New(t, consoleRP), "more")
	}
	if rec := b.do(http.MethodPost, "/api/passkeys/options", "", originHeader); rec.Code != http.StatusConflict ||
		errorCode(t, rec) != "too_many_passkeys" {
		t.Errorf("over the limit: %d %s", rec.Code, rec.Body)
	}
}

// The owner sees everyone's sessions and tokens, but passkeys are each
// user's own.
func TestPasskeysBelongToTheirUser(t *testing.T) {
	f := newRoleFixture(t)
	p := f.as[viewerID].register(webauthntest.New(t, consoleRP), "vic's")
	if rec := f.owner.do(http.MethodGet, "/api/passkeys", "", nil); strings.TrimSpace(rec.Body.String()) != `{"passkeys":[]}` {
		t.Errorf("the owner's list: %s", rec.Body)
	}
	if rec := f.owner.do(http.MethodDelete, "/api/passkeys/"+p.ID, "", originHeader); rec.Code != http.StatusNotFound ||
		errorCode(t, rec) != "passkey_not_found" {
		t.Errorf("the owner deleting it: %d %s", rec.Code, rec.Body)
	}
}

func TestPasskeysWithoutLogin(t *testing.T) {
	h := newTestServer(t, nil).Handler()
	rec := request(t, h, http.MethodPost, "/api/passkeys/options", "")
	if rec.Code != http.StatusServiceUnavailable || errorCode(t, rec) != "not_configured" {
		t.Errorf("options: %d %s", rec.Code, rec.Body)
	}
}

func TestChallengesAreBounded(t *testing.T) {
	set, now := &challengeSet{}, time.Now()
	first, err := set.issue("a", challengeConfirm, now)
	if err != nil {
		t.Fatal(err)
	}
	kept, _ := set.issue("b", challengeConfirm, now)
	for i := range maxChallenges {
		if _, err := set.issue("a", challengeConfirm, now.Add(time.Duration(i+1)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	answer := func(value string) []byte { return []byte(`{"challenge":"` + value + `"}`) }
	if set.take(answer(first), "a", challengeConfirm, now) != nil {
		t.Error("the oldest challenge outlived the limit")
	}
	if set.take(answer(kept), "b", challengeRegister, now) != nil {
		t.Error("a confirmation challenge was taken for a registration")
	}
	if set.take(answer(kept), "b", challengeConfirm, now) == nil {
		t.Error("another session's challenge was dropped")
	}
	if _, err := set.issue("c", challengeConfirm, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if len(set.open) != 1 {
		t.Errorf("%d challenges open after the others expired", len(set.open))
	}
}
