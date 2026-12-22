package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cgi"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/testbin"
)

// A hub on a computer without Claude Code does all its Claude work on a
// runner: a task (whose board tools change the hub's board), its title, the
// general chat and a scan. With the runner gone, new work waits, saying no
// runner is online. Both are dash's real binaries; the runner's `claude` is
// testdata/fakeclaude, and the hub's PATH has no claude at all.
func TestHubWithoutClaudeRunsItsWorkOnARunner(t *testing.T) {
	endToEnd(t)
	h := startRunnerHub(t)
	dash, addr, api, hubLogs, runner, p := h.dash, h.addr, h.api, h.hub, h.runner, h.project
	calls, runnerID, runnerEnv, runnerArgs := h.calls, h.runnerID, h.runnerEnv, h.runnerArgs

	// A task without a title: titled on the runner, run there, and its
	// report_issue lands on the hub's board.
	var td struct{ ID string }
	api.must("POST", "/api/projects/"+p.ID+"/todos", map[string]any{"prompt": "add a done file", "enqueue": true}, http.StatusCreated, &td)
	var task struct{ Title, Status, Runner, Error string }
	waitFor(t, runner, "the task to reach review", func() bool {
		api.must("GET", "/api/todos/"+td.ID, nil, http.StatusOK, &task)
		return task.Status == "review" || task.Status == "failed"
	})
	if task.Status != "review" || task.Runner != runnerID {
		_, log := api.try("GET", "/api/todos/"+td.ID+"/log", nil)
		t.Fatalf("task: %+v\n%s", task, log)
	}
	if task.Title != "Title from the runner" {
		t.Errorf("task's title %q wasn't made on the runner", task.Title)
	}
	if _, diff := api.try("GET", "/api/todos/"+td.ID+"/diff", nil); !strings.Contains(diff, "done-by-runner.txt") {
		t.Errorf("task's diff from the runner: %s", diff)
	}
	if !api.hasIssue(p.ID, "Issue reported by the task on the runner") {
		t.Error("the task's report_issue didn't reach the hub's board")
	}

	// The general chat answers from the runner.
	if got := api.chat(addr); !strings.Contains(got, "Hello from the runner") {
		t.Errorf("chat: %q", got)
	}

	// A scan runs on the runner and files its findings on the hub.
	name := api.scanName(p.ID)
	var sr struct{ ID string }
	api.must("POST", "/api/projects/"+p.ID+"/scans/"+name+"/run", nil, http.StatusAccepted, &sr)
	var scanRun struct{ Status, Error, Activity string }
	waitFor(t, runner, "the scan to finish", func() bool {
		api.scanRun(p.ID, sr.ID, &scanRun)
		return scanRun.Status != "running"
	})
	if scanRun.Status != "succeeded" {
		t.Fatalf("scan run: %+v", scanRun)
	}
	if !api.hasIssue(p.ID, "Scan finding from the runner") {
		t.Error("the scan's finding isn't on the hub's board")
	}
	if _, log := api.try("GET", "/api/scan-runs/"+sr.ID+"/log", nil); !strings.Contains(log, "on runner laptop") {
		t.Errorf("scan log: %s", log)
	}
	log, _ := os.ReadFile(calls)
	for _, kind := range []string{"small", "task", "chat", "scan"} {
		if !strings.Contains(string(log), kind+" ") {
			t.Errorf("the runner's claude never ran a %s: %s", kind, log)
		}
	}

	// The runner stops: new work waits, saying no runner is online.
	runner.stop()
	waitFor(t, hubLogs, "the runner to go offline", func() bool {
		var rs struct{ Runners []struct{ Online bool } }
		api.must("GET", "/api/runners", nil, http.StatusOK, &rs)
		return len(rs.Runners) == 1 && !rs.Runners[0].Online
	})
	var next struct{ ID string }
	api.must("POST", "/api/projects/"+p.ID+"/todos", map[string]any{"title": "next", "prompt": "next", "enqueue": true}, http.StatusCreated, &next)
	var waiting struct{ Status, Waiting string }
	waitFor(t, hubLogs, "the task to wait for a runner", func() bool {
		api.must("GET", "/api/todos/"+next.ID, nil, http.StatusOK, &waiting)
		return strings.Contains(waiting.Waiting, "no runner online")
	})
	if waiting.Status != "queued" {
		t.Errorf("task without a runner: %+v", waiting)
	}
	api.must("POST", "/api/projects/"+p.ID+"/scans/"+name+"/run", nil, http.StatusAccepted, &sr)
	waitFor(t, hubLogs, "the scan to wait for a runner", func() bool {
		api.scanRun(p.ID, sr.ID, &scanRun)
		return scanRun.Status == "running" && strings.Contains(scanRun.Activity, "no runner online")
	})

	// Back online, the waiting work goes to it.
	runner = startDash(t, dash, runnerEnv, runnerArgs...)
	waitFor(t, runner, "the waiting task and scan to run on the runner", func() bool {
		api.must("GET", "/api/todos/"+next.ID, nil, http.StatusOK, &waiting)
		api.scanRun(p.ID, sr.ID, &scanRun)
		return waiting.Status == "review" && scanRun.Status != "running"
	})
	if scanRun.Status != "succeeded" && scanRun.Status != "skipped" {
		t.Errorf("scan after the runner came back: %+v", scanRun)
	}
	if strings.Contains(hubLogs.String(), "start claude") {
		t.Errorf("the hub tried to run claude itself")
	}
}

// ---- helpers ----

// runnerHub is a hub with no claude, a runner registered to it whose claude
// is testdata/fakeclaude, and a project shared with the runner whose origin
// is a bare repository served over HTTPS.
type runnerHub struct {
	dash, base, addr   string
	api                *client
	hub, runner        *proc
	runnerID           string
	runnerEnv          []string
	runnerArgs         []string
	calls              string // what fakeclaude ran, one line per call
	gitEnv             []string
	origin             string // the bare repository's path
	hubData            string // the hub's data folder (its dash.db)
	project            struct{ ID, RemoteURL string }
	username, password string
}

// runnerFlags are added to the runner's command line.
func startRunnerHub(t *testing.T, runnerFlags ...string) *runnerHub {
	t.Helper()
	return startRunnerHubWith(t, nil, runnerFlags...)
}

// startRunnerHubWith is startRunnerHub with hubEnv added to the hub's
// environment (DASH_PREVIEW_DOMAIN, say).
func startRunnerHubWith(t *testing.T, hubEnv []string, runnerFlags ...string) *runnerHub {
	t.Helper()
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("needs git")
	}
	backend := gitHTTPBackend(t, gitBin)
	dir := procsTempDir(t)
	dash, fake := buildDash(t)
	calls := filepath.Join(dir, "claude-calls")

	// The project's origin, served over HTTPS (runners clone only network
	// remotes); both computers skip the test certificate's check.
	repos := filepath.Join(dir, "repos")
	gitEnv := []string{"GIT_SSL_NO_VERIFY=1", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=" + filepath.Join(dir, "gitconfig")}
	seed := filepath.Join(dir, "seed")
	run(t, "", gitEnv, gitBin, "init", "-q", "-b", "main", seed)
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("# app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, seed, gitEnv, gitBin, "add", ".")
	run(t, seed, gitEnv, gitBin, "commit", "-q", "-m", "first")
	bare := filepath.Join(repos, "app.git")
	run(t, "", gitEnv, gitBin, "clone", "-q", "--bare", seed, bare)
	run(t, bare, gitEnv, gitBin, "config", "http.receivepack", "true")
	origin := httptest.NewTLSServer(&cgi.Handler{Path: backend, Env: []string{"GIT_PROJECT_ROOT=" + repos, "GIT_HTTP_EXPORT_ALL=1"}})
	t.Cleanup(origin.Close)
	remote := origin.URL + "/app.git"

	// The hub: default flags, no claude on its PATH.
	h := &runnerHub{dash: dash, calls: calls, gitEnv: gitEnv, origin: bare, hubData: filepath.Join(dir, "hub"), username: "admin", password: "a-long-enough-password"}
	hubPath := pathWithout(t, "claude")
	// A scan waiting for a runner asks again often, not every 5s.
	h.hub, h.addr, h.api = startHub(t, dash, append(append(slices.Clone(gitEnv), "PATH="+hubPath, "DASH_USERNAME="+h.username, "DASH_PASSWORD="+h.password, "DASH_TEST_SCAN_WAIT_EVERY=200ms"), hubEnv...),
		"-data", h.hubData, "-projects", filepath.Join(dir, "hub-projects"), "-env", filepath.Join(dir, "none.env"))
	h.base = "http://" + h.addr
	api := h.api
	api.must("POST", "/api/login", map[string]string{"username": h.username, "password": h.password}, http.StatusOK, nil)

	// A runner, registered with a code, with the fake claude.
	var code struct{ Code string }
	api.must("POST", "/api/runners/codes", map[string]any{}, http.StatusOK, &code)
	h.runnerEnv = append(gitEnv, "FAKECLAUDE_LOG="+calls, "PATH="+filepath.Dir(fake)+string(os.PathListSeparator)+hubPath)
	// Its PATH is this computer's, less the folders with a claude in them,
	// and may still have a Codex or Gemini CLI (in /usr/bin, next to git):
	// the other agents are files that don't exist, so it finds none of them.
	h.runnerArgs = []string{"runner", "-data", filepath.Join(dir, "runner"), "-projects", filepath.Join(dir, "runner-projects"),
		"-name", "laptop", "-env", filepath.Join(dir, "none.env"),
		"-codex", filepath.Join(dir, "no-codex"), "-gemini", filepath.Join(dir, "no-gemini"), "-claude-acp", filepath.Join(dir, "no-claude-acp")}
	h.runnerArgs = append(h.runnerArgs, runnerFlags...)
	h.runner = startDash(t, dash, h.runnerEnv, append(h.runnerArgs, "--server", h.base, "--code", code.Code)...)
	waitFor(t, h.runner, "the runner to come online", func() bool {
		var rs struct {
			Runners []struct {
				ID, Name string
				Online   bool
			}
		}
		api.must("GET", "/api/runners", nil, http.StatusOK, &rs)
		for _, r := range rs.Runners {
			if r.Name == "laptop" && r.Online {
				h.runnerID = r.ID
			}
		}
		return h.runnerID != ""
	})
	lowDiskMinimum(t, api, h.runnerID)
	// A project shared with it: the hub keeps none on its own disk.
	api.must("POST", "/api/projects", map[string]any{"name": "app", "remote_url": remote, "runs_on": []string{"any"}}, http.StatusCreated, &h.project)
	return h
}

// procsTempDir is t.TempDir for a test whose dash processes work in it.
// Stopping a runner doesn't wait for every git process it started: a fetch's
// children (index-pack, git-remote-https) may still write into a checkout's
// .git for a moment, and t.TempDir's single RemoveAll then fails with
// "directory not empty". Its cleanup, registered after t.TempDir's and so
// run before it (but after the processes' own, registered later), removes
// the folder, trying again while something still writes into it.
func procsTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Cleanup(func() {
		var err error
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			if err = os.RemoveAll(dir); err == nil || time.Now().After(deadline) {
				break
			}
		}
		if err != nil {
			t.Logf("removing %s: %v", dir, err) // t.TempDir's cleanup reports it
		}
	})
	return dir
}

// lowDiskMinimum lets runner id start tasks with little disk space free, and
// without a warning in the status popover: test runners work in the temporary
// folder, which may be a small tmpfs or a nearly full disk, with less free
// than the 2 GB a runner needs, or the 10 GB it warns below, by default.
func lowDiskMinimum(t *testing.T, api *client, id string) {
	t.Helper()
	api.must("PATCH", "/api/runners/"+id, map[string]any{"disk": map[string]any{"min_free_gb": 0.01, "warn_gb": 0.01}}, http.StatusOK, nil)
}

func run(t *testing.T, dir string, env []string, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if dir == "" {
		cmd.Dir = os.TempDir() // never the checkout the tests run in
	}
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return string(out)
}

// gitHTTPBackend returns the path of git's git-http-backend, or skips the
// test if git has none.
func gitHTTPBackend(t *testing.T, gitBin string) string {
	t.Helper()
	backend := filepath.Join(strings.TrimSpace(run(t, "", nil, gitBin, "--exec-path")), testbin.Exe("git-http-backend"))
	if _, err := os.Stat(backend); err != nil {
		t.Skip("needs git-http-backend")
	}
	return backend
}

// pathWithout is $PATH without bin. A directory that has bin in it is
// replaced by a temporary one that links to everything else in it, so a
// claude installed next to git (/usr/bin/claude) still leaves git, bash, sh
// and the rest on the PATH. Where links can't be made (Windows without the
// symlink privilege) the directory is dropped, and the test is skipped if
// that loses git or bash.
func pathWithout(t *testing.T, bin string) string {
	t.Helper()
	var keep []string
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		if _, err := os.Stat(filepath.Join(d, testbin.Exe(bin))); err != nil {
			keep = append(keep, d)
			continue
		}
		if shadow, ok := shadowDirWithout(t, d, testbin.Exe(bin)); ok {
			keep = append(keep, shadow)
		}
	}
	p := strings.Join(keep, string(os.PathListSeparator))
	for _, need := range []string{"git", "bash"} {
		if !inPath(p, need) {
			t.Skipf("%s shares a directory with %s", need, bin)
		}
	}
	return p
}

// shadowDirWithout makes a temporary directory with a link to every entry of
// dir except skip (or, where symlinks fail, a hard link). It reports false if
// dir can't be read or nothing in it could be linked.
func shadowDirWithout(t *testing.T, dir, skip string) (string, bool) {
	t.Helper()
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", false
	}
	entries, err := os.ReadDir(real)
	if err != nil {
		return "", false
	}
	shadow := t.TempDir()
	linked := false
	for _, e := range entries {
		if strings.EqualFold(e.Name(), skip) {
			continue
		}
		src, dst := filepath.Join(real, e.Name()), filepath.Join(shadow, e.Name())
		if os.Symlink(src, dst) == nil || (!e.IsDir() && os.Link(src, dst) == nil) {
			linked = true
		}
	}
	return shadow, linked
}

func inPath(path, bin string) bool {
	for _, d := range filepath.SplitList(path) {
		if fi, err := os.Stat(filepath.Join(d, testbin.Exe(bin))); err == nil && !fi.IsDir() {
			return true
		}
	}
	return false
}

// proc is a dash process and its log.
type proc struct {
	cmd  *exec.Cmd
	logs *syncBuffer
	name string
}

func (p *proc) String() string { return p.logs.String() }

func (p *proc) stop() {
	if p.cmd.ProcessState != nil {
		return
	}
	_ = p.cmd.Process.Signal(os.Interrupt)
	done := make(chan struct{})
	go func() { _ = p.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		_ = p.cmd.Process.Kill()
		<-done
	}
}

func startDash(t *testing.T, bin string, env []string, args ...string) *proc {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), env...)
	p := &proc{cmd: cmd, logs: &syncBuffer{}, name: strings.Join(args[:min(2, len(args))], " ")}
	cmd.Stdout, cmd.Stderr = p.logs, p.logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		p.stop()
		if t.Failed() {
			// The log ends with the test's name and why it failed: a
			// process polled for minutes logs thousands of requests, and
			// output cut short to its end would otherwise name neither.
			t.Logf("log of dash %s:\n%s\nend of the log of dash %s in %s%s", p.name, clipLog(p.logs.String()), p.name, t.Name(), failNote(t))
		}
	})
	return p
}

// clipLog is a process's log for a failed test: the start and the end of
// it, with runs of the same request line (a waitFor polling every 100ms)
// counted instead of repeated.
func clipLog(s string) string {
	const head, end = 60, 200
	var lines []string
	last, repeats := "", 0
	flush := func() {
		if repeats > 0 {
			lines = append(lines, fmt.Sprintf("… the line above %d more times", repeats))
		}
		repeats = 0
	}
	for _, l := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
		if key := requestLine(l); key != "" && key == last {
			repeats++
			continue
		} else {
			last = key
		}
		flush()
		lines = append(lines, l)
	}
	flush()
	if len(lines) > head+end {
		cut := len(lines) - head - end
		lines = append(append(lines[:head:head], fmt.Sprintf("… %d lines left out …", cut)), lines[len(lines)-end:]...)
	}
	return strings.Join(lines, "\n")
}

// requestLine is the method, path and status of l if l logs an HTTP request
// ("msg=http method=GET path=… status=200 dur=…", which repeats while a test
// polls), else "".
func requestLine(l string) string {
	i := strings.Index(l, "msg=http method=")
	if i < 0 {
		return ""
	}
	l = l[i:]
	if j := strings.Index(l, " dur="); j >= 0 {
		l = l[:j]
	}
	return l
}

// failNotes has, per test, why waitFor failed it, for the end of each
// process's log.
var failNotes sync.Map // test name → string

func failNote(t *testing.T) string {
	if n, ok := failNotes.Load(t.Name()); ok {
		return ": " + n.(string)
	}
	return ""
}

// startHub starts a hub (`dash -addr <free address> args...`) and waits
// until it answers. freeAddr's port is free when it returns, but nothing
// holds it until the hub binds it: another process (an outgoing
// connection's ephemeral port, another test's server) may take it first,
// and the hub then exits with "address already in use". startHub tries
// again on another port then.
func startHub(t *testing.T, bin string, env []string, args ...string) (*proc, string, *client) {
	t.Helper()
	const attempts = 5
	for attempt := 1; ; attempt++ {
		addr := freeAddr(t)
		p := startDash(t, bin, env, append([]string{"-addr", addr}, args...)...)
		api := newClient(t, "http://"+addr)
		lostPort := func() bool { return attempt < attempts && strings.Contains(p.String(), "address already in use") }
		waitFor(t, p, "the hub to start", func() bool {
			if lostPort() {
				return true
			}
			// Whatever took the port may answer too (or hang): ask only
			// once this hub says it listens.
			if !strings.Contains(p.String(), "dash listening") {
				return false
			}
			code, _ := api.try("GET", "/api/version", nil)
			return code != 0
		})
		// The hub binds before it says "dash listening", so a lost port
		// shows before it.
		if !lostPort() {
			return p, addr, api
		}
		t.Logf("another process took %s before the hub bound it; trying another port", addr)
		p.stop()
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// waitTimeout is how long waitFor waits. These tests run real dash processes
// and, under `go test ./...`, compete for the CPU with every other package's
// tests, so it is far longer than the few seconds each wait usually takes.
// On a loaded machine it stretches (slow), up to maxWaitTimeout: a wait that
// fails must say so before go test's limit for the package (15 minutes in
// scripts/check.sh) ends the whole run.
const (
	waitTimeout    = 3 * time.Minute
	maxWaitTimeout = 8 * time.Minute
)

// waitFor polls ok until it holds. On timeout it fails with the API
// responses of its last poll and the end of p's log (p may be nil), so the
// cause shows next to the failure; the cleanup still logs every process.
func waitFor(t *testing.T, p *proc, what string, ok func() bool) {
	t.Helper()
	start := time.Now()
	polls := pollsOf(t)
	for polls.reset(); !ok(); polls.reset() {
		if time.Since(start) > min(slow(waitTimeout), maxWaitTimeout) {
			note := fmt.Sprintf("timed out after %s waiting for %s", time.Since(start).Round(time.Second), what)
			failNotes.Store(t.Name(), note)
			msg := fmt.Sprintf("%s: %s\nthe last poll's API responses:\n%s", t.Name(), note, polls.get())
			if p != nil {
				msg += fmt.Sprintf("\nend of the log of dash %s:\n%s", p.name, tail(p.logs.String(), 40))
			}
			t.Fatal(msg)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// lastPolls has, per test, the API requests its clients made since
// waitFor's last poll began, with their responses, for its timeout message.
var lastPolls sync.Map // test name → *recorder

func pollsOf(t *testing.T) *recorder {
	r, _ := lastPolls.LoadOrStore(t.Name(), &recorder{})
	return r.(*recorder)
}

type recorder struct {
	mu    sync.Mutex
	lines []string
}

func (r *recorder) reset() { r.mu.Lock(); r.lines = nil; r.mu.Unlock() }

func (r *recorder) add(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.lines) < 20 {
		r.lines = append(r.lines, fmt.Sprintf(format, args...))
	}
}

func (r *recorder) get() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.lines) == 0 {
		return "(none)"
	}
	return strings.Join(r.lines, "\n")
}

// tail is the last n lines of s.
func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

type client struct {
	t    *testing.T
	base string
	c    *http.Client
	jar  *cookiejar.Jar
}

func newClient(t *testing.T, base string) *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: t, base: base, jar: jar, c: &http.Client{Jar: jar, Timeout: 60 * time.Second}}
}

func (c *client) try(method, path string, body any) (int, string) {
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.base+path, r)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.c.Do(req)
	if err != nil {
		pollsOf(c.t).add("%s %s: %v", method, path, err)
		return 0, err.Error()
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	got := string(out)
	if len(got) > 2000 {
		got = got[:2000] + "…"
	}
	pollsOf(c.t).add("%s %s: %d %s", method, path, res.StatusCode, got)
	return res.StatusCode, string(out)
}

func (c *client) must(method, path string, body any, want int, out any) {
	c.t.Helper()
	code, b := c.try(method, path, body)
	if code != want {
		c.t.Fatalf("%s %s: %d %s", method, path, code, b)
	}
	if out != nil {
		if err := json.Unmarshal([]byte(b), out); err != nil {
			c.t.Fatalf("%s %s: %v: %s", method, path, err, b)
		}
	}
}

// scanRun reads scan run id of project pid into out, from the project's
// list of runs (the UI's way to see one).
func (c *client) scanRun(pid, id string, out any) {
	c.t.Helper()
	var runs []json.RawMessage
	c.must("GET", "/api/projects/"+pid+"/scan-runs", nil, http.StatusOK, &runs)
	for _, raw := range runs {
		var r struct{ ID string }
		if json.Unmarshal(raw, &r) == nil && r.ID == id {
			if err := json.Unmarshal(raw, out); err != nil {
				c.t.Fatal(err)
			}
			return
		}
	}
	c.t.Fatalf("scan run %s isn't in project %s's runs", id, pid)
}

// hasIssue reports whether a task on the project's board has an issue
// titled title (a reported issue is a draft task there).
func (c *client) hasIssue(pid, title string) bool {
	c.t.Helper()
	_, b := c.try("GET", "/api/projects/"+pid+"/todos", nil)
	var ts []model.Todo
	_ = json.Unmarshal([]byte(b), &ts)
	for _, t := range ts {
		if t.Finding != nil && slices.ContainsFunc(t.Finding.Issues, func(is model.Issue) bool { return is.Title == title }) {
			return true
		}
	}
	return false
}

// scanName is a scan that runs in any repository: not one limited to some
// files (requires_files), which the test project may not have.
func (c *client) scanName(pid string) string {
	c.t.Helper()
	var res struct {
		Scans []struct {
			Name          string
			Kind          string
			Scope         string
			RequiresFiles []string `json:"requires_files"`
		}
	}
	c.must("GET", "/api/projects/"+pid+"/scans", nil, http.StatusOK, &res)
	// A since_main scan is skipped in a checkout of the default branch, and
	// one that requires files in repositories without them. A digest scan
	// answers with a digest, which the fake claude doesn't write.
	for _, s := range res.Scans {
		if s.Scope != model.ScopeSinceMain && len(s.RequiresFiles) == 0 && s.Kind != model.ScanKindDigest {
			return s.Name
		}
	}
	c.t.Fatal("no scan that runs in any checkout of the default branch")
	return ""
}

// chat sends one message to the general chat and returns its answer.
func (c *client) chat(addr string) string {
	c.t.Helper()
	u, _ := url.Parse(c.base)
	ws, _, err := websocket.DefaultDialer.Dial("ws://"+addr+"/ws/chat", http.Header{"Cookie": {cookieHeader(c.jar.Cookies(u))}})
	if err != nil {
		c.t.Fatal(err)
	}
	defer ws.Close()
	_ = ws.WriteJSON(map[string]any{"type": "send", "messages": []map[string]string{{"role": "user", "content": "hi"}}})
	_ = ws.SetReadDeadline(time.Now().Add(30 * time.Second))
	var text strings.Builder
	for {
		var d struct{ Kind, Text string }
		if err := ws.ReadJSON(&d); err != nil {
			c.t.Fatalf("chat: %v (so far %q)", err, text.String())
		}
		switch d.Kind {
		case "text":
			text.WriteString(d.Text)
		case "error":
			c.t.Fatalf("chat: %s", d.Text)
		case "done":
			return text.String()
		}
	}
}
