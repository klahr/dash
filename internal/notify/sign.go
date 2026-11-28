package notify

import (
	"errors"
	"fmt"
	"time"

	"github.com/klahr/dash/internal/hooksig"
)

// SignatureHeaderName carries the signature of a generic JSON delivery, in
// the scheme Stripe uses (see internal/hooksig):
//
//	Dash-Signature: t=<unix seconds>,v1=<hex HMAC-SHA256 of "<t>.<body>">
//
// A receiver recomputes the HMAC with the webhook's secret, compares it in
// constant time and refuses timestamps far from now (replays).
const SignatureHeaderName = "Dash-Signature"

// ErrSignature is returned by Verify for a missing, malformed, wrong or
// stale signature.
var ErrSignature = errors.New("bad " + SignatureHeaderName)

// Sign is the Dash-Signature header value for body sent at t.
func Sign(body []byte, secret string, t time.Time) string {
	return hooksig.Sign(body, secret, t)
}

// Verify checks a Dash-Signature header against body: what a receiver
// does (and the tests).
func Verify(body []byte, header, secret string, now time.Time, tolerance time.Duration) error {
	if err := hooksig.Verify(body, header, secret, now, tolerance); err != nil {
		return fmt.Errorf("%w: %v", ErrSignature, err)
	}
	return nil
}
