// Package hooksig signs and verifies webhook bodies in the scheme Stripe
// uses:
//
//	t=<unix seconds>,v1=<hex HMAC-SHA256 of "<t>.<body>">[,v1=…]
//
// A receiver recomputes the HMAC with the shared secret, compares it in
// constant time and refuses timestamps far from now (replays). Callers pick
// the header name and wrap the error.
package hooksig

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ErrInvalid is returned by Verify for a missing, malformed, wrong or stale
// signature.
var ErrInvalid = errors.New("invalid signature")

func mac(body []byte, secret string, ts int64) []byte {
	m := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(m, "%d.", ts)
	m.Write(body)
	return m.Sum(nil)
}

// Sign is the header value for body sent at t.
func Sign(body []byte, secret string, t time.Time) string {
	return fmt.Sprintf("t=%d,v1=%s", t.Unix(), hex.EncodeToString(mac(body, secret, t.Unix())))
}

// Verify checks header against body: one v1 must be the HMAC of "t.body"
// with secret, and t within tol of now.
func Verify(body []byte, header, secret string, now time.Time, tol time.Duration) error {
	var ts int64
	var sigs []string
	for _, part := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			ts, _ = strconv.ParseInt(v, 10, 64)
		case "v1":
			sigs = append(sigs, v)
		}
	}
	if ts == 0 || len(sigs) == 0 {
		return ErrInvalid
	}
	if d := now.Sub(time.Unix(ts, 0)); d > tol || d < -tol {
		return fmt.Errorf("%w: timestamp too far from now", ErrInvalid)
	}
	want := mac(body, secret, ts)
	for _, s := range sigs {
		if got, err := hex.DecodeString(s); err == nil && hmac.Equal(got, want) {
			return nil
		}
	}
	return ErrInvalid
}
