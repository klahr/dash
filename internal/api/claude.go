package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/klahr/dash/internal/agent"
	"github.com/klahr/dash/internal/auth"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/tunnel"
)

// Where Claude runs for the general chat and the short calls (titles,
// summaries, cleaning up instructions, splitting a large task).
//
// The hub never runs Claude itself: each of those runs
// on a runner of the user who asked, with that runner's `claude` login, so
// it is billed to them. The hub picks only runners the caller registered,
// in the org they work in; the runner checks the user it is told (see
// tunnel.UserHeader) against the one it was registered by. With none of
// theirs online, a title falls back to the start of the instructions, a
// summary to the first sentence of Claude's report, and the chat and the
// clean-up say so.

// SmallClaude is Claude's short calls on this computer (an agent.Titler).
type SmallClaude interface {
	Title(ctx context.Context, prompt string) (string, error)
	Summary(ctx context.Context, report string) (string, error)
	Refine(ctx context.Context, prompt string) (string, error)
	Split(ctx context.Context, prompt string) ([]agent.Part, error)
	Suggest(ctx context.Context, transcript string) (string, error)
	// Plan runs one round of the interview of a plan of kind
	// (model.PlanKinds; agent.PlanInputWith in, the interviewer's JSON out).
	Plan(ctx context.Context, kind, input string) (string, error)
	// Speak summarises text of kind (agent.SpeakKinds) to be read aloud.
	Speak(ctx context.Context, kind, text string) (string, error)
}

// errNoClaudeRunner is why the hub can't run something on the caller's runner.
var errNoClaudeRunner = errors.New("no runner of yours is online: this hub runs Claude only on its users' own runners. " +
	"Start `dash runner` on your computer (account menu → Runners → Add a runner)")

// claudeRunners are c's own runners in c's org, by name: those the hub may
// run c's chat and short calls on.
func (s *Server) claudeRunners(c Caller) []tunnel.Runner {
	fl := s.fleet()
	if fl == nil {
		return nil
	}
	return ownRunners(fl.List(), c)
}

// ownRunners are those of all that are c's own, in c's org.
func ownRunners(all []tunnel.Runner, c Caller) []tunnel.Runner {
	if c.User == 0 {
		return nil
	}
	var out []tunnel.Runner
	for _, r := range all {
		if ownedBy(r, c) && r.OrgID() == c.Org {
			out = append(out, r)
		}
	}
	return out
}

// claudeRunner picks c's runner to run Claude on: want if it is one of
// c's (and online), else the first of c's that is online.
func (s *Server) claudeRunner(c Caller, want string) (tunnel.Runner, error) {
	rs := s.claudeRunners(c)
	if want != "" {
		i := slices.IndexFunc(rs, func(r tunnel.Runner) bool { return r.ID == want })
		if i < 0 {
			return tunnel.Runner{}, fmt.Errorf("%w: that runner isn't yours", errBadRequest)
		}
		if !rs[i].Online {
			return tunnel.Runner{}, fmt.Errorf("your runner %s is offline: start it, or pick another", rs[i].Name)
		}
		return rs[i], nil
	}
	for _, r := range rs {
		if r.Online {
			return r, nil
		}
	}
	return tunnel.Runner{}, errNoClaudeRunner
}

// smallCallJSON runs one of Claude's short calls (kind: title, summary,
// refine, suggest, split or speak-…) for sv's caller on their runner, and
// decodes its answer into out. It returns the runner's name.
func (sv *service) smallCallJSON(ctx context.Context, kind, text string, out any) (string, error) {
	r, err := sv.s.claudeRunner(sv.c, "")
	if err != nil {
		return "", err
	}
	return r.Name, sv.s.callOn(ctx, sv.c.User, r, 0, http.MethodPost, "/api/hub/claude/"+kind, map[string]string{"text": text}, out)
}

// smallCall runs one of Claude's short calls that answers with text (see
// smallCallJSON) for sv's caller on their runner.
func (sv *service) smallCall(ctx context.Context, kind, text string) (string, error) {
	var out struct {
		Text string `json:"text"`
	}
	runner, err := sv.smallCallJSON(ctx, kind, text, &out)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(out.Text) == "" {
		return "", fmt.Errorf("%s answered nothing", runner)
	}
	return out.Text, nil
}

// smallOrLocal runs a short call of kind on text: on the hub, on the
// caller's runner (smallCall); elsewhere with local, or fails with missing
// when local is nil (this Dash has no such call).
func (sv *service) smallOrLocal(ctx context.Context, kind, text string, local func() (string, error), missing error) (string, error) {
	if sv.s.hub() {
		return sv.smallCall(ctx, kind, text)
	}
	if local == nil {
		return "", missing
	}
	return local()
}

// title names a task: here, on the caller's runner, or from the
// instructions' first line when neither can.
func (sv *service) title(ctx context.Context, prompt string) string {
	var local func() (string, error)
	if sv.s.Titler != nil {
		local = func() (string, error) { return sv.s.Titler.Title(ctx, prompt) }
	}
	title, err := sv.smallOrLocal(ctx, "title", prompt, local, errNoTitler)
	if err != nil {
		slog.Debug("auto title", "err", err)
		return plainTitle(prompt)
	}
	return title
}

// maxPlainTitle is how long a title made from the instructions may be, in runes.
const maxPlainTitle = 60

// plainTitle is a title without Claude: the instructions' first non-empty
// line, without Markdown heading or list marks, cut at a word.
func plainTitle(prompt string) string {
	var line string
	for l := range strings.SplitSeq(prompt, "\n") {
		if l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "#>*-+ ")); l != "" {
			line = l
			break
		}
	}
	line = strings.Join(strings.Fields(line), " ")
	if r := []rune(line); len(r) > maxPlainTitle {
		cut := string(r[:maxPlainTitle])
		if i := strings.LastIndexByte(cut, ' '); i > maxPlainTitle/2 {
			cut = cut[:i]
		}
		line = strings.TrimRight(cut, " ,.;:") + "…"
	}
	return line
}

// refine cleans up instructions here or on the caller's runner.
func (sv *service) refine(ctx context.Context, prompt string) (string, error) {
	var local func() (string, error)
	if sv.s.Refiner != nil {
		local = func() (string, error) { return sv.s.Refiner.Refine(ctx, prompt) }
	}
	return sv.smallOrLocal(ctx, "refine", prompt, local, errNoRefiner)
}

var (
	errNoTitler    = errors.New("naming tasks is not available")
	errNoRefiner   = errors.New("cleaning up instructions is not available")
	errNoSuggester = errors.New("chat suggestions are not available")
)

// suggest guesses the user's next message after a chat turn (turn: the
// conversation with its new reply; done: what the reply did with its tools,
// see agent.ActionNote), here or on the caller's runner, for the composer's
// placeholder. "" when no reply clearly fits, or no runner of theirs is
// online, or the call fails: the composer keeps its usual one.
func (sv *service) suggest(ctx context.Context, turn []agent.ChatMessage, done []string) string {
	transcript := agent.SuggestTranscript(turn, done...)
	if transcript == "" {
		return ""
	}
	var local func() (string, error)
	if sv.s.Small != nil {
		local = func() (string, error) { return sv.s.Small.Suggest(ctx, transcript) }
	}
	out, err := sv.smallOrLocal(ctx, "suggest", transcript, local, errNoSuggester)
	if err != nil {
		slog.Debug("chat suggestion", "err", err)
		return ""
	}
	return agent.FitSuggestion(agent.CleanSuggestion(out), turn, done)
}

// split proposes how to break a large task into todos, here or on the
// caller's runner.
func (sv *service) split(ctx context.Context, prompt string) ([]agent.Part, error) {
	if !sv.s.hub() {
		if sv.s.Splitter == nil {
			return nil, errNoSplitter
		}
		return sv.s.Splitter.Split(ctx, prompt)
	}
	var out struct {
		Parts []agent.Part `json:"parts"`
	}
	runner, err := sv.smallCallJSON(ctx, "split", prompt, &out)
	if err != nil {
		return nil, err
	}
	return checkParts(out.Parts, runner)
}

// checkParts keeps a runner's proposal within what Split makes: parts with
// instructions, at most agent.MaxParts, each after earlier ones only.
func checkParts(parts []agent.Part, from string) ([]agent.Part, error) {
	var out []agent.Part
	for _, p := range parts {
		p.Title, p.Prompt = strings.TrimSpace(p.Title), strings.TrimSpace(p.Prompt)
		if p.Prompt == "" || len(out) == agent.MaxParts {
			continue
		}
		after := p.After
		p.After = nil
		for _, i := range after {
			if i >= 0 && i < len(out) && !slices.Contains(p.After, i) {
				p.After = append(p.After, i)
			}
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s proposed no tasks", from)
	}
	return out, nil
}

var errNoSplitter = errors.New("splitting a task is not available")

// claudeUnavailable reports whether err says Claude can't be asked here
// now: this Dash has no Claude for the call, or the caller has no runner
// online (or one too old for it).
func claudeUnavailable(err error) bool {
	return errors.Is(err, errNoRefiner) || errors.Is(err, errNoSplitter) || errors.Is(err, errNoPlanner) || errors.Is(err, errNoGrouper) ||
		errors.Is(err, errNoClaudeRunner) || runnerGone(err) || errors.Is(err, errNoRunnerOnline) || errors.Is(err, errOldRunner)
}

// writeClaudeErr answers a failed call to Claude: 503 when Claude isn't
// available (claudeUnavailable), else as writeErr does.
func writeClaudeErr(w http.ResponseWriter, err error) {
	if claudeUnavailable(err) {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeErr(w, err)
}

// claudeInfo handles GET /api/claude: where the caller's chat runs, for the
// chat's header. local: this Dash runs it; else on one of runners. With
// ?project=<id>, runners are only those that may run that project's chat
// (projectChatRunners), for the project chat's runner menu.
func (s *Server) claudeInfo(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	rs := s.claudeRunners(sv.c)
	if id := r.URL.Query().Get("project"); id != "" {
		p, err := sv.data.GetProject(id)
		if err != nil {
			writeErr(w, err)
			return
		}
		rs = projectChatRunners(rs, p)
	}
	type runner struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Online bool   `json:"online"`
	}
	out := struct {
		Local   bool     `json:"local"`
		Runners []runner `json:"runners"`
		// Commands: project and task chats run "!" commands (here, or on
		// one of the caller's runners).
		Commands bool `json:"commands"`
	}{Local: !s.hub(), Runners: []runner{}, Commands: s.chatCommands()}
	for _, x := range rs {
		out.Runners = append(out.Runners, runner{ID: x.ID, Name: x.Name, Online: x.Online})
		if x.Reported != nil && x.Reported.ChatCommands {
			out.Commands = true
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// projectChatOnRunner reports whether a project's chat runs on one of the
// caller's runners rather than here: on the hub, which doesn't run Claude,
// whatever the project; a runner runs the chats it is asked for itself.
func (s *Server) projectChatOnRunner() bool { return s.hub() }

// projectChatRunner picks c's runner to run p's chat on (see
// pickProjectChatRunner).
func (s *Server) projectChatRunner(c Caller, p model.Project, want string) (tunnel.Runner, error) {
	return pickProjectChatRunner(s.claudeRunners(c), p, want)
}

// projectChatRunners are those of rs (the caller's own runners, see
// claudeRunners) that may run p's chat: those p is linked to, which have a
// clone of it. The chat runs on Claude Code whatever agent p's tasks run
// on, so it needs a runner with Claude Code's label
// (model.Project.OnDefaultAgent).
func projectChatRunners(rs []tunnel.Runner, p model.Project) []tunnel.Runner {
	p = p.OnDefaultAgent()
	var linked []tunnel.Runner
	for _, r := range rs {
		if r.Serves(p) {
			linked = append(linked, r)
		}
	}
	return linked
}

// pickProjectChatRunner picks of rs (the caller's own runners) the one to
// run p's chat on: want (the chat's runner menu) if it is one of those
// that may (projectChatRunners) and online, else the first of those
// online. A want that is offline, someone else's or not linked to p is
// passed over, not refused: the turn runs where it would without it, and
// never on a runner outside p.
func pickProjectChatRunner(rs []tunnel.Runner, p model.Project, want string) (tunnel.Runner, error) {
	linked := projectChatRunners(rs, p)
	if len(linked) == 0 {
		return tunnel.Runner{}, fmt.Errorf("no runner of yours works on %s: this hub runs Claude only on its users' own runners. "+
			"Give one of yours the labels it runs on (%s) in Runners, or change them in Project settings → Agent & runners", p.Name, strings.Join(p.RunnerLabels(), ", "))
	}
	if want != "" {
		if i := slices.IndexFunc(linked, func(r tunnel.Runner) bool { return r.ID == want && r.Online }); i >= 0 {
			return linked[i], nil
		}
	}
	for _, r := range linked {
		if r.Online {
			return r, nil
		}
	}
	return tunnel.Runner{}, fmt.Errorf("your runner %s is offline: start it to chat about %s", linked[0].Name, p.Name)
}

// cloneForChat makes sure runner x has its clone of p before a chat about
// p (or a goal's coordinator) is sent to it: a runner clones a hub's
// project the first time it gets work for it, and one whose clone failed
// would otherwise refuse the chat with "no clone of that project". Its
// error is the real cause, the clone's git error included.
func (sv *service) cloneForChat(ctx context.Context, x tunnel.Runner, p model.Project) error {
	if sv.s.Dispatch == nil {
		return nil
	}
	if _, err := sv.linkOn(ctx, x, p); err != nil {
		if errors.Is(err, errNoRunnerOnline) {
			return fmt.Errorf("your runner %s is offline: start it to chat about %s", x.Name, p.Name)
		}
		return fmt.Errorf("%s couldn't clone %s: %w", x.Name, p.Name, err)
	}
	return nil
}

// todoChatOnRunner reports whether t's chat runs on one of the caller's
// runners rather than here: as p's chat does, and for a task that ran on a
// runner, whose worktree is there.
func (s *Server) todoChatOnRunner(p model.Project, t model.Todo) bool {
	return s.projectChatOnRunner() || t.OnRunner()
}

// todoChatRunner picks c's runner to run t's chat on: the one that ran t if
// it is c's and online, else as for p's chat (in its clone, without t's
// worktree).
func (s *Server) todoChatRunner(c Caller, p model.Project, t model.Todo, want string) (tunnel.Runner, error) {
	if t.OnRunner() {
		for _, r := range s.claudeRunners(c) {
			if r.ID == t.Runner && r.Online {
				return r, nil
			}
		}
	}
	return s.projectChatRunner(c, p, want)
}

// validChatMode reports whether m is a project chat permission mode.
func validChatMode(m string) bool {
	return m == "" || m == model.ChatModeAuto || m == model.ChatModeAcceptEdits
}

// ---- a runner's side: Claude for its owner, asked by the hub ----

// forOwner reports whether r, from the hub, is made for the user who
// registered this runner. A runner registered with an older hub doesn't
// know its owner and takes the hub's word (the hub sends only the
// owner's).
func (s *Server) forOwner(r *http.Request) error { return s.onlyForOwner(r, "runs Claude") }

// onlyForOwner is forOwner for something else this runner does only for
// its owner (does: "runs Claude", "lists its repositories", …).
func (s *Server) onlyForOwner(r *http.Request, does string) error {
	if !auth.FromHub(r.Context()) {
		return errors.New("only this runner's hub asks it")
	}
	uid, err := strconv.ParseInt(r.Header.Get(tunnel.UserHeader), 10, 64)
	if err != nil || uid == 0 {
		return fmt.Errorf("this runner %s only for its owner, and the hub didn't say whom this is for", does)
	}
	if s.HubUser != 0 && uid != s.HubUser {
		slog.Warn("runner: refused a request for another user", "does", does, "user", uid, "owner", s.HubUser)
		return fmt.Errorf("this runner %s only for the user who registered it", does)
	}
	return nil
}

// hubUser is the hub's user a request from the hub is made for (0 if it
// doesn't say): after forOwner, this runner's owner.
func hubUser(r *http.Request) int64 {
	uid, _ := strconv.ParseInt(r.Header.Get(tunnel.UserHeader), 10, 64)
	return uid
}

// hubClaude handles POST /api/hub/claude/{kind}: one of Claude's short
// calls for this runner's owner, {"text"} in and out ({"parts"} out for a
// split). A plan's interview round is one
// too: the hub keeps the plan and reads the reply.
func (s *Server) hubClaude(w http.ResponseWriter, r *http.Request) {
	if forbid(w, s.forOwner(r)) {
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if s.Small == nil {
		writeError(w, http.StatusServiceUnavailable, "this runner doesn't run Claude's short calls")
		return
	}
	if r.PathValue("kind") == "split" {
		parts, err := s.Small.Split(r.Context(), req.Text)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"parts": parts})
		return
	}
	var call func(context.Context, string) (string, error)
	switch r.PathValue("kind") {
	case "title":
		call = s.Small.Title
	case "summary":
		call = s.Small.Summary
	case "refine":
		call = s.Small.Refine
	case "suggest":
		call = s.Small.Suggest
	case "group":
		g, ok := s.Small.(grouper)
		if !ok {
			writeError(w, http.StatusNotFound, "no such call")
			return
		}
		call = g.Group
	case "plan": // a project's, as before kinds
		call = func(ctx context.Context, in string) (string, error) { return s.Small.Plan(ctx, model.PlanProject, in) }
	default:
		// plan-<kind>: another kind of plan's round.
		if kind, ok := strings.CutPrefix(r.PathValue("kind"), "plan-"); ok && model.PlanKinds[kind].ID != "" {
			call = func(ctx context.Context, in string) (string, error) { return s.Small.Plan(ctx, kind, in) }
			break
		}
		// speak-<kind>: a spoken summary (speech.go).
		if kind, ok := strings.CutPrefix(r.PathValue("kind"), "speak-"); ok && slices.Contains(agent.SpeakKinds, kind) {
			call = func(ctx context.Context, in string) (string, error) { return s.Small.Speak(ctx, kind, in) }
			break
		}
		writeError(w, http.StatusNotFound, "no such call")
		return
	}
	out, err := call(r.Context(), req.Text)
	if err != nil {
		writeErr(w, err)
		return
	}
	// A suggestion may be "": nothing to suggest.
	writeJSON(w, http.StatusOK, map[string]string{"text": out})
}

// ---- the general chat on the caller's runner ----

// chatRelay is the runner's chat socket of the turn a hub's chat connection
// is running, for the browser's answers to its permission requests.
type chatRelay struct {
	mu   sync.Mutex
	conn *websocket.Conn
}

func (c *chatRelay) set(conn *websocket.Conn) {
	c.mu.Lock()
	c.conn = conn
	c.mu.Unlock()
}

// send passes v on to the runner, if a turn is running there.
func (c *chatRelay) send(v any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn != nil {
		_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		_ = c.conn.WriteJSON(v)
	}
}

// runnerChat runs chat turns on runner, a runner of user's, through its
// /ws/chat: the hub keeps the conversation, the runner runs `claude`. With
// project (the hub's id), in the runner's clone of that project, with mode
// as its permission mode, and with todo as well (the hub's id) in its
// worktree of that task if it has one; else the general chat, in a scratch
// directory.
type runnerChat struct {
	fleet   *tunnel.Hub
	runner  tunnel.Runner
	user    int64
	relay   *chatRelay
	project string
	todo    string
	mode    string
	goal    string // the hub's goal whose coordinator the turn is (in project)
}

func (c runnerChat) Stream(ctx context.Context, _ string, history []agent.ChatMessage, emit func(agent.ChatDelta)) error {
	emit(agent.ChatDelta{Kind: "runner", Text: c.runner.Name})
	// The conversation's files, which the runner reads its own copies of
	// (chatfiles.go): those of earlier questions too, in case it has
	// cleaned them up since.
	if err := c.sendFiles(ctx, history); err != nil {
		return err
	}
	conn, err := c.fleet.DialWS(tunnel.WithUser(ctx, c.user), c.runner.ID, "/ws/chat")
	if err != nil {
		return err
	}
	defer conn.Close()
	c.relay.set(conn)
	defer c.relay.set(nil)
	// Ending the turn here (a new message, the browser leaving) closes the
	// runner's socket, which ends its turn and denies what waits for approval.
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	_ = conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
	req := map[string]any{"type": "send", "messages": history}
	if c.project != "" {
		req["project"], req["mode"], req["hub"] = c.project, c.mode, true
	}
	if c.todo != "" {
		req["todo"] = c.todo
	}
	if c.goal != "" {
		req["goal"] = c.goal
	}
	if err := conn.WriteJSON(req); err != nil {
		return fmt.Errorf("%s: %w", c.runner.Name, err)
	}
	for {
		var d agent.ChatDelta
		if err := conn.ReadJSON(&d); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("lost the connection to %s", c.runner.Name)
		}
		if d.Kind == "cwd" {
			d.Text += " on " + c.runner.Name
		}
		emit(d)
		if d.Kind == "done" || d.Kind == "error" {
			return nil
		}
	}
}

// sendFiles makes sure c's runner has the files of history's questions
// (see sendChatFiles).
func (c runnerChat) sendFiles(ctx context.Context, history []agent.ChatMessage) error {
	return sendChatFiles(ctx, c.fleet, c.runner, c.user, chatFilesOf(history))
}

// chatScratch is the directory the general chat runs in on a runner, for
// its owner asking through the hub: none of the runner's projects.
func (s *Server) chatScratch() (string, error) {
	dir := s.ChatDir
	if dir == "" {
		dir = os.TempDir()
	}
	return dir, os.MkdirAll(dir, 0o700)
}
