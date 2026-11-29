package httpjson

import (
	"errors"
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
