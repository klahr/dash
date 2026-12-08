package httpjson

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReadBody(t *testing.T) {
	if b, err := ReadBody(strings.NewReader("12345"), 5); err != nil || string(b) != "12345" {
		t.Errorf("at the limit: %q, %v", b, err)
	}
	if _, err := ReadBody(strings.NewReader("123456"), 5); err == nil {
		t.Error("over the limit read")
	}
}

func TestDecode(t *testing.T) {
	var re *ReplyError
	if err := Decode(409, []byte(`{"error":"name taken"}`), nil); !errors.As(err, &re) || re.Status != 409 || err.Error() != "name taken" {
		t.Errorf("409: %v", err)
	}
	if err := Decode(404, []byte("not found"), nil); !errors.As(err, &re) || re.Message != "" || err.Error() != "404 Not Found" {
		t.Errorf("404: %v", err)
	}
	if err := Decode(302, nil, nil); err == nil {
		t.Error("3xx decoded")
	}
	var s string
	if err := Decode(200, []byte("hi"), &s); err != nil || s != "hi" {
		t.Errorf("string: %q, %v", s, err)
	}
	var b []byte
	if err := Decode(200, []byte("hi"), &b); err != nil || string(b) != "hi" {
		t.Errorf("bytes: %q, %v", b, err)
	}
	out := struct{ A string }{"kept"}
	if err := Decode(204, nil, &out); err != nil || out.A != "kept" {
		t.Errorf("empty: %+v, %v", out, err)
	}
	if err := Decode(200, []byte(`{"a":"b"}`), &out); err != nil || out.A != "b" {
		t.Errorf("json: %+v, %v", out, err)
	}
	if err := Decode(200, []byte(`{`), &out); err == nil || errors.As(err, &re) {
		t.Errorf("bad json: %v", err)
	}
}

func TestNewRequestAndDo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/echo":
			w.Header().Set("X-Type", r.Header.Get("Content-Type"))
			_, _ = w.Write(b)
		case "/big":
			_, _ = w.Write([]byte(strings.Repeat("x", 100)))
		default:
			Error(w, http.StatusConflict, "name taken")
		}
	}))
	defer srv.Close()
	c := srv.Client()

	req, err := NewRequest(context.Background(), "POST", srv.URL+"/echo", map[string]string{"a": "b"})
	if err != nil {
		t.Fatal(err)
	}
	var out struct{ A string }
	res, err := Do(c, req, 1<<10, &out)
	if err != nil || out.A != "b" || res.Header.Get("X-Type") != "application/json" {
		t.Errorf("json: %+v, %v, %q", out, err, res.Header.Get("X-Type"))
	}

	req, _ = NewRequest(context.Background(), "POST", srv.URL+"/echo", strings.NewReader("raw"))
	var s string
	if res, err := Do(c, req, 1<<10, &s); err != nil || s != "raw" || res.Header.Get("X-Type") != "" {
		t.Errorf("reader: %q, %v", s, err)
	}

	req, _ = NewRequest(context.Background(), "GET", srv.URL+"/big", nil)
	if res, err := Do(c, req, 10, nil); res == nil || err == nil {
		t.Errorf("over the limit: %v, %v", res, err)
	}

	req, _ = NewRequest(context.Background(), "GET", srv.URL+"/other", nil)
	var re *ReplyError
	if res, err := Do(c, req, 1<<10, nil); res == nil || !errors.As(err, &re) || re.Status != http.StatusConflict || re.Message != "name taken" {
		t.Errorf("409: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req, _ = NewRequest(ctx, "GET", srv.URL+"/echo", nil)
	if res, err := Do(c, req, 1<<10, nil); res != nil || err == nil {
		t.Errorf("cancelled: %v, %v", res, err)
	}
}
