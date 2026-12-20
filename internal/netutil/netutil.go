// Package netutil holds small network helpers shared by the server and
// its packages.
package netutil

import (
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

// LoopbackHost reports whether host (a name or IP, without a port) is this
// machine: localhost in any case, or a loopback address.
func LoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// IsWebURL parses raw and reports whether it is an http or https URL with a
// host. With allowUserinfo false, a URL with a user name or password
// (https://user:pass@host) is rejected too.
func IsWebURL(raw string, allowUserinfo bool) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, false
	}
	if !allowUserinfo && u.User != nil {
		return nil, false
	}
	return u, true
}

var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // carrier-grade NAT (and tailnets)
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("64:ff9b::/96"), // NAT64 can embed any IPv4 address
}

// BlockedIP reports whether ip is in the network Dash runs in rather than
// on the internet (loopback, private, link-local and similar addresses):
// what a hosted Dash must not call on a user's say-so (SSRF).
func BlockedIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// Bearer is the token r sends as "Authorization: Bearer <token>", trimmed of
// spaces. It is ok only when the header has the Bearer prefix and the token
// isn't empty.
func Bearer(r *http.Request) (string, bool) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	tok = strings.TrimSpace(tok)
	return tok, ok && tok != ""
}
