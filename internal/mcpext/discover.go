package mcpext

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/klahr/dash/internal/httpjson"
	"github.com/klahr/dash/internal/store"
)

// maxMetadata bounds a metadata document or registration answer.
const maxMetadata = 1 << 20

// Discovery is what Dash found out about an MCP server's sign-in.
type Discovery struct {
	Resource      string   // the resource the tokens are asked for (RFC 8707)
	Issuer        string   // its authorization server
	AuthURL       string   // authorization_endpoint
	TokenURL      string   // token_endpoint
	RegisterURL   string   // registration_endpoint ("": no dynamic client registration)
	RevokeURL     string   // revocation_endpoint ("": none)
	Scopes        []string // the scopes to ask for (none: the server's default)
	AuthMethods   []string // token_endpoint_auth_methods_supported
	NoAuthNeeded  bool     // the server answered without asking for a sign-in
	FromWellKnown bool     // the protected-resource metadata wasn't named by a 401 but found at its well-known place
}

// Meta is d as a connection keeps it.
func (d Discovery) Meta() store.MCPMeta {
	return store.MCPMeta{Resource: d.Resource, Issuer: d.Issuer, AuthURL: d.AuthURL, TokenURL: d.TokenURL,
		RegisterURL: d.RegisterURL, RevokeURL: d.RevokeURL, Scopes: d.Scopes}
}

// protectedResource is RFC 9728 protected-resource metadata.
type protectedResource struct {
	Resource             string   `json:"resource"`
	AuthorizationServers []string `json:"authorization_servers"`
	ScopesSupported      []string `json:"scopes_supported"`
}

// authServer is RFC 8414 authorization-server metadata (or OpenID
// Connect discovery, which has the same fields).
type authServer struct {
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	RegistrationEndpoint  string   `json:"registration_endpoint"`
	RevocationEndpoint    string   `json:"revocation_endpoint"`
	ScopesSupported       []string `json:"scopes_supported"`
	CodeChallengeMethods  []string `json:"code_challenge_methods_supported"`
	TokenAuthMethods      []string `json:"token_endpoint_auth_methods_supported"`
}

// Discover finds the sign-in of the MCP server at serverURL: it calls the
// server without a token, reads the protected-resource metadata its 401
// names (or the one at its well-known place), and then its authorization
// server's metadata. A server without either is taken, as the MCP spec's
// first version did, to be its own authorization server at the default
// paths. Every URL found is checked as the server URL was (no private
// addresses unless allowPrivate).
func Discover(ctx context.Context, client *http.Client, serverURL string, allowPrivate bool) (Discovery, error) {
	u, err := CheckURL(serverURL, allowPrivate)
	if err != nil {
		return Discovery{}, err
	}
	var d Discovery
	prmURL, scope, status, err := probe(ctx, client, u.String())
	if err != nil {
		return d, fmt.Errorf("can't reach the MCP server: %w", err)
	}
	if status == http.StatusNotFound {
		return d, errors.New("there is no MCP server at that URL (404): check its path, often /mcp")
	}
	if status/100 == 2 {
		d.NoAuthNeeded = true
	}
	if scope != "" {
		d.Scopes = strings.Fields(scope)
	}
	var prm *protectedResource
	if prmURL != "" {
		if err := checkEndpoint(prmURL, allowPrivate); err != nil {
			return d, err
		}
		var p protectedResource
		if err := getJSON(ctx, client, prmURL, &p); err != nil {
			return d, fmt.Errorf("the server's protected-resource metadata: %w", err)
		}
		prm = &p
	} else {
		for _, w := range wellKnown(u, "oauth-protected-resource") {
			var p protectedResource
			if getJSON(ctx, client, w, &p) == nil {
				prm, d.FromWellKnown = &p, true
				break
			}
		}
	}
	d.Resource = canonical(u)
	issuer := originOf(u)
	if prm != nil {
		if prm.Resource != "" {
			if !sameResource(prm.Resource, u) {
				return d, fmt.Errorf("the server's metadata is for %s, not %s", prm.Resource, d.Resource)
			}
			d.Resource = prm.Resource
		}
		if len(prm.AuthorizationServers) == 0 {
			return d, errors.New("the server's protected-resource metadata names no authorization server")
		}
		issuer = prm.AuthorizationServers[0]
		if len(d.Scopes) == 0 {
			d.Scopes = prm.ScopesSupported
		}
	}
	if err := checkEndpoint(issuer, allowPrivate); err != nil {
		return d, err
	}
	iu, err := url.Parse(issuer)
	if err != nil {
		return d, fmt.Errorf("authorization server %q: %w", issuer, err)
	}
	d.Issuer = issuer
	as, found := authServer{}, false
	for _, w := range authServerWellKnown(iu) {
		if getJSON(ctx, client, w, &as) == nil && as.AuthorizationEndpoint != "" && as.TokenEndpoint != "" {
			found = true
			break
		}
		as = authServer{}
	}
	switch {
	case found:
		if as.Issuer != "" && strings.TrimRight(as.Issuer, "/") != strings.TrimRight(issuer, "/") {
			return d, fmt.Errorf("the authorization server's metadata is for %s, not %s", as.Issuer, issuer)
		}
		if len(as.CodeChallengeMethods) > 0 && !slices.Contains(as.CodeChallengeMethods, "S256") {
			return d, errors.New("the authorization server doesn't support PKCE with S256, which Dash needs")
		}
	case prm == nil:
		// No metadata at all: the 2025-03-26 spec's default endpoints.
		base := originOf(u)
		as = authServer{AuthorizationEndpoint: base + "/authorize", TokenEndpoint: base + "/token", RegistrationEndpoint: base + "/register"}
	default:
		return d, fmt.Errorf("the authorization server %s publishes no metadata", issuer)
	}
	d.AuthURL, d.TokenURL, d.RegisterURL, d.RevokeURL = as.AuthorizationEndpoint, as.TokenEndpoint, as.RegistrationEndpoint, as.RevocationEndpoint
	d.AuthMethods = as.TokenAuthMethods
	for _, e := range []string{d.AuthURL, d.TokenURL, d.RegisterURL, d.RevokeURL} {
		if err := checkEndpoint(e, allowPrivate); err != nil {
			return d, err
		}
	}
	return d, nil
}

// probe calls the MCP server without a token (an initialize request) and
// returns what its answer says of the sign-in: the resource_metadata and
// scope of a 401's WWW-Authenticate, and its status.
func probe(ctx context.Context, client *http.Client, serverURL string) (prm, scope string, status int, err error) {
	body := `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"Dash","version":"1"}}}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, serverURL, strings.NewReader(body))
	if err != nil {
		return "", "", 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := client.Do(req)
	if err != nil {
		return "", "", 0, err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		for _, h := range res.Header.Values("WWW-Authenticate") {
			p := authParams(h)
			if v := p["resource_metadata"]; v != "" && prm == "" {
				if ru, err := res.Request.URL.Parse(v); err == nil {
					prm = ru.String()
				}
			}
			if v := p["scope"]; v != "" && scope == "" {
				scope = v
			}
		}
	}
	return prm, scope, res.StatusCode, nil
}

// authParams are the auth-params of a WWW-Authenticate challenge
// (Bearer realm="x", resource_metadata="…", scope="a b"), names in lower case.
func authParams(h string) map[string]string {
	out := map[string]string{}
	if i := strings.IndexByte(h, ' '); i > 0 && !strings.Contains(h[:i], "=") {
		h = h[i+1:]
	}
	for len(h) > 0 {
		h = strings.TrimLeft(h, " ,")
		eq := strings.IndexByte(h, '=')
		if eq <= 0 {
			break
		}
		name := strings.ToLower(strings.TrimSpace(h[:eq]))
		h = h[eq+1:]
		var val string
		if strings.HasPrefix(h, `"`) {
			var b strings.Builder
			i := 1
			for ; i < len(h) && h[i] != '"'; i++ {
				if h[i] == '\\' && i+1 < len(h) {
					i++
				}
				b.WriteByte(h[i])
			}
			val, h = b.String(), h[min(i+1, len(h)):]
		} else {
			end := strings.IndexByte(h, ',')
			if end < 0 {
				end = len(h)
			}
			val, h = strings.TrimSpace(h[:end]), h[end:]
		}
		out[name] = val
	}
	return out
}

// wellKnown are where RFC 9728 (or 8414) metadata named kind is for u: with
// u's path inserted after the well-known part, then at the root.
func wellKnown(u *url.URL, kind string) []string {
	base := originOf(u)
	p := strings.TrimRight(u.EscapedPath(), "/")
	if p == "" {
		return []string{base + "/.well-known/" + kind}
	}
	return []string{base + "/.well-known/" + kind + p, base + "/.well-known/" + kind}
}

// authServerWellKnown are where an authorization server at issuer u keeps
// its metadata, in the MCP spec's order.
func authServerWellKnown(u *url.URL) []string {
	base := originOf(u)
	p := strings.TrimRight(u.EscapedPath(), "/")
	if p == "" {
		return []string{base + "/.well-known/oauth-authorization-server", base + "/.well-known/openid-configuration"}
	}
	return []string{base + "/.well-known/oauth-authorization-server" + p, base + "/.well-known/openid-configuration" + p,
		base + p + "/.well-known/openid-configuration"}
}

func originOf(u *url.URL) string { return u.Scheme + "://" + u.Host }

// canonical is u as an RFC 8707 resource: lower-case scheme and host, no
// fragment, no trailing slash.
func canonical(u *url.URL) string {
	c := *u
	c.Scheme, c.Host, c.Fragment, c.RawFragment = strings.ToLower(c.Scheme), strings.ToLower(c.Host), "", ""
	s := c.String()
	if c.RawQuery == "" {
		s = strings.TrimRight(s, "/")
	}
	return s
}

// sameResource reports whether resource (from the server's metadata) is
// the server at u: the same origin, and u's URL is it or under it.
func sameResource(resource string, u *url.URL) bool {
	r, err := url.Parse(resource)
	if err != nil || !strings.EqualFold(r.Scheme, u.Scheme) || !strings.EqualFold(r.Host, u.Host) {
		return false
	}
	rp, up := strings.TrimRight(r.Path, "/"), strings.TrimRight(u.Path, "/")
	return up == rp || strings.HasPrefix(up, rp+"/")
}

// getJSON GETs raw and decodes its JSON answer into out.
func getJSON(ctx context.Context, client *http.Client, raw string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", raw, res.Status)
	}
	b, err := httpjson.ReadBody(res.Body, maxMetadata)
	if err != nil {
		return fmt.Errorf("%s: %w", raw, err)
	}
	return json.NewDecoder(bytes.NewReader(b)).Decode(out)
}
