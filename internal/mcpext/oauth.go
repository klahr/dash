package mcpext

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/klahr/dash/internal/httpjson"
	"github.com/klahr/dash/internal/store"
	"github.com/klahr/dash/internal/textutil"
)

// ClientName is the name Dash registers itself with.
const ClientName = "Dash"

// Client is how Dash is registered with an authorization server.
type Client struct {
	ID, Secret string
	AuthMethod string // none, client_secret_post or client_secret_basic
	Registered bool   // by dynamic client registration
}

// ErrNoRegistration is an authorization server without dynamic client
// registration: the user gives a client id (and secret) they registered.
var ErrNoRegistration = errors.New("this server doesn't let Dash register itself: register an OAuth client there with the redirect URI shown, and enter its client ID (and secret)")

// Register registers Dash with d's authorization server (RFC 7591) for
// redirectURI.
func Register(ctx context.Context, client *http.Client, d Discovery, redirectURI string) (Client, error) {
	if d.RegisterURL == "" {
		return Client{}, ErrNoRegistration
	}
	method := "none"
	if len(d.AuthMethods) > 0 && !slices.Contains(d.AuthMethods, "none") {
		method = "client_secret_post"
		if !slices.Contains(d.AuthMethods, method) && slices.Contains(d.AuthMethods, "client_secret_basic") {
			method = "client_secret_basic"
		}
	}
	reg := map[string]any{
		"client_name":                ClientName,
		"redirect_uris":              []string{redirectURI},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": method,
	}
	if len(d.Scopes) > 0 {
		reg["scope"] = strings.Join(d.Scopes, " ")
	}
	b, _ := json.Marshal(reg)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.RegisterURL, bytes.NewReader(b))
	if err != nil {
		return Client{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return Client{}, fmt.Errorf("register with the authorization server: %w", err)
	}
	defer res.Body.Close()
	body, err := httpjson.ReadBody(res.Body, maxMetadata)
	if err != nil {
		return Client{}, fmt.Errorf("register with the authorization server: %w", err)
	}
	if res.StatusCode != http.StatusCreated && res.StatusCode != http.StatusOK {
		return Client{}, fmt.Errorf("the authorization server refused to register Dash: %s", oauthErrText(res.Status, body))
	}
	var out struct {
		ClientID   string `json:"client_id"`
		Secret     string `json:"client_secret"`
		AuthMethod string `json:"token_endpoint_auth_method"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.ClientID == "" {
		return Client{}, errors.New("the authorization server's registration answer has no client_id")
	}
	c := Client{ID: out.ClientID, Secret: out.Secret, AuthMethod: out.AuthMethod, Registered: true}
	if c.AuthMethod == "" {
		c.AuthMethod = method
	}
	if c.Secret == "" {
		c.AuthMethod = "none"
	}
	return c, nil
}

// Flow is one sign-in under way: its state, PKCE verifier and redirect URI.
type Flow struct {
	State, Verifier, RedirectURI string
}

// NewFlow starts a sign-in that comes back to redirectURI.
func NewFlow(redirectURI string) Flow {
	return Flow{State: rand.Text(), Verifier: rand.Text() + rand.Text(), RedirectURI: redirectURI}
}

// challenge is the S256 PKCE challenge of verifier.
func challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// AuthCodeURL is where the browser goes to sign in to m's server for f.
func AuthCodeURL(m store.MCPMeta, f Flow) (string, error) {
	u, err := url.Parse(m.AuthURL)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", m.ClientID)
	q.Set("redirect_uri", f.RedirectURI)
	q.Set("state", f.State)
	q.Set("code_challenge", challenge(f.Verifier))
	q.Set("code_challenge_method", "S256")
	if m.Resource != "" {
		q.Set("resource", m.Resource)
	}
	if len(m.Scopes) > 0 {
		q.Set("scope", strings.Join(m.Scopes, " "))
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Token is what a token endpoint gave.
type Token struct {
	Access, Refresh string
	Expires         time.Time // zero: not said
}

// TokenError is a token endpoint's refusal. An OAuth error (a 4xx answer)
// means the grant is no good: a new sign-in is needed.
type TokenError struct {
	Status int
	Text   string
}

func (e *TokenError) Error() string { return "the authorization server: " + e.Text }

// Refused reports whether err is the server refusing the grant (not a
// network or server failure, which may pass).
func Refused(err error) bool {
	var te *TokenError
	return errors.As(err, &te) && te.Status >= 400 && te.Status < 500
}

// Exchange exchanges an authorization code for tokens.
func Exchange(ctx context.Context, client *http.Client, m store.MCPMeta, secret string, f Flow, code string, now time.Time) (Token, error) {
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {f.RedirectURI}, "code_verifier": {f.Verifier}}
	return tokenRequest(ctx, client, m, secret, form, now)
}

// Refresh gets new tokens with a refresh token. A server that gives no new
// refresh token keeps the old one.
func Refresh(ctx context.Context, client *http.Client, m store.MCPMeta, secret, refresh string, now time.Time) (Token, error) {
	t, err := tokenRequest(ctx, client, m, secret, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}}, now)
	if err == nil && t.Refresh == "" {
		t.Refresh = refresh
	}
	return t, err
}

// postForm posts form to a token or revocation endpoint with m's client
// authentication, and reads the answer: its response (body closed) and body.
func postForm(ctx context.Context, client *http.Client, endpoint string, form url.Values, m store.MCPMeta, secret string) (*http.Response, []byte, error) {
	basic := secret != "" && m.AuthMethod == "client_secret_basic"
	if !basic {
		form.Set("client_id", m.ClientID)
		if secret != "" {
			form.Set("client_secret", secret)
		}
	}
	// A strings.Reader body lets a 307 or 308 redirect send it again.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, nil, err
	}
	if basic {
		req.SetBasicAuth(url.QueryEscape(m.ClientID), url.QueryEscape(secret))
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer res.Body.Close()
	body, err := httpjson.ReadBody(res.Body, maxMetadata)
	if err != nil {
		return nil, nil, err
	}
	return res, body, nil
}

func tokenRequest(ctx context.Context, client *http.Client, m store.MCPMeta, secret string, form url.Values, now time.Time) (Token, error) {
	if m.Resource != "" {
		form.Set("resource", m.Resource)
	}
	res, body, err := postForm(ctx, client, m.TokenURL, form, m, secret)
	if err != nil {
		return Token{}, err
	}
	if res.StatusCode != http.StatusOK {
		return Token{}, &TokenError{Status: res.StatusCode, Text: oauthErrText(res.Status, body)}
	}
	var out struct {
		Access    string `json:"access_token"`
		Type      string `json:"token_type"`
		Refresh   string `json:"refresh_token"`
		ExpiresIn int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.Access == "" {
		return Token{}, &TokenError{Status: http.StatusBadGateway, Text: "its token answer has no access_token"}
	}
	if out.Type != "" && !strings.EqualFold(out.Type, "bearer") {
		return Token{}, &TokenError{Status: http.StatusBadGateway, Text: "it gave a " + out.Type + " token, not a bearer token"}
	}
	t := Token{Access: out.Access, Refresh: out.Refresh}
	if out.ExpiresIn > 0 {
		t.Expires = now.Add(time.Duration(out.ExpiresIn) * time.Second)
	}
	return t, nil
}

// Revoke revokes token (RFC 7009) where the server supports it; a server
// without revocation is not an error.
func Revoke(ctx context.Context, client *http.Client, m store.MCPMeta, secret, token, hint string) error {
	if m.RevokeURL == "" || token == "" {
		return nil
	}
	form := url.Values{"token": {token}, "token_type_hint": {hint}}
	res, body, err := postForm(ctx, client, m.RevokeURL, form, m, secret)
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		return errors.New(oauthErrText(res.Status, body))
	}
	return nil
}

// oauthErrText is an OAuth error answer as text: its error and
// description, else its status. Never the request (it has secrets).
func oauthErrText(status string, body []byte) string {
	var e struct {
		Error string `json:"error"`
		Desc  string `json:"error_description"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error != "" {
		if e.Desc != "" {
			return clip(e.Error + ": " + e.Desc)
		}
		return clip(e.Error)
	}
	return status
}

// clip shortens an error or audit detail to 300 bytes, at a character boundary.
func clip(s string) string { return textutil.Clip(s, 300) }
