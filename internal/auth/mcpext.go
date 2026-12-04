package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/klahr/dash/internal/store"
)

// Audit adds e to the audit log, with r's address (r may be nil), and logs it.
func (a *Auth) Audit(r *http.Request, e store.AuthEvent) { a.audit(r, e) }

// RequestOrigin is the origin r's browser came to (scheme and host), for a
// redirect that must come back to the same host and its session cookie.
func (a *Auth) RequestOrigin(r *http.Request) string {
	scheme := "http"
	if a.Secure(r) {
		scheme = "https"
	}
	return scheme + "://" + a.reqHost(r)
}

// SessionBinding names the browser session ctx's request came with, for
// binding a flow (an OAuth sign-in's state) to it: a hash of its key, never
// the key. "" for a request with a token or no session.
func SessionBinding(ctx context.Context) string {
	id, ok := From(ctx)
	if !ok || id.Token != nil || id.key == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("mcp-flow:" + id.key))
	return hex.EncodeToString(sum[:])
}

// runnerExtPath is tunnel.ExtPath: runners call it with their own token.
const runnerExtPath = "/runner/mcp/ext"

func runnerExt(path string) bool {
	return path == runnerExtPath || strings.HasPrefix(path, runnerExtPath+"/")
}
