package preview

import (
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/klahr/dash/internal/model"
)

// The idle rule: a try session stops after idle without traffic, unless its
// worktree has live edits, which keep it until keep.
func TestIdleRule(t *testing.T) {
	t.Parallel()
	now := time.Now()
	idle, keep := 30*time.Minute, 24*time.Hour
	for _, c := range []struct {
		quiet      time.Duration
		edited     bool
		stop, kept bool
	}{
		{10 * time.Minute, false, false, false},
		{10 * time.Minute, true, false, false},
		{31 * time.Minute, false, true, false},
		{31 * time.Minute, true, false, true},
		{23 * time.Hour, true, false, true},
		{25 * time.Hour, true, true, false},
	} {
		stop, kept := IdleRule(now.Add(-c.quiet), now, idle, keep, c.edited)
		if stop != c.stop || kept != c.kept {
			t.Errorf("quiet %v edited %v: stop %v kept %v, want %v %v", c.quiet, c.edited, stop, kept, c.stop, c.kept)
		}
	}
}

// A commit preview with live edits isn't reaped when idle: it is kept, and
// says until when; it goes once that limit passes too, or once the edits are
// committed or discarded.
func TestSweepKeepsEditedCommitPreview(t *testing.T) {
	t.Parallel()
	m, _, _ := setup(t, "")
	var edited, cleaned atomic.Bool
	edited.Store(true)
	m.Edited = func(key string) bool { return key == "hp1" && edited.Load() }
	m.IdleAfter, m.KeepEdited = time.Minute, time.Hour
	if _, err := m.StartTry(TryStart{Key: "hp1", Project: model.Project{ID: "p1"}, Dir: t.TempDir(), Web: true,
		Command: "sleep 30", Cleanup: func() { cleaned.Store(true) }}); err != nil {
		t.Fatal(err)
	}
	m.Sweep(time.Now().Add(10 * time.Minute))
	s, ok := m.Try("hp1")
	if !ok || cleaned.Load() {
		t.Fatal("an idle commit preview with live edits was reaped")
	}
	if s.KeptUntil == nil || s.KeptUntil.Sub(s.LastSeen) != time.Hour {
		t.Fatalf("kept until %v (last seen %v)", s.KeptUntil, s.LastSeen)
	}
	if dir, ok := m.TryDir("hp1"); !ok || dir == "" {
		t.Error("no worktree dir")
	}
	m.Sweep(time.Now().Add(2 * time.Hour))
	if _, ok := m.Try("hp1"); ok || !cleaned.Load() {
		t.Fatal("kept past the longer limit")
	}

	// Without edits (committed, discarded): the usual idle limit.
	edited.Store(false)
	cleaned.Store(false)
	if _, err := m.StartTry(TryStart{Key: "hp1", Project: model.Project{ID: "p1"}, Dir: t.TempDir(), Web: true,
		Command: "sleep 30", Cleanup: func() { cleaned.Store(true) }}); err != nil {
		t.Fatal(err)
	}
	m.Sweep(time.Now().Add(10 * time.Minute))
	if _, ok := m.Try("hp1"); ok || !cleaned.Load() {
		t.Fatal("an idle commit preview without edits kept running")
	}
}

// RestartTry starts only the server again: the worktree stays (no cleanup),
// the session starts afresh on a new process.
func TestRestartTry(t *testing.T) {
	t.Parallel()
	m, _, _ := setup(t, "")
	var cleaned atomic.Int32
	dir := t.TempDir()
	s, err := m.StartTry(TryStart{Key: "hp1", Project: model.Project{ID: "p1"}, Dir: dir, Web: true,
		Command: "echo setup; sleep 30", Cleanup: func() { cleaned.Add(1) }})
	if err != nil {
		t.Fatal(err)
	}
	r, err := m.RestartTry("hp1", "sleep 31")
	if err != nil {
		t.Fatal(err)
	}
	if r.ProcessID == s.ProcessID || r.State != model.PreviewStarting || cleaned.Load() != 0 {
		t.Fatalf("restart: %+v (was %s), cleaned %d", r, s.ProcessID, cleaned.Load())
	}
	if p, err := m.Procs.Get(s.ProcessID); err == nil && p.Running {
		t.Error("the old server still runs")
	}
	if d, _ := m.TryDir("hp1"); d != dir {
		t.Errorf("dir %q, want %q", d, dir)
	}
	if err := m.StopTry("hp1", "stopped"); err != nil || cleaned.Load() != 1 {
		t.Fatalf("stop after restart: %v, cleaned %d", err, cleaned.Load())
	}
	if _, err := m.RestartTry("hp1", "x"); err != ErrNoTry {
		t.Errorf("restart with no session: %v", err)
	}
}

// A commit preview's hot reload: the dev server's HMR WebSocket goes
// through the hub's proxy and the runner's tunnel, both ways, so a live
// edit shows without a reload.
func TestCommitPreviewHotReload(t *testing.T) {
	t.Parallel()
	dev := newDevServer(t)
	hubSrv, hub, runner := remoteSetup(t)
	e := &entry{done: make(chan struct{}), addr: strings.TrimPrefix(dev.URL, "http://"),
		info: model.Preview{ProjectID: "p1", Kind: model.PreviewWeb, State: model.PreviewLive, Port: dev.port, StartedAt: time.Now()},
		try:  &model.TrySession{ProjectID: "a1b2c3"}}
	runner.mu.Lock()
	runner.entries[tryKey("a1b2c3")] = e
	runner.mu.Unlock()
	_, hubPort, _ := net.SplitHostPort(strings.TrimPrefix(hubSrv.URL, "http://"))
	host := "a1b2c3--work.preview.dash.test:" + hubPort
	cookie := (&http.Cookie{Name: cookieName, Value: hub.sign("c", "a1b2c3--work", time.Now().Add(time.Hour))}).String()
	d := websocket.Dialer{NetDial: func(_, _ string) (net.Conn, error) {
		return net.Dial("tcp", strings.TrimPrefix(hubSrv.URL, "http://"))
	}}
	var ws *websocket.Conn
	var err error
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		ws, _, err = d.Dial("ws://"+host+"/hmr", http.Header{"Origin": {"http://" + host}, "Cookie": {cookie}})
		if err == nil || time.Now().After(deadline) {
			break // once the preview connection is up
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	read := func(want string) {
		t.Helper()
		_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, b, err := ws.ReadMessage()
		if err != nil || string(b) != want {
			t.Fatalf("hmr: got %q %v, want %q", b, err, want)
		}
	}
	read(`{"type":"connected"}`)
	e.seen.Store(0)
	dev.update <- `{"type":"update","path":"/src/App.css"}` // a live edit changed a file
	read(`{"type":"update","path":"/src/App.css"}`)
	if err := ws.WriteMessage(websocket.TextMessage, []byte("ping")); err != nil {
		t.Fatal(err)
	}
	read("pong")
	if e.seen.Load() == 0 {
		t.Fatal("hot reload traffic didn't keep the commit preview alive")
	}
}
