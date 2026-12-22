package netutil

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestLoopbackHost(t *testing.T) {
	for host, want := range map[string]bool{
		"localhost": true, "LOCALHOST": true, "127.0.0.1": true, "127.1.2.3": true, "::1": true,
		"": false, "example.com": false, "10.0.0.1": false, "localhost.example.com": false, "[::1]": false,
	} {
		if got := LoopbackHost(host); got != want {
			t.Errorf("LoopbackHost(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestIsWebURL(t *testing.T) {
	for _, c := range []struct {
		raw              string
		withUser, noUser bool
	}{
		{"https://example.com", true, true},
		{"http://example.com:8080/a?b", true, true},
		{"https://user:pass@example.com", true, false},
		{"https://user@example.com", true, false},
		{"ftp://example.com", false, false},
		{"https://", false, false},
		{"example.com", false, false},
		{"", false, false},
		{"javascript:alert(1)", false, false},
		{"://bad", false, false},
	} {
		if u, ok := IsWebURL(c.raw, true); ok != c.withUser || ok != (u != nil) {
			t.Errorf("IsWebURL(%q, true) = %v, %v; want ok %v", c.raw, u, ok, c.withUser)
		}
		if u, ok := IsWebURL(c.raw, false); ok != c.noUser || ok != (u != nil) {
			t.Errorf("IsWebURL(%q, false) = %v, %v; want ok %v", c.raw, u, ok, c.noUser)
		}
	}
}

func TestFreePort(t *testing.T) {
	port, err := FreePort()
	if err != nil {
		t.Fatal(err)
	}
	if port < portLow || port >= portHigh {
		t.Errorf("FreePort() = %d, want one in [%d, %d)", port, portLow, portHigh)
	}
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatalf("FreePort's port isn't free: %v", err)
	}
	l.Close()
}

func TestBearer(t *testing.T) {
	for _, c := range []struct {
		header, tok string
		ok          bool
	}{
		{"Bearer abc", "abc", true},
		{"Bearer  abc ", "abc", true},
		{"abc", "", false},
		{"Bearer ", "", false},
		{"Bearer   ", "", false},
		{"", "", false},
		{"Basic abc", "", false},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		if c.header != "" {
			r.Header.Set("Authorization", c.header)
		}
		tok, ok := Bearer(r)
		if ok != c.ok || (ok && tok != c.tok) {
			t.Errorf("Bearer(%q) = %q, %v; want %q, %v", c.header, tok, ok, c.tok, c.ok)
		}
	}
}

func TestBlockedHost(t *testing.T) {
	for host, want := range map[string]bool{
		"localhost": true, "LOCALHOST.": true, "app.localhost": true, "127.0.0.1": true, "127.0.0.1.": true,
		"10.0.0.1": true, "169.254.169.254": true, "::1": true, "::ffff:10.0.0.1": true,
		"example.com": false, "localhost.example.com": false, "8.8.8.8": false, "": false,
	} {
		if got := BlockedHost(host); got != want {
			t.Errorf("BlockedHost(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestGuardedClient(t *testing.T) {
	srv := httptest.NewServer(http.RedirectHandler("/elsewhere", http.StatusFound))
	defer srv.Close()

	blocked := errors.New("blocked")
	if res, err := GuardedClient(5*time.Second, blocked).Get(srv.URL); !errors.Is(err, blocked) {
		if err == nil {
			res.Body.Close()
		}
		t.Errorf("Get(loopback) = %v, want the blocked error", err)
	}

	res, err := GuardedClient(5*time.Second, nil).Get(srv.URL)
	if err != nil {
		t.Fatalf("Get(loopback) with private addresses allowed: %v", err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusFound {
		t.Errorf("status = %d, want the redirect itself (%d)", res.StatusCode, http.StatusFound)
	}
}
