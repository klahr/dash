package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"github.com/klahr/dash/internal/agent"
	"github.com/klahr/dash/internal/auth"
	"github.com/klahr/dash/internal/hub"
	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/perm"
	"github.com/klahr/dash/internal/preview"
	"github.com/klahr/dash/internal/runner"
	"github.com/klahr/dash/internal/store"
	"github.com/klahr/dash/internal/textutil"
	"github.com/klahr/dash/internal/tunnel"
)

// chatWS streams Claude responses. Protocol (JSON text frames):
//
//	client → {"type":"send","project":"<id>","todo":"<id>","messages":[{"role":"user","content":"…"}, …]}
//	client → {"type":"cancel"} stops the reply streaming, keeping what it said so far
//	           with "unseen": true (the page shows none of the reply yet), its text isn't kept: the question comes back out, as on the page
//	client → {"type":"permission","id":"<id>","decision":"allow"|"deny","answers":{question: answer}} (answers only for AskUserQuestion)
//	client → {"type":"shell","id":"<id>","project":"<id>","todo":"<id>","messages":[…, {"role":"user","content":"!<command>"}]}
//	server → {"kind":"thinking"|"text"|"done"|"error","text":"…"}
//	server → {"kind":"cwd","text":"<dir>"} where the turn runs
//	server → {"kind":"tool_use","id":"…","tool":"Bash","input":{…}}
//	server → {"kind":"tool_result","id":"…","text":"<output>","is_error":bool}
//	           a show_image or show_file call's also has "attachment": the file, stored as an upload, which shows in the reply
//	server → {"kind":"permission","id":"<id>","tool":"Bash","input":{…}} asks to approve a tool call
//	server → {"kind":"permission_decided","id":"<id>","text":"allow"|"deny"|"timeout"}
//	server → {"kind":"shell_output","id":"<id>","text":"<output so far>"}
//	server → {"kind":"shell_done","id":"<id>","shell":{"command","output","exit_code",…}}
//	server → {"kind":"suggestion","text":"<the user's likely next message>"} after "done"
//	server → {"kind":"stale","text":"…"} a project chat's turn from an out-of-date copy, refused
//
// A "send" or "shell" may carry "turn": the client's number for it, which
// comes back as "turn" on every delta of that turn (and on its "stale" or
// "error"), so the client drops a stopped turn's deltas that arrive after
// it sent the next one on the same socket.
//
// The client sends the conversation in full each turn, with "base": how many
// of its messages are saved. A project chat is the user's own, kept by the
// server: the turn continues the saved conversation with the messages after
// base, and saves only what it adds, after whatever the user's other devices
// saved meanwhile. A "base" that isn't the saved conversation's length (or
// messages that differ from it) is refused with "stale", so the client
// reloads (GET /api/projects/{id}/chat); a stale copy never removes
// messages. Only "rewind": true does, and only the saved conversation's last
// turn, which the user edits or retries (see chatRequest.Rewind). Saving or clearing it tells the user's dashboards
// (model.EvProjectChat), as do its turns beginning and ending; meanwhile GET
// sets X-Chat-Busy.
// Each completed turn is saved, and GET /api/chat returns it after a restart.
// The global chat also saves the question as soon as it arrives, so a turn cut
// short by a restart can be sent again; GET /api/chat sets X-Chat-Busy while
// one of its turns is running.
// A new "send" cancels any response still streaming. Without "project" or
// "todo" it is the global chat, run in the chatter's default directory; on
// a hub that doesn't run Claude itself, on one of the caller's runners
// ("runner": its id, else the first online), announced with
// {"kind":"runner","text":"<name>"}. A runner runs the global chat only for
// its owner, asked through the hub, and doesn't save it (the hub does).
// With "project", Claude runs in that project's main checkout and the turn is
// saved to the caller's own GET /api/projects/{id}/chat. On a hub that doesn't run Claude, or
// for a project whose tasks run on runners, it runs instead on the caller's
// runner linked to the project (announced with {"kind":"runner"}), in that
// runner's clone and with the hub project's permission mode; the hub saves it.
// With "todo", the conversation is about that todo: Claude sees its title,
// status, instructions and changes, runs in its worktree while it has one,
// and the turn is saved to GET /api/todos/{id}/chat. With "review": true as
// well, the todo (which must be in review) is marked reviewing until the turn
// ends, and its status can't change meanwhile.
//
// A "shell" message runs a command the user typed with a leading "!" in a
// project's or a task's chat instead of asking Claude (see chatShell): in
// the directory Claude would run in, on the same runner, and its last
// message, with the command's result added, is saved like a turn. "cancel"
// stops it; its "id" comes back on its deltas.
//
// With "suggest": true on a "send", once Claude's reply is done and saved, a
// short call to the small model (see agent.Titler.Suggest) guesses what the
// user will say next, sent as a "suggestion" after "done" (nothing when it
// has no guess, fails or no runner is online). It runs where the turn's
// short calls run (this Dash, or the caller's runner on a hub), and is
// dropped when another message arrives first. Without it, no call is made.
func (s *Server) chatWS(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	conn, err := hub.Upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	// The client sends the whole conversation each turn, which is kept in
	// memory and saved: refuse a longer one (the browser sees close code
	// 1009). A hub's request has the task's context and changes added.
	if auth.FromHub(r.Context()) {
		conn.SetReadLimit(maxChatFrame + maxChatDiff + 1<<20)
	} else {
		conn.SetReadLimit(maxChatFrame)
	}

	var wmu sync.Mutex
	send := func(d agent.ChatDelta) {
		wmu.Lock()
		defer wmu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		_ = conn.WriteJSON(d)
	}
	ctx, cancelAll := context.WithCancel(r.Context())
	defer cancelAll()
	cs := newChatSession(s, r, sv, ctx, send)
	for {
		var msg chatRequest
		if err := conn.ReadJSON(&msg); err != nil {
			cs.cancelTurn() // denies whatever is waiting for approval
			return
		}
		cs.handle(msg)
	}
}

// chatSession is one chat socket's state (see chatWS): the turn running on
// it, and how it is stopped and saved.
type chatSession struct {
	s    *Server
	r    *http.Request
	sv   *service
	ctx  context.Context // ends with the socket
	send func(agent.ChatDelta)

	approvals *chatApprovals
	relay     *chatRelay // the turn running on the caller's runner, if any

	// Only the read loop (handle) uses these three.
	// cancelTurn cuts the running turn short.
	cancelTurn context.CancelFunc
	// stopTurn marks the running turn stopped by the user (a "cancel"), which
	// keeps what it said so far (unless unseen), before cancelTurn cuts it
	// short.
	stopTurn func(unseen bool)
	// turnDone closes when the last turn has finished saving.
	turnDone <-chan struct{}

	// turnSeq numbers the turns, so a stopped turn whose save comes late
	// (after the next send stopped waiting for it) doesn't write over the
	// newer conversation. Guarded by turnMu, held across that late save.
	turnMu  sync.Mutex
	turnSeq uint64
}

func newChatSession(s *Server, r *http.Request, sv *service, ctx context.Context, send func(agent.ChatDelta)) *chatSession {
	idle := make(chan struct{})
	close(idle)
	return &chatSession{
		s: s, r: r, sv: sv, ctx: ctx, send: send,
		approvals:  &chatApprovals{send: send, timeout: chatApprovalTimeout},
		relay:      &chatRelay{},
		cancelTurn: func() {},
		stopTurn:   func(bool) {},
		turnDone:   idle,
	}
}

// handle acts on one message from the client.
func (cs *chatSession) handle(msg chatRequest) {
	switch msg.Type {
	case "permission":
		if !cs.approvals.answer(msg.ID, perm.Answer{Allow: msg.Decision == "allow", Answers: msg.Answers}) {
			// Asked by the turn on the caller's runner.
			cs.relay.send(map[string]any{"type": "permission", "id": msg.ID, "decision": msg.Decision, "answers": msg.Answers})
		}
		return
	case "cancel":
		cs.stopTurn(msg.Unseen)
	}
	cs.cancelTurn()
	if msg.Type != "send" && msg.Type != "shell" {
		return
	}
	send := cs.turnSend(msg.Turn)
	// Let a stopped turn save what it said before this one saves the
	// conversation (which already has it).
	select {
	case <-cs.turnDone:
	case <-time.After(5 * time.Second):
	}
	if err := cs.sv.writable(); err != nil {
		// The chat runs Claude, which can change the projects.
		send(agent.ChatDelta{Kind: "error", Text: err.Error()})
		return
	}
	if msg.Type == "shell" {
		cs.startShellTurn(msg, send)
	} else {
		cs.startClaudeTurn(msg, send)
	}
}

// turnSend is how turn n (the client's number for it, if any) sends its
// deltas: each carries n.
func (cs *chatSession) turnSend(n uint64) func(agent.ChatDelta) {
	return func(d agent.ChatDelta) {
		d.Turn = n
		cs.send(d)
	}
}

// resolve is resolveChatTurn for msg, telling the client with send when it fails.
func (cs *chatSession) resolve(msg chatRequest, shell bool, send func(agent.ChatDelta)) (chatSetup, bool) {
	ct, err := cs.s.resolveChatTurn(cs.ctx, cs.r, cs.sv, msg, shell, cs.relay)
	if errors.Is(err, errStaleChat) {
		send(agent.ChatDelta{Kind: "stale", ID: msg.ID, Text: err.Error()})
		return ct, false
	}
	if err != nil {
		send(agent.ChatDelta{Kind: "error", Text: err.Error()})
		return ct, false
	}
	return ct, true
}

// startShellTurn runs msg's "!" command (see chatShell), sending its deltas with send.
func (cs *chatSession) startShellTurn(msg chatRequest, send func(agent.ChatDelta)) {
	command, err := shellRequest(msg.general(), msg.Messages)
	if err != nil {
		send(agent.ChatDelta{Kind: "error", ID: msg.ID, Text: err.Error()})
		return
	}
	ct, ok := cs.resolve(msg, true, send)
	if !ok {
		return
	}
	if err := cs.s.shellAllowed(cs.r, ct.chatter); err != nil {
		send(agent.ChatDelta{Kind: "error", ID: msg.ID, Text: err.Error()})
		return
	}
	turnCtx := cs.beginTurn(ct, msg, send)
	_, saveIfNewest := cs.newTurn(ct.save)
	cs.stopTurn = func(bool) {}
	sh := chatShell{chatter: ct.chatter, dir: ct.dir, command: command, id: msg.ID, timeout: cs.s.ChatCommandTimeout, send: send}
	cs.turnDone = runShellTurn(turnCtx, sh, ct.history, ct.running, saveIfNewest)
}

// startClaudeTurn streams Claude's reply to msg (see runClaudeTurn) with send.
func (cs *chatSession) startClaudeTurn(msg chatRequest, send func(agent.ChatDelta)) {
	ct, ok := cs.resolve(msg, false, send)
	if !ok {
		return
	}
	turnCtx := cs.beginTurn(ct, msg, send)
	seq, saveIfNewest := cs.newTurn(ct.save)
	var stopped turnStop
	cs.stopTurn = stopped.stop
	// suggestNext guesses the user's next message once the reply is
	// saved. A runner answering its hub leaves that to the hub, which
	// asks it as a short call. The turn's context ends with the next
	// message: a late guess is dropped.
	var suggestNext func([]agent.ChatMessage, []string)
	if msg.Suggest && !ct.forHub {
		suggestNext = func(answered []agent.ChatMessage, done []string) {
			go sendSuggestion(turnCtx, cs.sv, answered, done, func(text string) {
				cs.ifNewest(seq, func() {
					if turnCtx.Err() == nil {
						send(agent.ChatDelta{Kind: "suggestion", Text: text})
					}
				})
			})
		}
	}
	cs.turnDone = cs.s.runClaudeTurn(turnCtx, cs.sv.c, ct, &stopped, send, saveIfNewest, suggestNext)
}

// beginTurn is the context of ct's turn, which the next message (or the
// socket closing) ends: cancelTurn ends it. Its approval requests go out
// with send.
func (cs *chatSession) beginTurn(ct chatSetup, msg chatRequest, send func(agent.ChatDelta)) context.Context {
	turnCtx, cancel := context.WithCancel(cs.ctx)
	cs.cancelTurn = cancel
	turnCtx = agent.WithApprover(turnCtx, cs.approvals.forTurnSending(turnCtx, send))
	return cs.s.chatTurnContext(turnCtx, cs.r, ct, msg)
}

// chatTurnContext adds to ctx what ct's turn's tools act with: its
// permission mode, its project, and who they act as.
func (s *Server) chatTurnContext(ctx context.Context, r *http.Request, ct chatSetup, msg chatRequest) context.Context {
	ctx = agent.WithPermissionMode(ctx, ct.mode)
	ctx = agent.WithProject(ctx, ct.pid)
	// The chat's tools act as its user in their org (for another Dash's
	// request, this Dash's env account in the default org).
	if owner := s.requestOwner(r); owner.Valid() {
		ctx = mcptools.WithCaller(ctx, owner)
	}
	if ct.forHub {
		// The hub's chat: its tools act on the hub's board.
		ctx = mcptools.ForHub(ctx, msg.Project)
	}
	if ct.goal != "" {
		// A goal's coordinator: read-only, with its goal's tools.
		ctx = agent.AsCoordinator(mcptools.WithGoal(ctx, ct.goal))
	}
	return ctx
}

// newTurn makes the turn starting now the newest: a stopped turn still
// saving finishes first, a later one skips its save. saveIfNewest saves
// with save a turn that ends late, unless a newer turn already has the
// conversation.
func (cs *chatSession) newTurn(save func([]agent.ChatMessage) error) (seq uint64, saveIfNewest func([]agent.ChatMessage)) {
	cs.turnMu.Lock()
	cs.turnSeq++
	seq = cs.turnSeq
	cs.turnMu.Unlock()
	return seq, func(turn []agent.ChatMessage) {
		cs.ifNewest(seq, func() {
			if err := save(turn); err != nil {
				slog.Error("save chat", "err", err)
			}
		})
	}
}

// ifNewest runs f, holding turnMu, if turn seq is still the newest.
func (cs *chatSession) ifNewest(seq uint64, f func()) {
	cs.turnMu.Lock()
	defer cs.turnMu.Unlock()
	if cs.turnSeq == seq {
		f()
	}
}

// chatRequest is a message from the chat client (see chatWS).
type chatRequest struct {
	Type     string              `json:"type"`
	Project  string              `json:"project"`
	Todo     string              `json:"todo"`
	Messages []agent.ChatMessage `json:"messages"`
	ID       string              `json:"id"`
	Decision string              `json:"decision"`
	// Answers are the user's answers to a question ("permission" for an
	// AskUserQuestion request), keyed by question text.
	Answers map[string]string `json:"answers,omitempty"`
	Review  bool              `json:"review"`  // with "todo": the turn reviews it, locking its status
	Runner  string            `json:"runner"`  // chat on a hub that doesn't run Claude: which of the caller's runners
	Mode    string            `json:"mode"`    // a hub's project chat on its runner: the hub project's permission mode
	Suggest bool              `json:"suggest"` // guess the user's next message once the reply is done
	// Hub marks a hub's own chat on its runner (runnerChat): Project
	// and Todo are the hub's ids, not the runner's.
	Hub bool `json:"hub"`
	// Goal is the goal whose coordinator the chat talks to (see
	// resolveGoalChat); on a runner, with Hub, the hub's id of it.
	Goal string `json:"goal"`
	// Base, in a project's chat, is how many messages of the saved
	// conversation Messages starts with; the rest are new. A client whose
	// copy is out of date (Base isn't what is saved) is told "stale" and
	// reloads. Without it, the last message is the only new one.
	Base *int `json:"base"`
	// Rewind, in a project's chat, takes the saved conversation's last turn
	// (at most its last two messages) out first: Base may be up to two
	// short of what is saved, and the messages after it are dropped, so
	// the turn is sent again, edited or retried.
	Rewind bool `json:"rewind"`
	// Unseen, with "cancel", says the page shows none of the reply yet: it
	// took the question back out, so the stopped turn doesn't save the text
	// that reached the server meanwhile (see turnStop).
	Unseen bool `json:"unseen"`
	// Turn, with "send" or "shell", is the client's number for the turn,
	// echoed on its deltas (see chatWS).
	Turn uint64 `json:"turn"`
}

// turnStop marks a Claude turn stopped by the user, and whether the page
// had seen any of its reply then.
type turnStop struct{ stopped, unseen atomic.Bool }

func (t *turnStop) stop(unseen bool) {
	t.unseen.Store(unseen)
	t.stopped.Store(true)
}

// general reports whether m is for the general chat, not a project's, a task's or a goal's.
func (m chatRequest) general() bool { return m.Project == "" && m.Todo == "" && m.Goal == "" }

// chatSetup is what one "send" or "shell" message runs: on which chatter,
// where and with which permission mode, and how its conversation is saved.
type chatSetup struct {
	chatter   agent.Chatter
	dir, mode string
	pid       string // the project the turn is in, if any
	// history is the conversation the client sent, with this server's
	// records of its attachments; prompt is what Claude is given for it.
	history, prompt []agent.ChatMessage
	save            func([]agent.ChatMessage) error
	endReview       func() // ends a task review the turn began
	general         bool   // the general chat
	forHub          bool   // this runner's owner's chat, asked through the hub
	goal            string // the goal whose coordinator the turn is (the hub's id, with forHub)
	// running, if set, is told when the turn starts (1) and ends (-1): a
	// project chat is busy meanwhile.
	running func(delta int)
}

// chatFor is the chatter of project p's chats on this Dash: its agent's
// (ChatFor), else Chat.
func (s *Server) chatFor(p model.Project) agent.Chatter {
	if s.Chat != nil && s.ChatFor != nil {
		if c := s.ChatFor(p); c != nil {
			return c
		}
	}
	return s.Chat
}

// chatAsk is one chat message being resolved into a chatSetup (see
// resolveChatTurn): what was asked, by whom, and how.
type chatAsk struct {
	ctx   context.Context
	sv    *service
	msg   chatRequest
	shell bool
	relay *chatRelay
	// user is who the conversation is saved as writing its new questions.
	user int64
	// ownViaHub: a chat in one of this runner's own projects (made or
	// added here, which the hub keeps no record of), opened through the
	// hub at /peer/{runner}/…. It runs and is saved here, as on this
	// runner, where the hub's UI reads it back from.
	ownViaHub bool
}

// ownMode is mode, or the one the hub sent for this runner's own project.
func (t *chatAsk) ownMode(mode string) string {
	if t.ownViaHub && t.msg.Mode != "" && validChatMode(t.msg.Mode) {
		return t.msg.Mode
	}
	return mode
}

// setPrompt gives ct the client's history, if its mode didn't set one, and
// the prompt for it.
func (t *chatAsk) setPrompt(ct *chatSetup) {
	if ct.history == nil {
		ct.history = t.sv.chatAttachments(t.msg.Messages)
	}
	ct.prompt = withAttachments(agent.WithShellText(ct.history))
}

// chatOnRunner is the chat on x, the caller's runner, unless finding it
// failed (err) or the question's files can't be sent there (too big, or a
// runner too old to take them).
func (s *Server) chatOnRunner(t *chatAsk, x tunnel.Runner, err error, project, todo, mode string) (agent.Chatter, error) {
	if err != nil {
		return nil, err
	}
	c := runnerChat{fleet: s.fleet(), runner: x, user: t.sv.c.User, relay: t.relay, project: project, todo: todo, mode: mode}
	if err := c.sendFiles(t.ctx, t.sv.chatAttachments(lastMessage(t.msg.Messages))); err != nil {
		return nil, err
	}
	return c, nil
}

// lastMessage is history's last message, if any, as a history of its own.
func lastMessage(history []agent.ChatMessage) []agent.ChatMessage {
	return history[max(len(history)-1, 0):]
}

// chatOnRunnerOrHere is chatOnRunner, except that where it fails on a Dash
// that runs Claude itself (not a hub) it is nil and no error: the chat
// stays here.
func (s *Server) chatOnRunnerOrHere(t *chatAsk, x tunnel.Runner, err error, project, todo, mode string) (agent.Chatter, error) {
	c, err := s.chatOnRunner(t, x, err, project, todo, mode)
	if err != nil && !s.hub() {
		return nil, nil
	}
	return c, err
}

// appendOnlySave is a chatSetup's save for a conversation kept append-only,
// of which the first known messages are saved: it appends the messages
// after those (if any) with appendFn and counts them as saved.
func appendOnlySave(known int, appendFn func(...model.ChatMessage) error) func([]agent.ChatMessage) error {
	return func(msgs []agent.ChatMessage) error {
		if len(msgs) <= known {
			return nil
		}
		err := appendFn(msgs[known:]...)
		known = len(msgs)
		return err
	}
}

// resolveChatTurn works out where msg's turn runs and how it is saved: on
// this Dash or on one of the caller's runners, in a scratch directory, a
// project's checkout or a task's worktree. Its error is the client's to see.
func (s *Server) resolveChatTurn(ctx context.Context, r *http.Request, sv *service, msg chatRequest, shell bool, relay *chatRelay) (chatSetup, error) {
	ct := chatSetup{chatter: s.Chat, endReview: func() {}, general: msg.general()}
	if sv.c.Planner {
		// A planner has the general chat only, on their own runner (their
		// Claude login), with Planning's tools (see plannerBoard).
		if !msg.general() {
			return ct, errPlannerChat
		}
		if !s.hub() {
			return ct, errors.New("a planner's chat runs on their own runner, which connects to a hub; this Dash isn't one")
		}
	}
	t := &chatAsk{ctx: ctx, sv: sv, msg: msg, shell: shell, relay: relay, user: sv.c.User}
	// A chat for this runner's owner, asked through the hub.
	ct.forHub = auth.FromHub(r.Context())
	if ct.forHub {
		if err := s.forOwner(r); err != nil {
			return ct, err
		}
		if msg.Project != "" {
			if _, linked := sv.hubProject(msg.Project); !linked {
				if msg.Hub {
					// The hub's project, which this runner has no checkout of.
					return ct, errors.New("this runner has no clone of that project: give it the labels the project runs on (Project settings → Agent & runners), or, if it has them, cloning it failed (see the runner's log)")
				}
				if _, err := sv.ownProject(msg.Project); err != nil {
					return ct, errors.New("this runner has no project with that id")
				}
				ct.forHub, t.ownViaHub = false, true
				t.user = hubUser(r) // the runner's owner, checked above
			}
		}
	}
	var err error
	switch {
	case ct.forHub:
		ct, err = s.resolveHubChat(t, ct)
	case msg.Goal != "" && !t.ownViaHub:
		return s.resolveGoalChat(ctx, sv, msg, shell, relay)
	case msg.Goal != "":
		return ct, errors.New("a goal's chat runs in the hub's project")
	case msg.Todo != "":
		ct, err = s.resolveTodoChat(t, ct)
	case msg.Project != "":
		ct, err = s.resolveProjectChat(t, ct)
	default:
		ct, err = s.resolveGeneralChat(t, ct)
	}
	if err != nil {
		return ct, err
	}
	if ct.chatter == nil {
		return ct, errChatUnavailable
	}
	return ct, nil
}

// resolveHubChat sets up a turn for this runner's owner, through the hub:
// Claude runs here, in a scratch directory, the runner's clone of the hub's
// project or its worktree of the hub's task, and the hub keeps the
// conversation (with the task's context already in it).
func (s *Server) resolveHubChat(t *chatAsk, ct chatSetup) (chatSetup, error) {
	msg, sv := t.msg, t.sv
	if msg.Goal != "" {
		if msg.Project == "" || msg.Todo != "" {
			return ct, errors.New("a goal's chat runs in the hub's project")
		}
		if t.shell {
			return ct, fmt.Errorf("%w: commands don't run in a goal's chat", errBadRequest)
		}
		ct.goal = msg.Goal
	}
	if msg.Todo != "" && msg.Project == "" {
		return ct, errors.New("the hub didn't say which project the task is in")
	}
	var runnerDiff, runnerBranch string // a hub task's changes, as this runner has them
	if msg.Project != "" {
		p, _ := sv.hubProject(msg.Project) // found by resolveChatTurn
		ct.dir, ct.mode, ct.pid = p.Path, p.ChatPermissionMode, p.ID
		ct.chatter = s.chatFor(p)
		if validChatMode(msg.Mode) {
			ct.mode = msg.Mode // the hub's project settings are the ones its users edit
		}
		if task, ok := sv.hubTodo(msg.Todo); ok && task.ProjectID == p.ID {
			// Let Claude read the files as the task left them here.
			var dir string
			dir, runnerBranch, runnerDiff = s.taskWorktree(t.ctx, p, task, t.shell)
			if dir != "" {
				ct.dir = dir
			}
		}
	} else {
		var err error
		if ct.dir, err = s.chatScratch(); err != nil {
			return ct, err
		}
	}
	ct.save = func([]agent.ChatMessage) error { return nil }
	// The hub sent the files first and named them to Claude already: by
	// its paths, which become this runner's copies'.
	ct.history = sv.hubChatAttachments(msg.Messages)
	ct.prompt = agent.WithShellText(ct.history)
	if msg.Todo != "" {
		ct.prompt = withRunnerChanges(runnerBranch, runnerDiff, ct.prompt)
	}
	return ct, nil
}

// resolveGeneralChat sets up a turn of the caller's general chat: here, or
// on a hub (which doesn't run Claude) on the caller's own runner.
func (s *Server) resolveGeneralChat(t *chatAsk, ct chatSetup) (chatSetup, error) {
	sv := t.sv
	if sv.c.User == 0 {
		return ct, errors.New("the general chat is a person's: sign in to use it")
	}
	if s.hub() {
		x, err := s.claudeRunner(sv.c, t.msg.Runner)
		if ct.chatter, err = s.chatOnRunner(t, x, err, "", "", ""); err != nil {
			return ct, err
		}
	}
	// Each conversation is saved with who wrote its new questions.
	user := t.user
	err := t.sharedChat(&ct, func() []agent.ChatMessage { return sv.data.Chat(user) }, func(msgs []agent.ChatMessage) error { return sv.data.SetChat(user, msgs) })
	return ct, err
}

// resolveProjectChat sets up a turn of the caller's chat about a project.
// The server keeps the conversation: the turn continues the saved one with
// what the client added, and saves only what it adds.
func (s *Server) resolveProjectChat(t *chatAsk, ct chatSetup) (chatSetup, error) {
	msg, sv, user := t.msg, t.sv, t.user
	p, err := sv.data.GetProject(msg.Project)
	if err != nil {
		return ct, err
	}
	ct.dir, ct.mode, ct.pid = p.Path, t.ownMode(p.ChatPermissionMode), p.ID
	ct.chatter = s.chatFor(p)
	stored, err := sv.data.ProjectChat(p.ID, user)
	if err != nil {
		return ct, err
	}
	added, keep, err := projectChatAdded(stored, msg)
	if err != nil {
		return ct, err
	}
	if keep < len(stored) {
		ok, err := sv.data.RewindProjectChat(p.ID, user, len(stored), keep)
		if err != nil {
			return ct, err
		}
		if !ok {
			return ct, errStaleChat
		}
		stored = stored[:keep]
	}
	for i := range added {
		added[i].CreatedBy = user
	}
	ct.history = append(slices.Clip(stored), sv.chatAttachments(added)...)
	ct.save = appendOnlySave(len(stored), func(msgs ...model.ChatMessage) error {
		for i := range msgs {
			if msgs[i].Role != "user" {
				msgs[i].CreatedBy = 0
			}
		}
		return sv.data.AppendProjectChat(p.ID, user, msgs...)
	})
	org, pid := sv.c.Org, p.ID
	ct.running = func(delta int) { s.projectTurn(org, user, pid, delta) }
	if s.projectChatOnRunner() {
		// Claude runs on the caller's runner, in its clone of the project.
		x, err := s.projectChatRunner(sv.c, p, msg.Runner)
		if err == nil {
			err = sv.cloneForChat(t.ctx, x, p)
		}
		c, err := s.chatOnRunnerOrHere(t, x, err, p.ID, "", p.ChatPermissionMode)
		if err != nil {
			return ct, err
		}
		if c != nil {
			ct.chatter = c
		}
	}
	t.setPrompt(&ct)
	if !t.shell {
		// The user is trying the project in its Try terminal: the chat
		// reads it and files what they find (see TryInstructions).
		ct.prompt = withTryContext(s.tryContext(t.ctx, sv.c, p), ct.prompt)
	}
	return ct, nil
}

// resolveTodoChat sets up a turn of the chat about a task, which reads the
// files as the task left them and is saved with the task.
func (s *Server) resolveTodoChat(t *chatAsk, ct chatSetup) (chatSetup, error) {
	msg, sv := t.msg, t.sv
	t.setPrompt(&ct)
	task, err := sv.data.GetTodo(msg.Todo)
	if err == nil && t.ownViaHub && task.ProjectID != msg.Project {
		err = errors.New("this runner has no task with that id in that project")
	}
	if err != nil {
		return ct, err
	}
	var diff string
	if p, err := sv.data.GetProject(task.ProjectID); err == nil {
		ct.dir, ct.mode = p.Path, t.ownMode(p.ChatPermissionMode)
		ct.chatter = s.chatFor(p)
		runs := false
		if s.todoChatOnRunner(p, task) {
			// Claude runs on the caller's runner: the one that ran the
			// task, in its worktree, else one linked to the project, in
			// its clone. The runner adds the changes it has.
			x, err := s.todoChatRunner(sv.c, p, task, msg.Runner)
			c, err := s.chatOnRunnerOrHere(t, x, err, p.ID, task.ID, p.ChatPermissionMode)
			if err != nil {
				return ct, err
			}
			if c != nil {
				ct.chatter, runs = c, true
			}
		}
		if !runs {
			// Let Claude read the files as the todo left them.
			var dir string
			if dir, _, diff = s.taskWorktree(t.ctx, p, task, t.shell); dir != "" {
				ct.dir = dir
			}
		}
	}
	// The chat is everyone's who sees the task: a turn from an out-of-date
	// copy would save over what the others (and Dash) added since.
	load := func() []agent.ChatMessage { prev, _ := sv.data.TodoChat(task.ID); return prev }
	if err := t.sharedChat(&ct, load, func(msgs []agent.ChatMessage) error { return sv.data.SetTodoChat(task.ID, msgs) }); err != nil {
		return ct, err
	}
	ct.prompt = withTodoContext(task, diff, ct.prompt)
	if ct.chatter == nil {
		return ct, errChatUnavailable
	}
	if msg.Review && !t.shell {
		if ct.endReview, err = s.beginReview(sv, task.ID); err != nil {
			return ct, err
		}
	}
	return ct, nil
}

var errChatUnavailable = errors.New("chat is not available on this Dash")

// errPlannerChat: project, task and goal chats are for members.
var errPlannerChat = errors.New("planners have the general chat only: project, task and goal chats are for members")

// errStaleChat refuses a turn sent from an out-of-date copy of a chat
// (another device of the user's, a teammate in a task's chat, or Dash added
// to it or cleared it since, or the copy was never loaded): the client
// reloads the chat before sending again.
var errStaleChat = errors.New("this chat changed elsewhere: it has been reloaded, send your message again")

// sharedChatMu makes each sharedChatSave's read and write of the
// conversation one step, so two turns saving at once don't lose either.
var sharedChatMu sync.Mutex

// sharedChat sets up ct's history and save for a conversation saved whole
// (load reads it, store replaces it): a task's chat or the general chat. As
// in a project's chat (see projectChatAdded), the turn continues the saved
// conversation with what the client added, and a copy that isn't the saved
// one is refused as stale.
func (t *chatAsk) sharedChat(ct *chatSetup, load func() []agent.ChatMessage, store func([]agent.ChatMessage) error) error {
	stored := load()
	msg := t.msg
	if b := len(stored) - 1; b >= 0 && len(msg.Messages) == b+1 && (msg.Base == nil || *msg.Base == b) &&
		stored[b].Role == "user" && msg.Messages[b].Role == "user" && msg.Messages[b].Content == stored[b].Content {
		// A question saved unanswered (the general chat saves it as its
		// turn starts), asked again: it takes the place of the saved one.
		msg.Rewind = true
	}
	added, keep, err := projectChatAdded(stored, msg)
	if err != nil {
		return err
	}
	ct.history = append(slices.Clone(stored[:keep]), t.sv.chatAttachments(added)...)
	ct.save = sharedChatSave(stored, keep, t.user, load, store)
	t.setPrompt(ct)
	return nil
}

// sharedChatSave saves a turn of a conversation saved whole, which was
// stored when the turn began and continues from its first keep messages
// (fewer with Rewind): it is given the turn's conversation in full, and
// saves what the turn added after those. Where another turn (or Dash) saved
// to it meanwhile, that stays, and what this turn hasn't saved yet goes
// after it. New questions are user's (see authored).
func sharedChatSave(stored []agent.ChatMessage, keep int, user int64, load func() []agent.ChatMessage, store func([]agent.ChatMessage) error) func([]agent.ChatMessage) error {
	// last is the conversation as this turn last saw it saved, of which the
	// first prefix messages aren't this turn's; saved is how many after
	// them are.
	last, prefix, saved := stored, keep, 0
	return func(msgs []agent.ChatMessage) error {
		sharedChatMu.Lock()
		defer sharedChatMu.Unlock()
		cur := load()
		if !sameChat(cur, last) {
			keep, prefix, saved = keep+saved, len(cur), 0
		}
		ours := msgs[min(keep, len(msgs)):]
		next := authored(cur, append(slices.Clone(cur[:prefix]), ours...), user)
		if err := store(next); err != nil {
			return err
		}
		last, saved = next, len(ours)
		return nil
	}
}

// sameChat reports whether a and b are the same conversation.
func sameChat(a, b []agent.ChatMessage) bool {
	return slices.EqualFunc(a, b, func(x, y agent.ChatMessage) bool { return x.Role == y.Role && x.Content == y.Content })
}

// projectChatAdded is what msg adds to stored, the user's saved chat about
// a project: the messages after the msg.Base it was written on, and how
// many of stored to keep (all of them, unless msg.Rewind takes its last
// turn out). A copy that isn't stored (shorter, longer or different) is
// stale: saving from it could take out messages another device added.
func projectChatAdded(stored []agent.ChatMessage, msg chatRequest) ([]agent.ChatMessage, int, error) {
	base := len(msg.Messages) - 1
	if msg.Base != nil {
		base = *msg.Base
	}
	ok := base == len(stored)
	if msg.Rewind {
		ok = base <= len(stored) && base >= len(stored)-2
	}
	if !ok || base < 0 || base >= len(msg.Messages) {
		return nil, 0, errStaleChat
	}
	for i, m := range stored[:base] {
		if c := msg.Messages[i]; c.Role != m.Role || c.Content != m.Content {
			return nil, 0, errStaleChat
		}
	}
	return append([]agent.ChatMessage(nil), msg.Messages[base:]...), base, nil
}

// resolveGoalChat sets up a turn of the chat with msg.Goal's coordinator:
// the goal's conversation continued with the user's latest message (the
// client's history is only the display; the goal keeps the conversation,
// which its wake-ups add to as well), run as the coordinator, read-only,
// with the goal's tools, as the caller. Turns of one goal take turns with
// its wake-ups. A message to a coordinator waiting on a question answers it.
func (s *Server) resolveGoalChat(ctx context.Context, sv *service, msg chatRequest, shell bool, relay *chatRelay) (chatSetup, error) {
	ct := chatSetup{endReview: func() {}}
	if shell {
		return ct, fmt.Errorf("%w: commands don't run in a goal's chat", errBadRequest)
	}
	g, err := sv.data.GetGoal(msg.Goal)
	if err != nil {
		return ct, err
	}
	if (msg.Project != "" && msg.Project != g.ProjectID) || msg.Todo != "" {
		return ct, fmt.Errorf("%w: a goal's chat is about the goal only", errBadRequest)
	}
	if n := len(msg.Messages); n == 0 || msg.Messages[n-1].Role != "user" {
		return ct, fmt.Errorf("%w: send the message to the coordinator last", errBadRequest)
	}
	p, err := sv.data.GetProject(g.ProjectID)
	if err != nil {
		return ct, err
	}
	chatter, dir, err := s.coordinatorChatter(ctx, sv, p, g, msg.Runner, relay)
	if err == nil {
		if rc, remote := chatter.(runnerChat); remote {
			err = rc.sendFiles(ctx, sv.chatAttachments(lastMessage(msg.Messages)))
		}
	}
	if err != nil {
		return ct, err
	}
	ct.chatter = goalLocked{chatter, s.goals().lock(g.ID)}
	ct.dir, ct.pid, ct.goal = dir, p.ID, g.ID
	stored, _ := sv.data.GoalChat(g.ID)
	asked := sv.chatAttachments(msg.Messages[len(msg.Messages)-1:])[0]
	if asked.At == nil {
		asked.At = ptr(now())
	}
	asked.CreatedBy = sv.c.author()
	ct.history = append(slices.Clip(stored), asked)
	ct.prompt = withAttachments(s.coordinatorPrompt(sv, g, stored, asked))
	ct.save = appendOnlySave(len(stored), func(msgs ...model.ChatMessage) error {
		err := sv.data.AppendGoalChat(g.ID, msgs...)
		s.goals().answered(sv.data, g.ID)
		return err
	})
	return ct, nil
}

// goalLocked runs a chatter's turns under a goal's turn lock.
type goalLocked struct {
	agent.Chatter
	mu *sync.Mutex
}

func (c goalLocked) Stream(ctx context.Context, dir string, history []agent.ChatMessage, emit func(agent.ChatDelta)) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Chatter.Stream(ctx, dir, history, emit)
}

// taskWorktree is where a chat about t reads its files: t's worktree while
// it has one that isn't merged ("" otherwise), with its branch; and, for a
// Claude turn rather than a shell command, the changes t has made.
func (s *Server) taskWorktree(ctx context.Context, p model.Project, t model.Todo, shell bool) (dir, branch, diff string) {
	if t.Worktree == nil {
		return "", "", ""
	}
	if _, err := os.Stat(t.Worktree.Path); err == nil && t.Status != model.StatusMerged {
		dir, branch = t.Worktree.Path, t.Worktree.Branch
	}
	if s.Git != nil && !shell {
		var err error
		if diff, err = s.todoChanges(ctx, p, t); err != nil {
			slog.Warn("task chat diff", "todo", t.ID, "err", err)
		}
	}
	return dir, branch, diff
}

// runShellTurn runs sh, a "!" command, and saves the conversation with its
// result (unless a newer turn already has it) before the client hears it
// ended, so a reload has it. The channel closes when it has.
func runShellTurn(ctx context.Context, sh chatShell, history []agent.ChatMessage, running func(int), saveIfNewest func([]agent.ChatMessage)) <-chan struct{} {
	done := make(chan struct{})
	if running != nil {
		running(1)
	}
	go func() {
		defer close(done)
		if running != nil {
			defer running(-1)
		}
		turn, ok := sh.run(ctx, history)
		if !ok {
			return
		}
		saveIfNewest(turn)
		sh.finish(*turn[len(turn)-1].Shell)
	}()
	return done
}

// runClaudeTurn streams ct's reply to the client and saves the
// conversation: when the reply is done, or with what it said so far when
// the user stopped it. The channel closes when it has finished saving.
// suggestNext, if set, is given the saved conversation of a reply that is
// done, and what the reply did with its tools (see sendSuggestion).
func (s *Server) runClaudeTurn(ctx context.Context, c Caller, ct chatSetup, stopped *turnStop, send func(agent.ChatDelta), saveIfNewest func([]agent.ChatMessage), suggestNext func([]agent.ChatMessage, []string)) <-chan struct{} {
	history := ct.history
	if ct.general {
		ct.saveLogged(history)
	}
	done := make(chan struct{})
	// ended marks the turn over: once its reply is saved (before the client
	// hears it's done, so the user's other devices don't show it running
	// after it has finished), or when it ends without one.
	ended := func() {}
	if ct.running != nil {
		ct.running(1)
		ended = sync.OnceFunc(func() { ct.running(-1) })
	}
	go func() {
		defer close(done)
		defer ct.endReview()
		defer ended()
		if ct.general && !ct.forHub {
			s.generalTurn(c, 1)
			defer s.generalTurn(c, -1)
		}
		t := &claudeTurn{s: s, c: c, ct: ct, ended: ended, started: time.Now(), tools: map[string]string{}}
		err := ct.chatter.Stream(ctx, ct.dir, ct.prompt, func(d agent.ChatDelta) {
			if ctx.Err() != nil {
				return // cut short: the client has moved on
			}
			t.onDelta(&d)
			// Save before telling the client, so a reload right after sees it,
			// and so the cards of the tasks it made can note what's done with
			// them (see chatActionNote). A reply that failed after making a
			// task is kept too: the draft exists.
			if (d.Kind == "done" && (t.reply.Len() > 0 || t.kept())) || (d.Kind == "error" && t.kept()) {
				t.saveOnce()
			}
			send(d)
		})
		if stopped.stopped.Load() && !t.saved {
			// Stopped by the user: keep what it said so far, as the client
			// does, or (with nothing said) take the question back out. Text
			// the page hadn't shown yet isn't kept: the page took the
			// question back out, and its next turn's base must match. Tasks
			// and files made are kept all the same (the page reloads as
			// stale and shows them).
			switch {
			case t.kept() || (t.reply.Len() > 0 && !stopped.unseen.Load()):
				saveIfNewest(t.answered())
			case ct.general && len(history) > 0:
				saveIfNewest(history[:len(history)-1])
			}
			return
		}
		if err != nil && ctx.Err() == nil {
			slog.Warn("chat", "err", err)
			if t.kept() {
				t.saveOnce()
			}
			send(agent.ChatDelta{Kind: "error", Text: err.Error()})
		}
		if suggestNext != nil && t.saved && err == nil && ctx.Err() == nil {
			suggestNext(t.turn, t.done)
		}
		// A turn that ended without an answer (rather than being cut short)
		// isn't resumed: take its question back out, as the client does.
		if ct.general && !t.saved && ctx.Err() == nil && len(history) > 0 {
			ct.saveLogged(history[:len(history)-1])
		}
	}()
	return done
}

// saveLogged saves the conversation, logging a failure: the turn goes on.
func (ct chatSetup) saveLogged(history []agent.ChatMessage) {
	if err := ct.save(history); err != nil {
		slog.Error("save chat", "err", err)
	}
}

// claudeTurn is a Claude chat turn's reply as it streams (runClaudeTurn).
type claudeTurn struct {
	s       *Server
	c       Caller
	ct      chatSetup
	ended   func()    // marks the turn over (see runClaudeTurn)
	started time.Time // places the reply right after its question in a task's timeline

	reply strings.Builder
	usage *model.ChatUsage
	// The reply's tool calls (id → tool) and what the ones that worked
	// did (agent.ActionNote): saved messages keep only text, and the
	// suggestion mustn't ask for what was just done.
	tools map[string]string
	done  []string
	// The tasks the reply made (create_todo): saved with it, so the
	// chat shows their cards when it is loaded again.
	tasks []model.ChatTask
	// The files it showed (show_image, show_file): stored as uploads here, where
	// the conversation is kept, and saved with it.
	images []model.Attachment
	// The tool calls, as the chat shows them: saved with the reply.
	calls chatTools

	saved bool
	turn  []agent.ChatMessage // the conversation with its new reply, once saved
}

// onDelta takes in d, one piece of the reply. A file it shows is stored
// here and d changed to carry the upload instead.
func (t *claudeTurn) onDelta(d *agent.ChatDelta) {
	switch d.Kind {
	case "text":
		t.reply.WriteString(d.Text)
	case "usage":
		t.usage = d.Usage
	case "tool_use":
		if d.ID != "" {
			t.tools[d.ID] = d.Tool
		}
	}
	t.calls.add(*d, t.reply.Len())
	if d.Kind == "tool_result" && !d.IsError && d.Task != nil && d.Task.ID != "" {
		t.tasks = append(t.tasks, *d.Task)
	}
	if d.File != nil && !t.ct.forHub {
		// A runner running its hub's chat passes the file on: the hub keeps it.
		if a, err := t.s.as(t.c).saveFile(*d.File); err != nil {
			slog.Warn("chat file", "err", err)
		} else {
			t.images = append(t.images, a)
			d.Attachment = &a
		}
		d.File = nil
	}
	if d.Kind == "tool_result" && !d.IsError {
		if note := agent.ActionNote(t.tools[d.ID]); note != "" && !slices.Contains(t.done, note) {
			t.done = append(t.done, note)
		}
	}
}

// kept reports whether the reply made something that is kept even without
// text: tasks or files.
func (t *claudeTurn) kept() bool { return len(t.tasks) > 0 || len(t.images) > 0 }

// message is the reply so far, as it is saved.
func (t *claudeTurn) message() agent.ChatMessage {
	return agent.ChatMessage{Role: "assistant", Content: t.reply.String(), At: &t.started, Usage: t.usage, Tasks: t.tasks, Attachments: t.images, Tools: t.calls.saved()}
}

// answered is the conversation with the reply so far.
func (t *claudeTurn) answered() []agent.ChatMessage {
	h := t.ct.history
	return append(h[:len(h):len(h)], t.message())
}

// collectReply runs one chat turn of chatter in dir with prompt, with
// nobody watching it stream, and returns the whole reply as runClaudeTurn
// saves it: its text and usage, the tasks it made, the files it showed
// (stored as c's uploads) and its tool calls. An error the reply streams
// is returned as the error.
func (s *Server) collectReply(ctx context.Context, c Caller, chatter agent.Chatter, dir string, prompt []agent.ChatMessage) (agent.ChatMessage, error) {
	t := &claudeTurn{s: s, c: c, ended: func() {}, started: now(), tools: map[string]string{}}
	var failed error
	err := chatter.Stream(ctx, dir, prompt, func(d agent.ChatDelta) {
		if d.Kind == "error" {
			failed = errors.New(d.Text)
		}
		t.onDelta(&d)
	})
	if err == nil {
		err = failed
	}
	if err != nil {
		return agent.ChatMessage{}, err
	}
	return t.message(), nil
}

// emptyReply reports whether reply, as collectReply returns it, said and
// did nothing.
func emptyReply(reply agent.ChatMessage) bool {
	return strings.TrimSpace(reply.Content) == "" && len(reply.Tasks) == 0 && len(reply.Attachments) == 0 && len(reply.Tools) == 0
}

// saveOnce saves the conversation with the reply and marks the turn over,
// the first time it is called.
func (t *claudeTurn) saveOnce() {
	if t.saved {
		return
	}
	t.turn = t.answered()
	t.ct.saveLogged(t.turn)
	t.saved = true
	t.ended()
}

// chatTools collects a reply's tool calls as it streams, to save with it.
type chatTools struct {
	list    []model.ChatTool
	at      []time.Time // when each call began
	results map[string]bool
}

// Caps on what a saved tool call keeps: the chat sends its conversation
// back each turn, so a big file written or read mustn't ride along.
const (
	maxToolOutput = 4000     // bytes of a call's output, from its start
	maxToolString = 2000     // bytes of each string in its input
	maxToolInput  = 64 << 10 // bytes of its whole input, once cut: past it, none
)

// add takes in d, a delta of the reply, pos bytes of whose text came before it.
func (c *chatTools) add(d agent.ChatDelta, pos int) {
	switch d.Kind {
	case "tool_use":
		c.list = append(c.list, model.ChatTool{ID: d.ID, Tool: d.Tool, Input: agent.CapInput(d.Input, maxToolInput, maxToolString, "\n[…]"), Pos: pos})
		c.at = append(c.at, time.Now())
	case "tool_result":
		for i := range c.list {
			t := &c.list[i]
			if t.ID == "" || t.ID != d.ID || c.results[d.ID] {
				continue
			}
			if c.results == nil {
				c.results = map[string]bool{}
			}
			c.results[d.ID] = true
			t.Output, t.IsError = textutil.ClipNote(d.Text, maxToolOutput, "\n[…]"), d.IsError
			t.DurationMS = time.Since(c.at[i]).Milliseconds()
			break
		}
	}
}

// saved is the calls as saved: those without a result were cut off.
func (c *chatTools) saved() []model.ChatTool {
	if len(c.list) == 0 {
		return nil
	}
	out := slices.Clone(c.list)
	for i := range out {
		out[i].Cut = !c.results[out[i].ID]
	}
	return out
}

// suggestionTimeout gives up on a chat suggestion: by then the user is typing.
const suggestionTimeout = 45 * time.Second

// sendSuggestion guesses the user's next message after turn (done: what
// its reply did with its tools) and passes it to deliver, unless there is
// none.
func sendSuggestion(ctx context.Context, sv *service, turn []agent.ChatMessage, done []string, deliver func(string)) {
	ctx, cancel := context.WithTimeout(ctx, suggestionTimeout)
	defer cancel()
	if text := sv.suggest(ctx, turn, done); text != "" {
		deliver(text)
	}
}

// beginReview marks a todo in review as being reviewed by a chat turn, which
// locks its status. The returned func clears the mark unless a later review
// turn has taken it over.
func (s *Server) beginReview(sv *service, id string) (func(), error) {
	s.reviewMu.Lock()
	defer s.reviewMu.Unlock()
	if _, err := sv.data.UpdateTodo(id, func(t *model.Todo) error {
		if t.Status != model.StatusReview {
			return fmt.Errorf("only tasks in review can be reviewed")
		}
		t.Reviewing = true
		return nil
	}); err != nil {
		return nil, err
	}
	s.reviewGen++
	gen := s.reviewGen
	if s.reviews == nil {
		s.reviews = map[string]uint64{}
	}
	s.reviews[id] = gen
	return func() {
		s.reviewMu.Lock()
		defer s.reviewMu.Unlock()
		if s.reviews[id] != gen {
			return
		}
		delete(s.reviews, id)
		if _, err := sv.data.UpdateTodo(id, func(t *model.Todo) error { t.Reviewing = false; return nil }); err != nil && !errors.Is(err, store.ErrNotFound) {
			slog.Warn("end review", "todo", id, "err", err)
		}
	}, nil
}

// chatApprovalTimeout denies a chat tool call nobody answered.
const chatApprovalTimeout = 5 * time.Minute

// chatApprovals asks the chat client to approve tool calls and waits for
// the answer, one connection's worth.
type chatApprovals struct {
	send    func(agent.ChatDelta)
	timeout time.Duration

	mu      sync.Mutex
	pending map[string]chan perm.Answer
}

// forTurn returns the approver for one turn: requests are denied when the
// turn ends (a new message, or the client disconnects) as well as when
// Claude's own request is cancelled.
func (a *chatApprovals) forTurn(turn context.Context) perm.AskFunc {
	return a.forTurnSending(turn, a.send)
}

// forTurnSending is forTurn, sending the turn's requests (and how they
// were decided) with send.
func (a *chatApprovals) forTurnSending(turn context.Context, send func(agent.ChatDelta)) perm.AskFunc {
	return func(ctx context.Context, tool string, input json.RawMessage) perm.Answer {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		defer context.AfterFunc(turn, cancel)()
		return a.ask(ctx, tool, input, send)
	}
}

func (a *chatApprovals) ask(ctx context.Context, tool string, input json.RawMessage, send func(agent.ChatDelta)) perm.Answer {
	id := store.NewID()
	ch := make(chan perm.Answer, 1)
	a.mu.Lock()
	if a.pending == nil {
		a.pending = map[string]chan perm.Answer{}
	}
	a.pending[id] = ch
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.pending, id)
		a.mu.Unlock()
	}()

	send(agent.ChatDelta{Kind: "permission", ID: id, Tool: tool, Input: input})
	timer := time.NewTimer(a.timeout)
	defer timer.Stop()
	decided := func(d string) { send(agent.ChatDelta{Kind: "permission_decided", ID: id, Text: d}) }
	select {
	case ans := <-ch:
		if ans.Allow {
			decided("allow")
			return perm.Answer{Allow: true, Answers: ans.Answers}
		}
		decided("deny")
		return perm.Answer{Message: "The user denied this action."}
	case <-timer.C:
		decided("timeout")
		return perm.Answer{Message: "Nobody answered the permission request in time."}
	case <-ctx.Done():
		decided("deny")
		return perm.Answer{Message: "The request was cancelled."}
	}
}

// answer answers request id with ans, and reports whether id was waiting.
func (a *chatApprovals) answer(id string, ans perm.Answer) bool {
	a.mu.Lock()
	ch, ok := a.pending[id]
	delete(a.pending, id)
	a.mu.Unlock()
	if ok {
		ch <- ans
	}
	return ok
}

// chatAttachments replaces the attachments the client sent with this
// server's own records, so paths always come from the upload directory.
// Uploads that no longer exist are dropped.
func (sv *service) chatAttachments(history []agent.ChatMessage) []agent.ChatMessage {
	out := append([]agent.ChatMessage(nil), history...)
	for i, m := range out {
		if len(m.Attachments) == 0 {
			continue
		}
		var atts []model.Attachment
		for _, a := range m.Attachments {
			if found, err := sv.findUpload(a.ID); err == nil {
				atts = append(atts, found)
			}
		}
		out[i].Attachments = atts
	}
	return out
}

// saveFile stores f, a file the chat showed (show_image, show_file), as an
// upload of the caller's org, for its reply to show: any kind uploads take,
// holding what its name says (mcptools.CheckFile). On a hub, f came from a
// runner, so it is checked again here.
func (sv *service) saveFile(f mcptools.File) (model.Attachment, error) {
	name := cleanUploadName(f.Name, f.Type)
	typ, err := mcptools.CheckFile(name, f.Data)
	if err != nil {
		return model.Attachment{}, err
	}
	if want, _ := uploadType(name); typ != want || len(f.Data) > maxUpload {
		return model.Attachment{}, fmt.Errorf("not a file Dash shows: %s", f.Name)
	}
	return sv.saveUpload(name, typ, bytes.NewReader(f.Data))
}

// authored sets who wrote each user message of msgs, a conversation the
// client sent in full: messages it already had (prev, as saved) keep their
// author, and new questions are user's. Claude's answers have none, and
// keep the tool calls saved with them (the client leaves them out).
func authored(prev, msgs []agent.ChatMessage, user int64) []agent.ChatMessage {
	out := append([]agent.ChatMessage(nil), msgs...)
	for i := range out {
		same := i < len(prev) && prev[i].Role == out[i].Role && prev[i].Content == out[i].Content
		if same && out[i].Tools == nil {
			out[i].Tools = prev[i].Tools
		}
		switch {
		case out[i].Role != "user":
			out[i].CreatedBy = 0
		case same:
			out[i].CreatedBy = prev[i].CreatedBy
		default:
			out[i].CreatedBy = user
		}
	}
	return out
}

// withAttachments tells Claude where each message's attached files are.
func withAttachments(history []agent.ChatMessage) []agent.ChatMessage {
	out := append([]agent.ChatMessage(nil), history...)
	for i, m := range out {
		switch {
		case len(m.Attachments) == 0:
		case m.Role == "assistant": // the files Claude showed (show_image, show_file)
			names := make([]string, len(m.Attachments))
			for j, a := range m.Attachments {
				names[j] = a.Name
			}
			out[i].Content = strings.TrimSpace(m.Content + "\n\n[Shown to the user: " + strings.Join(names, ", ") + "]")
		default:
			out[i].Content = strings.TrimSpace(m.Content + "\n\n" + agent.AttachmentList(m.Attachments))
		}
	}
	return out
}

// withRunnerChanges adds, on a runner, the changes its copy of a hub's task
// has made (diff, on branch when Claude runs in its worktree) to the
// conversation the hub sent, which already says what the task is.
func withRunnerChanges(branch, diff string, history []agent.ChatMessage) []agent.ChatMessage {
	if len(history) == 0 || diff == "" {
		return history
	}
	out := append([]agent.ChatMessage(nil), history...)
	out[0].Content = changesBlock(branch, diff) + "\n" + out[0].Content
	return out
}

// diffTruncated is added to a diff cut short for a chat or the browser.
const diffTruncated = "\n[diff truncated]"

// changesBlock tells Claude the changes a task has made (diff, clipped to
// maxChatDiff), and, when branch isn't "", that the files it can read are
// that worktree's.
func changesBlock(branch, diff string) string {
	var b strings.Builder
	if branch != "" {
		fmt.Fprintf(&b, "<worktree branch=%q>The files you can read are this worktree's, with the changes below applied.</worktree>\n", branch)
	}
	fmt.Fprintf(&b, "<changes>\n%s\n</changes>\n", textutil.ClipNote(diff, maxChatDiff, diffTruncated))
	return b.String()
}

// maxChatFrame caps a chat client's message, the whole conversation with
// the new question, which caps how long a conversation can grow.
const maxChatFrame = 8 << 20

// maxChatDiff caps the patch given to the todo chat each turn.
const maxChatDiff = 200_000

// withTryContext puts note (TryInstructions, or "") before the newest
// question, so it describes the session as it is now.
func withTryContext(note string, history []agent.ChatMessage) []agent.ChatMessage {
	if note == "" || len(history) == 0 {
		return history
	}
	out := append([]agent.ChatMessage(nil), history...)
	out[len(out)-1].Content = note + out[len(out)-1].Content
	return out
}

// withTodoContext tells Claude which todo the conversation is about by
// prefixing the first message. The todo is read fresh every turn, so edits
// to its instructions are seen; the saved history stays as the user typed it.
// diff is the patch the todo has made so far, if any.
func withTodoContext(t model.Todo, diff string, history []agent.ChatMessage) []agent.ChatMessage {
	if len(history) == 0 {
		return history
	}
	var b strings.Builder
	b.WriteString("This conversation is about a task that Claude Code carries out on its own in a git worktree of the project. ")
	if t.Status == model.StatusDraft {
		b.WriteString("It is still a draft, so help me refine its instructions into a clear, complete prompt for Claude Code. ")
	}
	fmt.Fprintf(&b, "\n\n<task status=%q>\n<title>%s</title>\n<instructions>\n%s\n</instructions>\n", t.Status, t.Title, t.Prompt)
	for _, f := range t.Feedback {
		fmt.Fprintf(&b, "<review_note>\n%s\n</review_note>\n", f)
	}
	if t.Error != "" {
		fmt.Fprintf(&b, "<error>%s</error>\n", t.Error)
	}
	if t.Summary != "" {
		fmt.Fprintf(&b, "<summary>%s</summary>\n", t.Summary)
	}
	if diff != "" {
		branch := ""
		if t.Worktree != nil && t.Status != model.StatusMerged {
			branch = t.Worktree.Branch
		}
		b.WriteString(changesBlock(branch, diff))
	}
	b.WriteString("</task>\n\n")
	out := append([]agent.ChatMessage(nil), history...)
	out[0].Content = b.String() + out[0].Content
	return out
}

// procWS attaches xterm.js to a process.
//
//	server → binary frames: raw terminal output (scrollback first)
//	server → text frame {"type":"exit","code":N} when the process ends
//	client → {"type":"input","data":"…"} | {"type":"resize","cols":N,"rows":N}
func (s *Server) procWS(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	if _, err := sv.process(r.PathValue("procid")); err != nil {
		writeErr(w, err)
		return
	}
	sess, err := s.Procs.Attach(r.PathValue("procid"))
	if err != nil {
		writeErr(w, err)
		return
	}
	s.terminalWS(w, r, sess, nil)
}

// previewTerminalWS handles GET /ws/todos/{tid}/preview: it attaches to the
// task's terminal preview, with procWS's protocol. Typing keeps the preview
// from being stopped as idle. A runner's task is reached the same way under
// /peer/{runner}/; a hub's task's, here (previewTerminalOnRunner).
func (s *Server) previewTerminalWS(w http.ResponseWriter, r *http.Request) {
	if s.hub() {
		s.previewTerminalOnRunner(w, r)
		return
	}
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	if s.Previews == nil {
		writeErr(w, preview.ErrNotFound)
		return
	}
	tid := r.PathValue("tid")
	if _, err := sv.data.GetTodo(tid); err != nil {
		writeErr(w, preview.ErrNotFound)
		return
	}
	sess, touch, err := s.Previews.Terminal(tid)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.terminalWS(w, r, sess, touch)
}

// terminalWS streams sess to xterm.js over a WebSocket (see procWS);
// onInput, if set, is called on every keystroke.
func (s *Server) terminalWS(w http.ResponseWriter, r *http.Request, sess *runner.Session, onInput func()) {
	conn, err := hub.Upgrader.Upgrade(w, r, nil)
	if err != nil {
		sess.Detach()
		return
	}
	defer conn.Close()
	defer sess.Detach()

	go func() {
		for {
			var msg struct {
				Type string `json:"type"`
				Data string `json:"data"`
				Cols uint16 `json:"cols"`
				Rows uint16 `json:"rows"`
			}
			if err := conn.ReadJSON(&msg); err != nil {
				sess.Detach() // unblocks the writer below
				return
			}
			switch msg.Type {
			case "input":
				if onInput != nil {
					onInput()
				}
				_ = sess.Write([]byte(msg.Data))
			case "resize":
				_ = sess.Resize(msg.Cols, msg.Rows)
			}
		}
	}()

	write := func(typ int, b []byte) error {
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteMessage(typ, b)
	}
	if len(sess.Scrollback) > 0 {
		if err := write(websocket.BinaryMessage, sess.Scrollback); err != nil {
			return
		}
	}
	for chunk := range sess.Output {
		if err := write(websocket.BinaryMessage, chunk); err != nil {
			return
		}
	}
	// Output closed: either the process exited or the client went away.
	if p, err := s.Procs.Get(sess.Info.ID); err == nil && !p.Running && p.ExitCode != nil {
		b, _ := json.Marshal(map[string]any{"type": "exit", "code": *p.ExitCode})
		_ = write(websocket.TextMessage, b)
	}
}
