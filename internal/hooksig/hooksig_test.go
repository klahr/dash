package hooksig

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSignVerify(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	body := []byte(`{"a":1}`)
	h := Sign(body, "s", t0)

	m := hmac.New(sha256.New, []byte("s"))
	m.Write([]byte("1700000000." + string(body)))
	if want := "t=1700000000,v1=" + hex.EncodeToString(m.Sum(nil)); h != want {
		t.Fatalf("Sign = %q, want %q", h, want)
	}
	if err := Verify(body, h, "s", t0.Add(time.Minute), 5*time.Minute); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	// A second v1 (secret rotation) is accepted when any one matches.
	if err := Verify(body, "v1=00,"+h, "s", t0, time.Minute); err != nil {
		t.Fatalf("Verify with two v1: %v", err)
	}
	bad := map[string]error{
		"wrong secret": Verify(body, h, "other", t0, time.Minute),
		"other body":   Verify(append(body, ' '), h, "s", t0, time.Minute),
		"too old":      Verify(body, h, "s", t0.Add(time.Hour), time.Minute),
		"too new":      Verify(body, h, "s", t0.Add(-time.Hour), time.Minute),
		"empty":        Verify(body, "", "s", t0, time.Minute),
		"no v1":        Verify(body, strings.Split(h, ",")[0], "s", t0, time.Minute),
		"bad hex":      Verify(body, "t=1700000000,v1=zz", "s", t0, time.Minute),
	}
	for name, err := range bad {
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: Verify = %v, want ErrInvalid", name, err)
		}
	}
}
