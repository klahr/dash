package runtoken

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMap(t *testing.T) {
	var m Map[string]
	a, releaseA := m.Register("a")
	b, releaseB := m.Register("b")
	if a == "" || a == b {
		t.Fatalf("tokens %q, %q: want two distinct tokens", a, b)
	}
	if v, ok := m.Lookup(a); !ok || v != "a" {
		t.Fatalf("Lookup(a) = %q, %v", v, ok)
	}
	releaseA()
	if _, ok := m.Lookup(a); ok {
		t.Fatal("token still known after release")
	}
	if v, ok := m.Lookup(b); !ok || v != "b" {
		t.Fatalf("Lookup(b) = %q, %v", v, ok)
	}
	releaseB()
	if _, ok := m.Lookup(""); ok {
		t.Fatal("empty token found")
	}
}

func TestFromRequest(t *testing.T) {
	var m Map[string]
	tok, release := m.Register("v")
	defer release()
	for _, c := range []struct {
		name, method, auth string
		m                  *Map[string]
		code               int
	}{
		{"ok", http.MethodPost, "Bearer " + tok, &m, http.StatusOK},
		{"get", http.MethodGet, "Bearer " + tok, &m, http.StatusMethodNotAllowed},
		{"no header", http.MethodPost, "", &m, http.StatusUnauthorized},
		{"empty token", http.MethodPost, "Bearer ", &m, http.StatusUnauthorized},
		{"no Bearer", http.MethodPost, tok, &m, http.StatusUnauthorized},
		{"unknown", http.MethodPost, "Bearer nope", &m, http.StatusUnauthorized},
		{"nil map", http.MethodPost, "Bearer " + tok, nil, http.StatusUnauthorized},
	} {
		r := httptest.NewRequest(c.method, "/mcp", nil)
		if c.auth != "" {
			r.Header.Set("Authorization", c.auth)
		}
		w := httptest.NewRecorder()
		v, ok := FromRequest(w, r, c.m)
		if ok != (c.code == http.StatusOK) || w.Code != c.code {
			t.Errorf("%s: ok %v, code %d; want code %d", c.name, ok, w.Code, c.code)
		}
		if ok && v != "v" {
			t.Errorf("%s: value %q", c.name, v)
		}
		if c.code == http.StatusMethodNotAllowed && w.Header().Get("Allow") != "POST" {
			t.Errorf("%s: Allow %q", c.name, w.Header().Get("Allow"))
		}
	}
}
