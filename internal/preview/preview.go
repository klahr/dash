// Package preview runs live previews of todos: the project's run_command in
// the todo's worktree, one per todo, served through a reverse proxy at a
// subdomain of its own (https://<todo>.<domain>/) so it opens from any device
// that reaches Dash, and so apps that assume they're served from / work.
//
// A preview stops when its todo leaves review (approved, sent back, merged,
// deleted), when it is stopped by hand, or after IdleAfter without traffic.
package preview

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/runner"
)

type Publisher interface{ Publish(model.Event) }

// Todos looks todos up, to stop previews of todos that left review.
type Todos interface {
	GetTodo(id string) (model.Todo, error)
}

var (
	ErrNoRunCommand = errors.New("this project has no start server command (run_command) to preview with")
	ErrNotInReview  = errors.New("only tasks ready for review can be previewed")
	ErrNotFound     = errors.New("no preview running for this task")
)

// DefaultIdle is how long a preview runs without traffic before it's stopped.
const DefaultIdle = 30 * time.Minute

// DefaultKeepEdited is how long a commit preview whose worktree has live
// edits not committed or discarded yet (Manager.Edited) is kept without
// traffic, instead of DefaultIdle: its worktree goes when it stops.
const DefaultKeepEdited = 24 * time.Hour

type entry struct {
	mu   sync.Mutex
	info model.Preview
	addr string // host:port the server answered on (it may listen on ::1 only)

	seen atomic.Int64 // unix nanos of the last traffic
	done chan struct{}
	gone bool // stopped or replaced: the watcher must not touch the map

	// try is set for a project's try session (see try.go), kept under
	// tryKey(project) rather than a todo id; cleanup runs once it stops.
	try     *model.TrySession
	cleanup func()
	dir     string // a try session's worktree
	command string // a commit preview's command, its setup included
}

func (e *entry) snapshot() model.Preview {
	e.mu.Lock()
	defer e.mu.Unlock()
	p := e.info
	p.LastSeen = time.Unix(0, e.seen.Load())
	return p
}

func (e *entry) touch() { e.seen.Store(time.Now().UnixNano()) }

type Manager struct {
	Procs *runner.Manager
	Pub   Publisher
	Todos Todos
	// Domain is the parent of the preview hosts, e.g. "preview.example.com"
	// for https://<todo>.preview.example.com. Empty: previews still run, but
	// are only reachable as http://localhost:<port> on this computer.
	Domain string
	// TrustProxy honours X-Forwarded-Host/-Proto from a TLS-terminating proxy.
	TrustProxy bool
	// Secure reports whether a request reached Dash over HTTPS.
	Secure    func(*http.Request) bool
	IdleAfter time.Duration
	// KeepEdited is how long a try session with live edits (Edited) is
	// kept without traffic (0: DefaultKeepEdited).
	KeepEdited time.Duration
	// Edited, if set, reports whether the try session of project key has
	// live edits in its worktree that would be lost with it.
	Edited func(key string) bool
	// OriginFor, if set, is the Dash origin the preview with host label
	// (a todo id, or <todo>-<runner> for a runner's) signs in at and may be
	// captured from (with org subdomains, the todo's org's); "" falls back
	// to Dash's origin as last seen.
	OriginFor func(label string) string
	// PublicURL, if set (-public-url), is Dash's own origin; otherwise it is
	// learnt from the UI's requests, on hosts the preview domain is under.
	PublicURL string
	// Remote reaches previews running on runners (the hub's side, remote.go).
	// Their hosts are <todo>-<runner>.<domain>. Optional.
	Remote Remote

	hub         atomic.Pointer[hubURL] // on a runner: where its hub serves its previews
	remotePorts sync.Map               // label → int, the port a runner's preview listens on
	remoteOnce  sync.Once
	remoteTr    *http.Transport

	key    []byte       // signs preview tokens and cookies; new on every start
	origin atomic.Value // string: Dash's own origin, as last seen by the UI

	mu      sync.Mutex
	entries map[string]*entry // todo id → its preview
}

func New(procs *runner.Manager, pub Publisher, todos Todos, domain string) *Manager {
	return &Manager{
		Procs: procs, Pub: pub, Todos: todos,
		Domain:    strings.Trim(strings.ToLower(domain), "."),
		IdleAfter: DefaultIdle,
		key:       newKey(),
		entries:   map[string]*entry{},
	}
}

// Start runs t's preview, or returns the one already starting or live.
// A crashed preview is started again.
//
// A terminal preview (model.PreviewTerminal) runs the project's
// preview_command, or a plain shell, in a PTY in the worktree: it is live at
// once (there is no port to wait for) and has no URL; the UI attaches to it
// with Terminal.
func (m *Manager) Start(t model.Todo, p model.Project) (model.Preview, error) {
	terminal := p.TerminalPreview()
	if !terminal && strings.TrimSpace(p.RunCommand) == "" {
		return model.Preview{}, ErrNoRunCommand
	}
	if t.Status != model.StatusReview || t.Worktree == nil {
		return model.Preview{}, ErrNotInReview
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.entries[t.ID]; e != nil && e.try == nil {
		if s := m.info(e); s.State != model.PreviewCrashed {
			e.touch()
			return s, nil
		}
		e.retire()
		delete(m.entries, t.ID)
	}
	var e *entry
	if terminal {
		proc, err := m.startTerminal(p, t.ID, t.Worktree.Path)
		if err != nil {
			return model.Preview{}, err
		}
		e = &entry{done: make(chan struct{}), info: model.Preview{
			TodoID: t.ID, ProjectID: p.ID, ProcessID: proc.ID, Title: todoTitle(t), Kind: model.PreviewTerminal,
			State: model.PreviewLive, TerminalURL: TerminalPath(t.ID), StartedAt: proc.StartedAt,
		}}
	} else {
		proc, err := m.Procs.StartWebFor(p.ID, t.ID, t.Worktree.Path, p.RunCommand)
		if err != nil {
			return model.Preview{}, err
		}
		e = &entry{done: make(chan struct{}), info: webPreview(p.ID, proc)}
		e.info.TodoID, e.info.Title = t.ID, todoTitle(t)
	}
	e.touch()
	m.entries[t.ID] = e
	go m.watch(e)
	m.publish(m.info(e))
	return m.info(e), nil
}

// webPreview is the preview of a web server just started as proc: starting,
// until its port answers.
func webPreview(projectID string, proc model.Process) model.Preview {
	return model.Preview{
		ProjectID: projectID, ProcessID: proc.ID, Kind: model.PreviewWeb, Port: proc.Port, State: model.PreviewStarting,
		LocalURL: fmt.Sprintf("http://localhost:%d/", proc.Port), StartedAt: proc.StartedAt,
	}
}

// info is e as the UI sees it, with the addresses it is served at now.
func (m *Manager) info(e *entry) model.Preview {
	p := e.snapshot()
	if p.Kind == model.PreviewTerminal {
		return p // attached to over a WebSocket, not served
	}
	p.URL, p.OpenURL = m.URL(p.TodoID), ""
	if p.URL != "" {
		p.OpenURL = "/preview/" + p.TodoID
	}
	return p
}

// URL is where t's preview is served, or "" without a preview domain. The
// proxy is Dash's own listener, so it has Dash's scheme and port; on a
// runner connected to a hub with a preview domain, it's the hub's.
func (m *Manager) URL(todoID string) string {
	if h := m.hub.Load(); h != nil && h.template != "" {
		return strings.Replace(h.template, "*", todoID+"-"+h.runner, 1)
	}
	if m.Domain == "" {
		return ""
	}
	scheme, h := "https", todoID+"."+m.Domain
	if u, err := url.Parse(m.dashOrigin()); err == nil && u.Scheme != "" {
		scheme = u.Scheme
		if p := u.Port(); p != "" {
			h += ":" + p
		}
	}
	return scheme + "://" + h + "/"
}

// watch waits for the server's port to answer (starting → live) and for
// the process to exit (→ crashed, unless it was stopped).
func (m *Manager) watch(e *entry) {
	info := e.snapshot()
	sess, err := m.Procs.Attach(info.ProcessID)
	if err != nil {
		return
	}
	exited := make(chan struct{})
	go func() {
		for range sess.Output { // drain: only the end matters here
		}
		close(exited)
	}()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	probing := info.Kind != model.PreviewTerminal // a terminal has no port: it's live already
	for {
		select {
		case <-exited:
			m.exited(e)
			return
		case <-e.done:
			sess.Detach()
			return
		case <-tick.C:
			if !probing {
				continue
			}
			if addr := dial(info.Port); addr != "" {
				probing = false
				e.mu.Lock()
				live := !e.gone
				if live {
					e.addr, e.info.State = addr, model.PreviewLive
				}
				try := e.try != nil
				e.mu.Unlock()
				if live && !try { // a try session has no event: the UI asks for it
					m.publish(m.info(e))
				}
			}
		}
	}
}

// dial finds which loopback address answers on port: dev servers that
// listen on "localhost" are often IPv6-only.
func dial(port int) string {
	for _, host := range []string{"127.0.0.1", "::1"} {
		addr := net.JoinHostPort(host, fmt.Sprint(port))
		if c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond); err == nil {
			c.Close()
			return addr
		}
	}
	return ""
}

func (m *Manager) exited(e *entry) {
	e.mu.Lock()
	if e.gone {
		e.mu.Unlock()
		return
	}
	e.info.State = model.PreviewCrashed
	if p, err := m.Procs.Get(e.info.ProcessID); err == nil {
		e.info.ExitCode = p.ExitCode
	}
	try := e.try != nil
	e.mu.Unlock()
	if !try { // a try session has no event: the UI asks for it
		m.publish(m.info(e))
	}
}

// Get returns todoID's preview.
func (m *Manager) Get(todoID string) (model.Preview, bool) {
	e := m.entry(todoID)
	if e == nil {
		return model.Preview{}, false
	}
	return m.info(e), true
}

func (m *Manager) entry(todoID string) *entry {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.entries[todoID]; e != nil && e.try == nil {
		return e
	}
	return nil
}

// List returns every preview, newest first.
func (m *Manager) List() []model.Preview {
	m.mu.Lock()
	out := make([]model.Preview, 0, len(m.entries))
	for _, e := range m.entries {
		if e.try == nil {
			out = append(out, m.info(e))
		}
	}
	m.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	return out
}

// Stop stops todoID's preview; reason says why (shown in the UI).
func (m *Manager) Stop(todoID, reason string) error {
	m.mu.Lock()
	e := m.entries[todoID]
	if e != nil && e.try != nil {
		e = nil // a try session: StopTry
	}
	if e != nil {
		delete(m.entries, todoID)
	}
	m.mu.Unlock()
	if e == nil {
		return ErrNotFound
	}
	if id, ok := e.retire(); ok {
		m.endProcess(id, "preview", todoID)
	}
	info := m.info(e)
	info.State, info.Reason = model.PreviewStopped, reason
	m.publish(info)
	return nil
}

// retire marks e as stopped or replaced and ends its watcher. It returns the
// process to end; ok is false if e was retired already.
func (e *entry) retire() (procID string, ok bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.gone {
		return "", false
	}
	e.gone = true
	close(e.done)
	return e.info.ProcessID, true
}

// endProcess stops the process id of a retired entry; what and key (a task's
// or project's id) say in the log which one it was.
func (m *Manager) endProcess(id, what, key string) {
	// An interactive shell ignores SIGTERM: hang it up first, as closing its
	// terminal would. A web server gets only the SIGTERM, to shut down cleanly.
	if p, err := m.Procs.Get(id); err == nil && p.Kind == model.ProcPTY {
		m.Procs.HangUp(id)
	}
	if err := m.Procs.Stop(id); err != nil && !errors.Is(err, runner.ErrNotFound) {
		slog.Warn("stop "+what, "id", key, "err", err)
	}
}

// StopAll stops every preview and reports how many there were.
func (m *Manager) StopAll(reason string) int {
	n := 0
	for _, p := range m.List() {
		if m.Stop(p.TodoID, reason) == nil {
			n++
		}
	}
	return n
}

// Observe sees every store event: a todo that leaves review (approved, sent
// back, merged) or is deleted has its preview stopped. It never blocks, as
// the store calls it holding its lock.
func (m *Manager) Observe(ev model.Event) {
	var reason string
	switch ev.Type {
	case model.EvTodoDeleted:
		reason = "the task was deleted"
	case model.EvTodoUpdated:
		t, ok := ev.Data.(model.Todo)
		if !ok || t.Status == model.StatusReview {
			return
		}
		reason = leftReview(t.Status)
	default:
		return
	}
	if m.entry(ev.TodoID) != nil {
		go func() { _ = m.Stop(ev.TodoID, reason) }()
	}
}

func leftReview(s model.TodoStatus) string {
	switch s {
	case model.StatusMerging:
		return "the task was approved"
	case model.StatusMerged:
		return "the task was merged"
	case model.StatusQueued, model.StatusInProgress:
		return "the task was sent back"
	}
	return "the task left review"
}

// Run stops idle previews, and those of todos no longer in review, until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			m.StopAll("Dash is shutting down")
			m.StopTries("Dash is shutting down")
			return
		case <-t.C:
			m.sweep(time.Now())
		}
	}
}

func (m *Manager) sweep(now time.Time) {
	idle := m.IdleAfter
	if idle <= 0 {
		idle = DefaultIdle
	}
	keep := m.KeepEdited
	if keep <= 0 {
		keep = DefaultKeepEdited
	}
	for _, s := range m.Tries() {
		if now.Sub(s.LastSeen) <= idle {
			m.setKept(s.ProjectID, time.Time{})
			continue
		}
		edited := s.Web() && m.Edited != nil && m.Edited(s.ProjectID)
		stop, kept := IdleRule(s.LastSeen, now, idle, keep, edited)
		switch {
		case kept:
			m.setKept(s.ProjectID, s.LastSeen.Add(keep))
		case stop && edited:
			_ = m.StopTry(s.ProjectID, fmt.Sprintf("no traffic for %d hours, with live edits not committed", int(keep.Hours())))
		case stop:
			what := "typing"
			if s.Web() {
				what = "traffic"
			}
			_ = m.StopTry(s.ProjectID, fmt.Sprintf("no %s for %d minutes", what, int(idle.Minutes())))
		}
	}
	for _, p := range m.List() {
		if now.Sub(p.LastSeen) > idle {
			_ = m.Stop(p.TodoID, fmt.Sprintf("no traffic for %d minutes", int(idle.Minutes())))
			continue
		}
		if m.Todos == nil {
			continue
		}
		if t, err := m.Todos.GetTodo(p.TodoID); err != nil {
			_ = m.Stop(p.TodoID, "the task was deleted")
		} else if t.Status != model.StatusReview {
			_ = m.Stop(p.TodoID, leftReview(t.Status))
		}
	}
}

// IdleRule says what becomes of a try session last seen at last, as of now:
// stopped once idle for idle, unless its worktree has live edits (edited),
// which keep it (kept) until it has been idle for keep.
func IdleRule(last, now time.Time, idle, keep time.Duration, edited bool) (stop, kept bool) {
	quiet := now.Sub(last)
	switch {
	case quiet <= idle:
		return false, false
	case edited && quiet <= keep:
		return false, true
	}
	return true, false
}

// setKept marks project key's try session as kept for its live edits
// until until (zero: not kept).
func (m *Manager) setKept(key string, until time.Time) {
	e := m.tryEntry(key)
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if until.IsZero() {
		e.try.KeptUntil = nil
	} else {
		e.try.KeptUntil = &until
	}
}

func (m *Manager) publish(p model.Preview) {
	if m.Pub != nil {
		m.Pub.Publish(model.Event{Type: model.EvPreview, ProjectID: p.ProjectID, TodoID: p.TodoID, Data: p, Time: time.Now()})
	}
}

func todoTitle(t model.Todo) string { return t.Name(80) }
