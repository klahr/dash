// Package netutil holds small network helpers shared by the server and
// its packages.
package netutil

import (
	"net"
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
