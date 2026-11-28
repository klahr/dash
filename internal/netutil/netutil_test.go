package netutil

import "testing"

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
