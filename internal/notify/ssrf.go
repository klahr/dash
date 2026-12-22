package notify

import (
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/klahr/dash/internal/netutil"
)

// ErrPrivateAddress is returned for webhook URLs that point into the
// network Dash runs in (loopback, private, link-local and similar
// addresses) when those aren't allowed: on a hosted Dash a webhook must not
// become a way to reach its internal services.
var ErrPrivateAddress = errors.New("webhook URLs may not point to private, loopback or link-local addresses on this Dash")

// CheckURL is the early check of a webhook URL when it's saved: literal
// private addresses and localhost names are refused unless allowPrivate.
// Names that resolve to such addresses are caught when connecting (the
// answer may change between now and then).
func CheckURL(raw string, allowPrivate bool) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if !allowPrivate && netutil.BlockedHost(u.Hostname()) {
		return ErrPrivateAddress
	}
	return nil
}

// newClient is the HTTP client deliveries use: netutil.GuardedClient, which
// refuses blocked addresses unless allowPrivate.
func newClient(timeout time.Duration, allowPrivate bool) *http.Client {
	blocked := ErrPrivateAddress
	if allowPrivate {
		blocked = nil
	}
	return netutil.GuardedClient(timeout, blocked)
}
