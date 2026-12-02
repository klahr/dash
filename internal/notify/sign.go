package notify

import (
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

// Sign is the Dash-Signature header value for body sent at t.
func Sign(body []byte, secret string, t time.Time) string {
	return hooksig.Sign(body, secret, t)
}
