package httpjson

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestError(t *testing.T) {
	rec := httptest.NewRecorder()
	Error(rec, http.StatusTeapot, "no coffee")
	if rec.Code != http.StatusTeapot {
		t.Fatalf("code = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if got, want := rec.Body.String(), "{\"error\":\"no coffee\"}\n"; got != want {
		t.Fatalf("body = %q, want %q", got, want)
	}
}

func TestReadRequest(t *testing.T) {
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("12345"))
	if b, err := ReadRequest(rec, r, 5); err != nil || string(b) != "12345" || rec.Body.Len() != 0 {
		t.Errorf("at the limit: %q, %v, answered %q", b, err, rec.Body)
	}
	rec = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/", strings.NewReader("123456"))
	if _, err := ReadRequest(rec, r, 5); err == nil || rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("over the limit: %v, %d", err, rec.Code)
	}
}

func TestDecodeRequest(t *testing.T) {
	for _, c := range []struct {
		body string
		ok   bool
	}{
		{`{"a":1}`, true},
		{" {\"a\":1}\n ", true},
		{`{"a":1}{}`, false},   // trailing data
		{`{"a":1} x`, false},   // trailing garbage
		{`{"a":`, false},       // cut short
		{``, false},            // no body
		{`{"a":12345}`, false}, // over the limit
	} {
		var v struct{ A int }
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(c.body))
		err := DecodeRequest(httptest.NewRecorder(), r, 10, &v)
		if (err == nil) != c.ok {
			t.Errorf("DecodeRequest(%q) = %v, want ok %v", c.body, err, c.ok)
		}
		if c.ok && v.A != 1 {
			t.Errorf("DecodeRequest(%q) decoded %+v", c.body, v)
		}
	}
}
