package dashclient

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/klahr/dash/internal/httpjson"
)

// TestDoRawErrors: doRaw maps the server's answers to the errors callers
// rely on: ErrUnauthorized for an expired session (but not for a failed
// login), the status for an answer with no message, and the method, path
// and message (as a *httpjson.ReplyError) for one with a message.
func TestDoRawErrors(t *testing.T) {
	var contentType string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/usage":
			http.Error(w, "", http.StatusUnauthorized)
		case "/api/login":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"wrong password"}`))
		case "/api/projects":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"name taken"}`))
		case "/ok":
			contentType = r.Header.Get("Content-Type")
			_, _ = w.Write([]byte(`{"name":"pc"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c, err := NewClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	if err := c.doRaw("GET", "/api/usage", nil, nil); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("401: %v, want ErrUnauthorized", err)
	}

	err = c.doRaw("POST", "/api/login", map[string]string{"username": "u", "password": "p"}, nil)
	if err == nil || errors.Is(err, ErrUnauthorized) || !strings.Contains(err.Error(), "wrong password") {
		t.Errorf("failed login: %v, want the server's message", err)
	}

	if err := c.doRaw("GET", "/x", nil, nil); err == nil || err.Error() != "GET /x: 404 Not Found" {
		t.Errorf("bare 404: %v", err)
	}

	err = c.doRaw("POST", "/api/projects", map[string]string{"name": "a"}, nil)
	var re *httpjson.ReplyError
	if !errors.As(err, &re) || re.Status != http.StatusConflict {
		t.Errorf("409: %v, want a *httpjson.ReplyError with status 409", err)
	} else if !strings.Contains(err.Error(), "name taken") || !strings.HasPrefix(err.Error(), "POST /api/projects: ") {
		t.Errorf("409: %q", err)
	}

	var m Machine
	if err := c.doRaw("POST", "/ok", map[string]string{"a": "b"}, &m); err != nil {
		t.Fatal(err)
	}
	if m.Name != "pc" {
		t.Errorf("out: %+v", m)
	}
	if contentType != "application/json" {
		t.Errorf("Content-Type %q", contentType)
	}

	srv.Close()
	if err := c.doRaw("GET", "/ok", nil, nil); err == nil {
		t.Error("closed server: no error")
	}
}
