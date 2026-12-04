package store

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// MCP connections keep their secrets sealed, need a key to be saved at all,
// lose their tokens in an incident response, and go with their user.
func TestMCPConnections(t *testing.T) {
	f := newLockdownFixture(t)
	s := f.s
	c, err := s.SaveMCPConnection(MCPConnection{UserID: f.ann, Name: "Tracker", URL: "https://mcp.example.com/mcp", Status: MCPConnected,
		Meta: MCPMeta{ClientID: "cid", Org: 1}, ClientSecret: "cs", AccessToken: "at", RefreshToken: "rt", Expires: f.now.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	var access, refresh, secret string
	if err := s.db.QueryRow("SELECT access_token, refresh_token, client_secret FROM mcp_connections WHERE id = ?", c.ID).Scan(&access, &refresh, &secret); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{access, refresh, secret} {
		if !IsSealed(v) {
			t.Fatalf("stored in the clear: %q", v)
		}
	}
	got, err := s.MCPConnection(c.ID)
	if err != nil || got.AccessToken != "at" || got.RefreshToken != "rt" || got.ClientSecret != "cs" || got.Meta.ClientID != "cid" || got.Meta.Org != 1 {
		t.Fatalf("MCPConnection = %+v, %v", got, err)
	}
	if due, _ := s.MCPExpiring(f.now.Add(5 * time.Minute)); len(due) != 1 {
		t.Errorf("MCPExpiring = %v", due)
	}
	if list, _ := s.MCPConnections(f.admin); len(list) != 0 {
		t.Errorf("another user's list has it: %v", list)
	}

	// Rotate secrets: every sign-in goes.
	res, err := f.acc.Lockdown(Lockdown{LockdownSteps: LockdownSteps{Secrets: true}, Now: f.now})
	if err != nil {
		t.Fatal(err)
	}
	got, _ = s.MCPConnection(c.ID)
	if res.MCPConnections != 1 || got.Status != MCPSignIn || got.AccessToken != "" || got.RefreshToken != "" || !strings.Contains(got.Error, "incident") {
		t.Fatalf("after rotating secrets: %d, %+v", res.MCPConnections, got)
	}

	// Without a key nothing is saved.
	s.SetSealer(nil)
	if _, err := s.SaveMCPConnection(MCPConnection{UserID: f.ann, Name: "x", URL: "https://x.example.com", Status: MCPPending}); !errors.Is(err, ErrNoSealer) {
		t.Fatalf("saved without a key: %v", err)
	}
	s.SetSealer(newTestSealer(t))

	if _, err := f.acc.DeleteUser(f.ann); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MCPConnection(c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a deleted user's connection: %v", err)
	}
}
