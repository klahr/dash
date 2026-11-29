// Package runtoken issues the per-run bearer tokens that authenticate a
// Claude run's calls to Dash's MCP endpoints.
package runtoken

import (
	"crypto/rand"
	"net/http"
	"strings"
	"sync"
)

// Map maps random bearer tokens to a value of type V. The zero value is
// ready to use; it is safe for concurrent use.
type Map[V any] struct {
	mu sync.Mutex
	m  map[string]V
}

// New returns a random token.
func New() string { return rand.Text() }

// Register issues a new token for v. Call release when the run ends; the
// token is unknown after that.
func (t *Map[V]) Register(v V) (token string, release func()) {
	token = New()
	t.mu.Lock()
	if t.m == nil {
		t.m = map[string]V{}
	}
	t.m[token] = v
	t.mu.Unlock()
	return token, func() {
		t.mu.Lock()
		delete(t.m, token)
		t.mu.Unlock()
	}
}

// FromRequest authenticates a call to an MCP endpoint: it takes only POST
// and a bearer token registered in m (which may be nil: then no token is).
// It returns the token's value, or answers 405 or 401 and returns false.
func FromRequest[V any](w http.ResponseWriter, r *http.Request, m *Map[V]) (v V, ok bool) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "this MCP server only accepts POST", http.StatusMethodNotAllowed)
		return v, false
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if ok && token != "" && m != nil {
		v, ok = m.Lookup(token)
	} else {
		ok = false
	}
	if !ok {
		Unauthorized(w)
	}
	return v, ok
}

// Unauthorized answers 401 for a token that is unknown or no longer valid.
func Unauthorized(w http.ResponseWriter) {
	http.Error(w, "unknown or expired token", http.StatusUnauthorized)
}

// Lookup returns the value registered for token, if it is still registered.
func (t *Map[V]) Lookup(token string) (v V, ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	v, ok = t.m[token]
	return v, ok
}
