package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/klahr/dash/internal/agent"
	"github.com/klahr/dash/internal/dispatch"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/scan"
)

// doneExec is a scan's Claude that finds nothing at once.
type doneExec struct{}

func (doneExec) Run(context.Context, agent.ExecRequest, func(model.RunEvent)) (agent.ExecResult, error) {
	return agent.ExecResult{Result: "nothing found", Stop: "success"}, nil
}

// A hub's scan on a runner scans origin's default branch as just fetched,
// not the clone's own. When origin can't be reached it says so and scans
// origin's branch as last fetched, naming that one.
func TestHubScanFetchesMainAndFallsBackToTheLastFetch(t *testing.T) {
	parallel(t)

	s, h, remote := runnerSide(t, 7)
	b, _ := json.Marshal(dispatch.Link{Name: "Shared App", RemoteURL: remote, DefaultBranch: "main", OrgID: 7})
	w := send(h, "PUT", "/api/hub/projects/hub-p1", string(b))
	var linked dispatch.Linked
	if w.Code/100 != 2 || json.Unmarshal(w.Body.Bytes(), &linked) != nil {
		t.Fatalf("link: %d %s", w.Code, w.Body)
	}
	p, err := raw(s).GetProject(linked.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	s.Scans = &scan.Runner{Store: raw(s), Git: s.Git, Exec: doneExec{}, Root: t.TempDir()}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	// scanOnce runs one scan through the runner's socket and returns its
	// log and the commit it scanned.
	scanOnce := func() (log, commit string) {
		t.Helper()
		ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+dispatch.ScanPath, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer ws.Close()
		req := scan.Request{Project: "hub-p1", Job: scan.Job{
			Template: scan.Template{Name: "bugs", Scope: model.ScopeRepo},
			Tools:    []string{"Read"},
			For:      runnerOwnerID,
		}}
		if err := ws.WriteJSON(req); err != nil {
			t.Fatal(err)
		}
		var lines []string
		_ = ws.SetReadDeadline(time.Now().Add(30 * time.Second))
		for {
			var m scan.Message
			if err := ws.ReadJSON(&m); err != nil {
				t.Fatalf("scan socket: %v\n%s", err, strings.Join(lines, "\n"))
			}
			if m.Log != "" {
				lines = append(lines, m.Log)
			}
			if m.Error != "" {
				t.Fatalf("scan failed: %s\n%s", m.Error, strings.Join(lines, "\n"))
			}
			if m.Done != nil {
				return strings.Join(lines, "\n"), m.Done.Commit
			}
		}
	}

	// origin moved on since the link: the scan fetches it first.
	fetched := commitTool(t, remote, "v2")
	log, commit := scanOnce()
	if commit != fetched {
		t.Errorf("scanned %s, want origin's new %s", commit, fetched)
	}
	if strings.Contains(log, "couldn't fetch") {
		t.Errorf("a fetch that worked warned:\n%s", log)
	}

	// The clone's own main moves away from origin's, and origin goes away.
	gitIn(t, p.Path, "commit", "-q", "--allow-empty", "-m", "local only")
	own := gitIn(t, p.Path, "rev-parse", "refs/heads/main")
	if err := os.Rename(remote, remote+"-gone"); err != nil {
		t.Fatal(err)
	}
	log, commit = scanOnce()
	if !strings.Contains(log, "⚠ couldn't fetch main from origin, using origin/main as last fetched") {
		t.Errorf("no warning naming origin/main after a failed fetch:\n%s", log)
	}
	if commit != fetched || commit == own {
		t.Errorf("after a failed fetch scanned %s, want origin/main as last fetched %s (the clone's own main is %s)", commit, fetched, own)
	}
}
