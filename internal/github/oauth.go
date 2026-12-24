package github

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// User is the GitHub account behind a user access token.
type User struct {
	ID        int64
	Login     string
	AvatarURL string
}

// AuthorizeURL returns the address the browser is sent to in order to start
// the web application flow. state is the caller's CSRF token. verifier is the
// PKCE code verifier (RFC 7636: 43 to 128 unreserved characters); only its
// hash is in the address, and ExchangeCode needs the same one. redirectURI
// may be empty to use the callback registered for the app.
func (c *Client) AuthorizeURL(state, verifier, redirectURI string) string {
	challenge := sha256.Sum256([]byte(verifier))
	q := url.Values{}
	q.Set("client_id", c.clientID)
	q.Set("state", state)
	q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(challenge[:]))
	q.Set("code_challenge_method", "S256")
	if redirectURI != "" {
		q.Set("redirect_uri", redirectURI)
	}
	return c.webBase + "/login/oauth/authorize?" + q.Encode()
}

// ExchangeCode trades the code GitHub passed to the callback for a user access
// token. verifier is the one AuthorizeURL was given; GitHub refuses the code
// without it. The token is meant to be used once (see User) and never stored.
// Rejections by GitHub are returned as *OAuthError, which matches ErrUnauthorized.
func (c *Client) ExchangeCode(ctx context.Context, code, verifier, redirectURI string) (userToken string, err error) {
	if c.anonymous() {
		return "", ErrNotConfigured
	}
	if code == "" {
		return "", fmt.Errorf("%w: empty authorization code", ErrInvalidArgument)
	}
	if verifier == "" {
		return "", fmt.Errorf("%w: empty code verifier", ErrInvalidArgument)
	}
	form := url.Values{}
	form.Set("client_id", c.clientID)
	form.Set("client_secret", c.clientSecret)
	form.Set("code", code)
	form.Set("code_verifier", verifier)
	if redirectURI != "" {
		form.Set("redirect_uri", redirectURI)
	}
	// The escaped forms cover an upstream that echoes the raw request body.
	secrets := []string{c.clientSecret, code, url.QueryEscape(c.clientSecret), url.QueryEscape(code), verifier}

	// GitHub reports a rejected exchange with HTTP 200 and an "error" field.
	var resp struct {
		AccessToken      string `json:"access_token"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	_, err = c.do(ctx, call{
		method:  http.MethodPost,
		web:     true,
		path:    "/login/oauth/access_token",
		form:    form,
		secrets: secrets,
	}, &resp)
	if err != nil {
		return "", fmt.Errorf("github: exchange authorization code: %w", err)
	}
	if resp.Error != "" {
		return "", fmt.Errorf("github: exchange authorization code: %w", &OAuthError{
			Code:        sanitize(resp.Error, secrets),
			Description: sanitize(resp.ErrorDescription, secrets),
		})
	}
	if resp.AccessToken == "" {
		return "", errors.New("github: exchange authorization code: response has no access token")
	}
	return resp.AccessToken, nil
}

// User returns the account a user access token belongs to. The caller compares
// the ID with the allowed operator ID.
func (c *Client) User(ctx context.Context, userToken string) (User, error) {
	if userToken == "" {
		return User{}, fmt.Errorf("%w: empty user token", ErrInvalidArgument)
	}
	var resp struct {
		ID        int64  `json:"id"`
		Login     string `json:"login"`
		AvatarURL string `json:"avatar_url"`
	}
	_, err := c.do(ctx, call{
		method: http.MethodGet,
		path:   "/user",
		bearer: userToken,
	}, &resp)
	if err != nil {
		return User{}, fmt.Errorf("github: get authenticated user: %w", err)
	}
	if resp.ID <= 0 {
		return User{}, errors.New("github: get authenticated user: response has no user id")
	}
	return User{ID: resp.ID, Login: resp.Login, AvatarURL: resp.AvatarURL}, nil
}
