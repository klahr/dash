package api

import (
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/klahr/dash/internal/auth"
	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/passhash"
	"github.com/klahr/dash/internal/store"
	"github.com/klahr/dash/internal/testgit"
)

// TestMain makes password hashing cheap (nearly every test signs someone
// in, and the real Argon2id parameters were most of this package's run
// time) and lets runners link to local paths, the tests' remotes. Tests run
// in parallel (see boardServer), so neither changes per test.
func TestMain(m *testing.M) {
	passhash.UseCheapParamsInTests()
	store.UseMigratedTemplateInTests()
	gitops.UseRepoTemplateInTests()
	gitops.AllowLocalRemotes = true
	gitops.WriteGap = 0 // the fake gh's writes needn't be spaced out
	os.Exit(testgit.Run(m))
}

// waitTimeout bounds a test's wait for background work (a merge job, a
// fake gh call, a runner's report). Alone that work takes well under a
// second, but under a full `go test ./...` on a busy machine (macOS
// especially) it has taken over 10 seconds, so the bound is generous: a
// passing test never waits for it.
const waitTimeout = 60 * time.Second

// raw is the whole store behind s, for tests that set up or inspect records
// across orgs.
func raw(s *Server) *store.Store { return s.Store.(*store.Store) }

// ownerSession is the first account (boardServer's "u") in the default org.
func ownerSession(t *testing.T, s *Server) store.Session {
	t.Helper()
	acc := raw(s).Accounts()
	u, err := acc.EnvUser()
	if err != nil {
		t.Fatal(err)
	}
	org, err := acc.DefaultOrg()
	if err != nil {
		t.Fatal(err)
	}
	m, err := acc.Membership(u.ID, org.ID)
	if err != nil {
		t.Fatal(err)
	}
	return store.Session{User: u, Org: &m}
}

// ownerCaller is ownerSession as a Caller.
func ownerCaller(t *testing.T, s *Server) Caller {
	sess := ownerSession(t, s)
	return Caller{User: sess.User.ID, Org: sess.Org.ID, OrgFolder: sess.Org.ProjectFolder(), PlatformAdmin: sess.User.PlatformAdmin}
}

// chatCaller is the owner, for chat-run tokens.
func chatCaller(t *testing.T, s *Server) mcptools.Caller {
	c := ownerCaller(t, s)
	return mcptools.Caller{Org: c.Org, User: c.User}
}

// asOwner makes r a request of the owner.
func asOwner(t *testing.T, s *Server, r *http.Request) *http.Request {
	return r.WithContext(auth.WithSession(r.Context(), ownerSession(t, s)))
}

// noFailDelay is a with wrong passwords and codes answered at once.
func noFailDelay(a *auth.Auth) *auth.Auth {
	a.NoFailDelayInTests()
	return a
}
