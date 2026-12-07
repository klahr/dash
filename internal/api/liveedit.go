package api

// Live edits in a running preview (internal/liveedit): in the preview's
// bar the user asks for a small change ("make this green", with a drawing),
// a short Claude Code run makes it in the worktree the preview serves from,
// and the dev server's hot reload shows it within seconds. Each run can be
// undone; the changes can be discarded, or committed:
//
//   - a commit preview's (History, Run) become a new task in Review, whose
//     branch is the changes rebased onto the default branch's tip (on the
//     runner, in its clone: model.Todo.LiveCommit), its prompt holding the
//     requests, the drawings and the diff. A conflicting rebase still makes
//     the task, with the conflict in it, for Review to show.
//   - a task preview's are committed to the task's branch.
//
// Routes. The UI's, on the hub (or a Dash without runners, for tasks):
//
//	GET  /api/projects/{pid}/try/live          the commit preview's edits
//	GET  /api/projects/{pid}/try/live/diff
//	POST /api/projects/{pid}/try/live/{op}     ask, cancel, undo, discard, restart, commit
//	GET  /api/todos/{tid}/live                 a task preview's, likewise
//	GET  /api/todos/{tid}/live/diff
//	POST /api/todos/{tid}/live/{op}
//
// On a hub they go to the runner the preview runs on: the commit preview's
// at /api/hub/projects/{hpid}/try/live…, a task's at /api/todos/{remote id}/live….
//
// Who may: the hub lets only a person who can create tasks in the project
// (a member with access to it, not a planner, the board not read-only, a
// token with the write scope) start one, on their own runner only (a run is
// Claude on its owner's login, as a terminal is); the runner checks again
// that the request is its hub's, for its owner (hubCheck), about a project
// linked to it, and runs Claude only in that preview's worktree, which it
// looks up itself: never a path from the request. The run is unattended, with
// the file tools confined to the worktree and no shell.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/klahr/dash/internal/agent"
	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/liveedit"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/preview"
	"github.com/klahr/dash/internal/scan"
	"github.com/klahr/dash/internal/textutil"
	"github.com/klahr/dash/internal/tunnel"
)

func (s *Server) liveRoutes(mux routeMux) {
	mux.HandleFunc("GET /api/projects/{pid}/try/live", s.tryLive)
	mux.HandleFunc("GET /api/projects/{pid}/try/live/diff", s.tryLive)
	mux.HandleFunc("POST /api/projects/{pid}/try/live/{op}", s.tryLive)
	mux.HandleFunc("GET /api/todos/{tid}/live", s.todoLive)
	mux.HandleFunc("GET /api/todos/{tid}/live/diff", s.todoLive)
	mux.HandleFunc("POST /api/todos/{tid}/live/{op}", s.todoLive)
	// A runner's side of a commit preview: only its hub asks.
	mux.HandleFunc("GET /api/hub/projects/{hpid}/try/live", s.hubTryLive)
	mux.HandleFunc("GET /api/hub/projects/{hpid}/try/live/diff", s.hubTryLive)
	mux.HandleFunc("POST /api/hub/projects/{hpid}/try/live/{op}", s.hubTryLive)
}

// TryLiveKey is the live-edit session key of the commit preview of the
// hub's project hpid, on its runner.
func TryLiveKey(hpid string) string { return "try-" + hpid }

func todoLiveKey(id string) string { return "todo-" + id }

// live is the server's live-edit sessions (made on first use without one).
func (s *Server) live() *liveedit.Manager {
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	if s.Live == nil {
		s.Live = &liveedit.Manager{Git: s.Git}
	}
	return s.Live
}

// Live-edit limits.
const (
	maxLiveInstruction = 4000
	maxLivePictures    = 4
	maxLivePicture     = 8 << 20
	maxLiveDiffPrompt  = 60 << 10 // of the diff, in a commit's task prompt
	// liveDefaultModel is the small, fast model edit runs use unless the
	// project names another (model.Project.LiveEditModel).
	liveDefaultModel = "haiku"
	liveMaxTurns     = 40
)

// liveAsk is POST …/live/ask.
type liveAsk struct {
	Instruction string `json:"instruction"`
	// Attachments are upload ids (the drawings), from the UI.
	Attachments []string `json:"attachments,omitempty"`
	// Path is the page of the app the user looks at.
	Path string `json:"path,omitempty"`
	// From the hub to the runner: the pictures themselves, and the
	// project's model and restart settings (the runner's copy of the
	// project doesn't have them).
	Pictures []livePicture `json:"pictures,omitempty"`
	Model    string        `json:"model,omitempty"`
	Restart  bool          `json:"restart,omitempty"`
}

type livePicture struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Data []byte `json:"data"`
}

// liveCommitReq is POST …/live/commit: the task's title (a commit
// preview's) or the commit message's first line (a task's).
type liveCommitReq struct {
	Title string `json:"title"`
}

// liveCommitted is a runner's answer to a commit preview's commit.
type liveCommitted struct {
	Commit    string          `json:"commit"`
	Conflicts []string        `json:"conflicts,omitempty"`
	Onto      string          `json:"onto"` // the default branch's tip it was rebased onto
	From      string          `json:"from"` // the preview's commit
	Diff      string          `json:"diff"`
	Turns     []liveedit.Turn `json:"turns"`
}

// liveStatus is GET …/live: the edits, and whether this caller may ask.
type liveStatus struct {
	liveedit.Status
	// Why, when set, says why the caller can't ask for edits here.
	Why string `json:"why,omitempty"`
	// Model is the model edit runs use.
	Model string `json:"model,omitempty"`
}

var liveOps = []string{"ask", "cancel", "undo", "discard", "restart", "commit", "committed"}

// liveCommitSHA is the LiveCommit a runner is sent: a commit id, or nothing.
func liveCommitSHA(sha string) string {
	if gitops.IsSHA(sha) {
		return sha
	}
	return ""
}

// mayLiveEdit says why sv's caller can't start live edits in a project
// they see (nil: they can): what lets them create tasks there.
func (sv *service) mayLiveEdit() error {
	switch {
	case sv.c.Planner:
		return fmt.Errorf("%w: planners don't create tasks, so they can't edit previews", errForbidden)
	case sv.c.Agent || sv.c.User == 0:
		return fmt.Errorf("%w: live edits are asked for by a person, in the preview", errForbidden)
	}
	return sv.writable()
}

// liveModel is the model p's edit runs use.
func liveModel(p model.Project, asked string) string {
	if m, err := model.CleanModel(asked); err == nil && m != "" {
		return m
	}
	if p.LiveEditModel != "" {
		return p.LiveEditModel
	}
	if p.AgentName() != agent.DefaultProvider {
		return "" // another agent's own default: "haiku" is Claude's
	}
	return liveDefaultModel
}

// ---- the hub's side (and a Dash without runners) ----

// tryLive handles the commit preview's live routes on the hub: checked
// here, then sent to the runner it runs on.
func (s *Server) tryLive(w http.ResponseWriter, r *http.Request) {
	sv, p, runs, _, ok := s.tryProject(w, r)
	if !ok {
		return
	}
	op := r.PathValue("op")
	if op != "" && !slices.Contains(liveOps, op) || op == "committed" {
		writeErr(w, fmt.Errorf("%w: no such live edit action", errBadRequest))
		return
	}
	id := s.tries.get(p.ID)
	if id == "" || !s.hub() {
		writeErr(w, preview.ErrNoTry)
		return
	}
	why := ""
	if !slices.ContainsFunc(runs, func(x tryRunner) bool { return x.ID == id }) {
		why = "Live edits run Claude on the preview's runner, and only its owner's runs: this preview runs on another member's runner."
	} else if err := sv.mayLiveEdit(); err != nil {
		why = plainErr(err)
	}
	if r.Method == http.MethodPost && why != "" {
		writeError(w, http.StatusForbidden, why) // before a commit too
		return
	}
	run, _ := s.fleet().Get(id)
	if op == "commit" {
		s.commitTryLive(w, r, sv, p, run)
		return
	}
	base := "/api/hub/projects/" + url.PathEscape(p.ID) + "/try/live"
	s.forwardLive(w, r, sv, run, p, op, base, why, func(op string) bool {
		if op == "restart" && s.Previews != nil {
			s.Previews.ForgetPort(preview.TryLabel(p.ID, run.Name))
		}
		return false
	})
}

// forwardLive sends a live route (op, under base on run) to the runner the
// preview runs on, for sv's caller. why, when set, is why the caller can't
// edit: POSTs are refused and the status says it. after, called once
// the runner has answered a POST op, returns true if it wrote the response.
func (s *Server) forwardLive(w http.ResponseWriter, r *http.Request, sv *service, run tunnel.Runner, p model.Project, op, base, why string, after func(op string) bool) {
	if r.Method == http.MethodPost && why != "" {
		writeError(w, http.StatusForbidden, why)
		return
	}
	isDiff := op == "" && strings.HasSuffix(r.URL.Path, "/diff")
	rest := base
	if isDiff {
		rest += "/diff"
	} else if op != "" {
		rest += "/" + op
	}
	ctx := r.Context()
	switch {
	case isDiff:
		var diff string
		if err := s.liveCall(ctx, sv, run, "GET", rest, nil, &diff); err != nil {
			writeErr(w, err)
			return
		}
		writeText(w, diff)
	case op == "":
		st := emptyLiveStatus(why)
		if why == "" { // else nothing to read there for this caller
			if err := s.liveCall(ctx, sv, run, "GET", rest, nil, &st); err != nil {
				writeErr(w, err)
				return
			}
			st.Model = liveModel(p, "")
		}
		writeJSON(w, http.StatusOK, st)
	case op == "ask":
		req, err := sv.liveAskFor(r, p)
		if err != nil {
			writeErr(w, err)
			return
		}
		var st liveStatus
		if err := s.liveCall(ctx, sv, run, "POST", rest, req, &st); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, st)
	default: // commit, cancel, undo, discard, restart
		var in any = struct{}{}
		if op == "commit" {
			var req liveCommitReq
			if err := decode(r, &req); err != nil {
				writeErr(w, err)
				return
			}
			in = req
		}
		var out json.RawMessage
		if err := s.liveCall(ctx, sv, run, "POST", rest, in, &out); err != nil {
			writeErr(w, err)
			return
		}
		if after != nil && after(op) {
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// emptyLiveStatus is the live status of a preview with no edits to show,
// saying why when there is a reason.
func emptyLiveStatus(why string) liveStatus {
	return liveStatus{Status: liveedit.Status{Files: []string{}, Turns: []liveedit.Turn{}}, Why: why}
}

// liveCall calls a runner's live route for sv's caller (the runner runs it
// only for its owner).
func (s *Server) liveCall(ctx context.Context, sv *service, run tunnel.Runner, method, path string, in, out any) error {
	return s.callAs(ctx, sv.c.User, run.ID, 2*time.Minute, method, path, in, out)
}

// liveAskFor reads an ask from r for p, the pictures read in for a runner.
func (sv *service) liveAskFor(r *http.Request, p model.Project) (liveAsk, error) {
	var req liveAsk
	if err := decode(r, &req); err != nil {
		return req, err
	}
	// Pictures come from the hub, never from the browser.
	req.Pictures = nil
	if err := checkLiveAsk(&req); err != nil {
		return req, err
	}
	atts, err := sv.livePictures(req.Attachments)
	if err != nil {
		return req, err
	}
	for _, a := range atts {
		b, err := os.ReadFile(a.Path)
		if err != nil {
			return req, err
		}
		req.Pictures = append(req.Pictures, livePicture{ID: a.ID, Name: a.Name, Data: b})
	}
	// The runner gets the pictures, not the ids too: it would count each
	// one twice.
	req.Attachments = nil
	req.Model, req.Restart = liveModel(p, ""), p.LiveEditRestart
	return req, nil
}

// checkLiveAsk trims req's instruction and refuses an empty or long one,
// or more pictures (sent or uploaded) than a live edit takes. The hub and
// the runner both check with it.
func checkLiveAsk(req *liveAsk) error {
	req.Instruction = strings.TrimSpace(req.Instruction)
	switch {
	case req.Instruction == "":
		return fmt.Errorf("%w: say what to change", errBadRequest)
	case len(req.Instruction) > maxLiveInstruction:
		return fmt.Errorf("%w: keep the request under %d characters: live edits are for small changes", errBadRequest, maxLiveInstruction)
	case len(req.Pictures)+len(req.Attachments) > maxLivePictures:
		return fmt.Errorf("%w: at most %d pictures", errBadRequest, maxLivePictures)
	}
	return nil
}

// livePictures finds the uploads ids name, refusing one that isn't a
// picture Claude can look at (see livePictureOK).
func (sv *service) livePictures(ids []string) ([]model.Attachment, error) {
	atts, err := sv.attachments(ids)
	if err != nil {
		return nil, err
	}
	for _, a := range atts {
		if err := livePictureOK(a); err != nil {
			return nil, err
		}
	}
	return atts, nil
}

// livePictureOK refuses an upload an edit run can't be given: one that
// isn't an image, or is too large.
func livePictureOK(a model.Attachment) error {
	if !strings.HasPrefix(a.Type, "image/") || a.Size > maxLivePicture {
		return fmt.Errorf("%w: %s isn't a picture Claude can look at", errBadRequest, a.Name)
	}
	return nil
}

// commitTryLive is a commit preview's Commit…: the runner rebases the
// edits onto the default branch's tip, and a task is queued on that runner
// whose first run starts its branch there (no Claude) and goes to Review.
func (s *Server) commitTryLive(w http.ResponseWriter, r *http.Request, sv *service, p model.Project, run tunnel.Runner) {
	var req liveCommitReq
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	base := "/api/hub/projects/" + url.PathEscape(p.ID) + "/try/live/"
	var c liveCommitted
	if err := s.liveCall(r.Context(), sv, run, "POST", base+"commit", req, &c); err != nil {
		writeErr(w, err)
		return
	}
	var ids []string
	for _, t := range c.Turns {
		ids = append(ids, t.Attachments...)
	}
	atts, _ := sv.attachments(ids) // a picture no longer there is left out
	title := strings.TrimSpace(req.Title)
	if title == "" && len(c.Turns) > 0 {
		title = textutil.Clip(c.Turns[0].Instruction, 80)
	}
	t, err := sv.addTodo(model.Todo{
		ProjectID: p.ID, Title: title, Prompt: liveTaskPrompt(p, c), Attachments: atts,
		RunOn: run.ID, LiveCommit: c.Commit, LiveConflicts: c.Conflicts, Tags: []string{"live-edit"}, StartNow: true,
	}, true)
	if err != nil {
		writeErr(w, err)
		return
	}
	// The edits are the task's now: they no longer keep the preview.
	if err := s.liveCall(r.Context(), sv, run, "POST", base+"committed", struct{}{}, nil); err != nil {
		slog.Info("live edit: forget committed edits", "project", p.Name, "err", err)
	}
	slog.Info("live edit: committed as a task", "project", p.Name, "task", t.ID, "commit", gitops.ShortSHA(c.Commit), "conflicts", len(c.Conflicts))
	writeJSON(w, http.StatusCreated, t)
}

// liveTaskPrompt is the prompt of the task a commit preview's live edits
// became: what was asked, and the diff. Its first run doesn't run Claude
// (the commit is the change); Rework does, with this.
func liveTaskPrompt(p model.Project, c liveCommitted) string {
	var b strings.Builder
	fmt.Fprintf(&b, "These changes were made live in a commit preview of %s (at %s), from these requests:\n\n", p.Base(), gitops.ShortSHA(c.From))
	for i, t := range c.Turns {
		fmt.Fprintf(&b, "%d. %s\n", i+1, strings.ReplaceAll(t.Instruction, "\n", "\n   "))
		if len(t.Attachments) > 0 {
			b.WriteString("   (with a drawing on the page: attached)\n")
		}
	}
	fmt.Fprintf(&b, "\nThey are already committed on this task's branch, rebased onto %s at %s.", p.Base(), gitops.ShortSHA(c.Onto))
	if len(c.Conflicts) > 0 {
		fmt.Fprintf(&b, "\n\n⚠ The rebase conflicted in %s: those files have conflict markers. Resolve them, keeping both the requested change and what %s changed.",
			strings.Join(c.Conflicts, ", "), p.Base())
	}
	diff := c.Diff
	if len(diff) > maxLiveDiffPrompt {
		diff = diff[:maxLiveDiffPrompt] + "\n[… cut]"
	}
	b.WriteString("\n\nThe diff, as made in the preview:\n\n" + textutil.FenceLang(diff, "diff"))
	return b.String()
}

// todoLive handles a task preview's live routes: on a hub, they go to the
// task's runner; elsewhere (a runner for its hub, or a Dash without
// runners) they work on the task's worktree here.
func (s *Server) todoLive(w http.ResponseWriter, r *http.Request) {
	op := r.PathValue("op")
	if op != "" && !slices.Contains(liveOps, op) || op == "committed" {
		writeErr(w, fmt.Errorf("%w: no such live edit action", errBadRequest))
		return
	}
	if s.hub() {
		s.todoLiveOnRunner(w, r, op)
		return
	}
	sv, t, ok := s.todo(w, r)
	if !ok {
		return
	}
	p, err := sv.data.GetProject(t.ProjectID)
	if err != nil {
		writeErr(w, err)
		return
	}
	why := ""
	if !sv.c.Machine { // the hub checked its caller, and hubCheck that it is the owner
		if err := sv.mayLiveEdit(); err != nil {
			why = plainErr(err)
		}
	}
	if why == "" {
		why = liveTaskWhy(t, p)
	}
	if r.Method == http.MethodPost && why != "" {
		writeError(w, http.StatusForbidden, why)
		return
	}
	dir := ""
	if t.Worktree != nil {
		dir = t.Worktree.Path
	}
	key := todoLiveKey(t.ID)
	restart := func(always bool) error {
		if s.Previews == nil {
			return errNoPreviews
		}
		cur, ok := s.Previews.Get(t.ID)
		if !always && (!ok || cur.State != model.PreviewCrashed) {
			return nil
		}
		_ = s.Previews.Stop(t.ID, "restarted after a live edit")
		_, err := s.Previews.Start(t, p)
		return err
	}
	tg := liveTarget{key: key, p: p, dir: dir, why: why, restart: restart}
	if op == "commit" {
		s.commitTodoLive(w, r, sv, t, p, tg)
		return
	}
	s.liveHere(w, r, op, tg)
}

// liveTaskWhy says why t's preview can't be edited live ("" when it can).
func liveTaskWhy(t model.Todo, p model.Project) string {
	switch {
	case p.TerminalPreview():
		return "Live edits are for web previews."
	case t.Status != model.StatusReview || t.Worktree == nil || t.Worktree.Path == "":
		return "Only a task in Review, with its worktree, can be edited live."
	}
	return ""
}

// todoLiveOnRunner sends a task preview's live route to the task's runner.
func (s *Server) todoLiveOnRunner(w http.ResponseWriter, r *http.Request, op string) {
	sv, t, ok := s.todo(w, r)
	if !ok {
		return
	}
	p, err := sv.data.GetProject(t.ProjectID)
	if err != nil {
		writeErr(w, err)
		return
	}
	run, err := sv.previewRunner(t, "edit its preview")
	if err != nil {
		writeErr(w, err)
		return
	}
	why := liveTaskWhy(model.Todo{Status: t.Status, Worktree: &model.Worktree{Path: "on the runner"}}, p)
	if why == "" {
		if err := ownsRunner(sv.c, run); err != nil {
			why = "Live edits run Claude on the task's runner, and only its owner's runs: " + run.Name + " is another member's."
		} else if err := sv.mayLiveEdit(); err != nil {
			why = plainErr(err)
		}
	}
	base := "/api/todos/" + url.PathEscape(t.RemoteID) + "/live"
	s.forwardLive(w, r, sv, run, p, op, base, why, func(op string) bool {
		if op != "commit" {
			return false
		}
		// The hub's task, as the UI knows it (the runner reports its own).
		cur, err := sv.data.GetTodo(t.ID)
		if err != nil {
			return false
		}
		writeJSON(w, http.StatusOK, cur)
		return true
	})
}

// ---- where the worktree is: a runner (for its hub), or a Dash without runners ----

// liveTarget is a preview's worktree here, to edit live.
type liveTarget struct {
	key string
	p   model.Project
	dir string
	why string // set: no edits can be asked for (status still answers)
	// restart starts the preview's server again: always, or only when it
	// crashed (after an edit).
	restart func(always bool) error
}

// hubTryLive handles a runner's side of a commit preview's live routes.
func (s *Server) hubTryLive(w http.ResponseWriter, r *http.Request) {
	p, ok := s.tryHubProject(w, r)
	if !ok {
		return
	}
	op := r.PathValue("op")
	if op != "" && !slices.Contains(liveOps, op) {
		writeErr(w, fmt.Errorf("%w: no such live edit action", errBadRequest))
		return
	}
	hpid := r.PathValue("hpid")
	sess, ok := s.Previews.Try(hpid)
	if !ok || !sess.Web() {
		writeErr(w, preview.ErrNoTry)
		return
	}
	dir, ok := s.Previews.TryDir(hpid)
	if !ok {
		writeErr(w, preview.ErrNoTry)
		return
	}
	key := TryLiveKey(hpid)
	restart := func(always bool) error {
		cur, ok := s.Previews.Try(hpid)
		if !ok || !always && cur.State != model.PreviewCrashed {
			return nil
		}
		_, err := s.Previews.RestartTry(hpid, p.RunCommand) // the start server command alone
		return err
	}
	tg := liveTarget{key: key, p: p, dir: dir, restart: restart}
	switch op {
	case "commit":
		s.hubCommitTryLive(w, r, p, sess, tg)
	case "committed":
		s.live().Committed(r.Context(), key)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		s.liveHere(w, r, op, tg)
	}
}

// liveHere answers the live routes but commit on a worktree here.
func (s *Server) liveHere(w http.ResponseWriter, r *http.Request, op string, tg liveTarget) {
	ctx := r.Context()
	m := s.live()
	status := func() {
		st, err := m.Status(ctx, tg.key, tg.dir)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, liveStatus{Status: st, Why: tg.why, Model: liveModel(tg.p, "")})
	}
	if tg.dir == "" {
		writeJSON(w, http.StatusOK, emptyLiveStatus(tg.why))
		return
	}
	switch op {
	case "":
		if strings.HasSuffix(r.URL.Path, "/diff") {
			diff, err := m.Diff(ctx, tg.key, tg.dir)
			if err != nil {
				writeErr(w, err)
				return
			}
			writeText(w, diff)
			return
		}
		status()
	case "ask":
		var req liveAsk
		if err := decode(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		if err := s.startLiveEdit(ctx, tg, req); err != nil {
			writeErr(w, err)
			return
		}
		status()
	case "cancel":
		m.Cancel(tg.key)
		status()
	case "undo", "discard":
		f := m.Undo
		if op == "discard" {
			f = m.Discard
		}
		if err := f(ctx, tg.key, tg.dir); err != nil {
			writeErr(w, err)
			return
		}
		// A dev server without hot reload, or one the edit crashed, starts again.
		if err := tg.restart(tg.p.LiveEditRestart); err != nil {
			slog.Info("live edit: restart the server", "project", tg.p.Name, "err", err)
		}
		status()
	case "restart":
		if err := tg.restart(true); err != nil {
			writeErr(w, err)
			return
		}
		status()
	default:
		writeErr(w, fmt.Errorf("%w: no such live edit action", errBadRequest))
	}
}

// startLiveEdit starts the edit run req asks for in tg's worktree.
func (s *Server) startLiveEdit(ctx context.Context, tg liveTarget, req liveAsk) error {
	if err := checkLiveAsk(&req); err != nil {
		return err
	}
	exec := s.liveExec(tg.p)
	if exec == nil {
		return fmt.Errorf("%w: this Dash runs no agent here", errBadRequest)
	}
	// The pictures: in a folder of their own outside the worktree, read
	// only, removed after the run. Sent by the hub; on a Dash without
	// runners, the caller's uploads.
	var pics []string
	var ids []string
	picDir := ""
	if len(req.Pictures) > 0 {
		d, err := os.MkdirTemp("", "dash-live-pics-*")
		if err != nil {
			return err
		}
		picDir = d
		for i, pic := range req.Pictures {
			if len(pic.Data) > maxLivePicture {
				os.RemoveAll(d)
				return fmt.Errorf("%w: a picture is too large", errBadRequest)
			}
			name := fmt.Sprintf("drawing-%d%s", i+1, picExt(pic.Name))
			if err := os.WriteFile(filepath.Join(d, name), pic.Data, 0o600); err != nil {
				os.RemoveAll(d)
				return err
			}
			pics = append(pics, filepath.Join(d, name))
			ids = append(ids, pic.ID)
		}
	} else if len(req.Attachments) > 0 && !s.hub() {
		sv := s.as(Caller{Org: s.liveOrg(tg.p)})
		atts, err := sv.livePictures(req.Attachments)
		if err != nil {
			return err
		}
		for _, a := range atts {
			pics = append(pics, a.Path)
			ids = append(ids, a.ID)
		}
	}
	modelName := liveModel(tg.p, req.Model)
	restartAfter := req.Restart || tg.p.LiveEditRestart
	m := s.live()
	prev, _ := m.Status(ctx, tg.key, tg.dir)
	prompt := livePrompt(req.Instruction, req.Path, pics, prev.Turns)
	ereq := liveExecRequest(tg.dir, prompt, modelName, pics)
	run := func(ctx context.Context, progress func(string)) (string, error) {
		if picDir != "" {
			defer os.RemoveAll(picDir)
		}
		res, err := exec.Run(ctx, ereq, func(ev model.RunEvent) {
			if ev.Kind == "tool_use" {
				if line := agent.Summary(ev); line != "" {
					progress(line)
				}
			}
		})
		if err == nil && res.Stop == agent.StopMaxTurns {
			err = errors.New("stopped: the change took too many steps; ask for a smaller one")
		}
		return res.Result, err
	}
	after := func([]string) {
		if err := tg.restart(restartAfter); err != nil {
			slog.Info("live edit: restart the server", "project", tg.p.Name, "err", err)
		}
	}
	if err := m.Ask(ctx, tg.key, tg.p.ID, tg.dir, req.Instruction, ids, run, after); err != nil {
		if picDir != "" {
			os.RemoveAll(picDir)
		}
		return err
	}
	slog.Info("live edit: started", "project", tg.p.Name, "key", tg.key, "model", modelName)
	return nil
}

// liveOrg is the org of p here (a Dash without runners: uploads are per org).
func (s *Server) liveOrg(p model.Project) int64 {
	if org, err := s.Store.Accounts().DefaultOrg(); err == nil && p.OrgID == 0 {
		return org.ID
	}
	return p.OrgID
}

var picExtRE = regexp.MustCompile(`(?i)\.(png|jpe?g|gif|webp)$`)

func picExt(name string) string {
	if m := picExtRE.FindString(name); m != "" {
		return strings.ToLower(m)
	}
	return ".png"
}

// liveExec is the agent edit runs use: the project's.
func (s *Server) liveExec(p model.Project) agent.Executor {
	if s.LiveExec != nil {
		return s.LiveExec
	}
	if s.Todos == nil {
		return nil
	}
	if s.Todos.ExecFor != nil {
		if x := s.Todos.ExecFor(p); x != nil {
			return x
		}
	}
	return s.Todos.Exec
}

// liveExecRequest is the agent run of a live edit in dir: unattended (a
// tool call outside the allowed ones is refused at once, and no settings
// or hooks of the user's are loaded), its file tools allowed in dir alone
// (and the pictures), with no shell, web or sub-agents, and the runner's
// credentials unreadable.
func liveExecRequest(dir, prompt, modelName string, pics []string) agent.ExecRequest {
	var allow []string
	for _, tool := range []string{"Read", "Grep", "Glob", "Edit", "MultiEdit", "Write"} {
		allow = append(allow, scan.PathRules(tool, dir)...)
	}
	var addDirs []string
	for _, p := range pics {
		allow = append(allow, scan.FileRule("Read", p))
		if d := filepath.Dir(p); !slices.Contains(addDirs, d) {
			addDirs = append(addDirs, d)
		}
	}
	deny := append([]string{"Bash", "WebFetch", "WebSearch", "Task", "NotebookEdit", "KillShell", "BashOutput"}, scan.DenyReads(dir, nil)...)
	return agent.ExecRequest{Dir: dir, Prompt: prompt, Model: modelName, MaxTurns: liveMaxTurns, Unattended: true,
		AllowedTools: allow, DeniedTools: deny, AddDirs: addDirs}
}

// livePrompt is the prompt of an edit run.
func livePrompt(instruction, page string, pics []string, before []liveedit.Turn) string {
	var b strings.Builder
	b.WriteString(`You are making a small change to a web app while its dev server runs: the user watches the page in a live preview, which reloads as you save.
- Make only the change asked for, in the files of the current directory, in the code's own style. Keep it small.
- You can't run commands: don't install, build, test or commit. The dev server picks up your edits.
- When you are done, answer in one or two short sentences: what you changed and in which files, or why you couldn't.
`)
	if len(before) > 0 {
		b.WriteString("\nAlready done in this preview, in order (don't undo them unless asked):\n")
		for _, t := range before {
			fmt.Fprintf(&b, "- %s\n", strings.ReplaceAll(t.Instruction, "\n", " "))
		}
	}
	if page = strings.TrimSpace(page); page != "" && page != "/" {
		fmt.Fprintf(&b, "\nThe page the user is looking at: %s\n", page)
	}
	if len(pics) > 0 {
		b.WriteString("\nThe user drew on a snapshot of the page to show what they mean (read the picture first; the marks are theirs, not the app's):\n")
		for _, p := range pics {
			b.WriteString("- " + p + "\n")
		}
	}
	b.WriteString("\nThe change to make:\n" + instruction + "\n")
	return b.String()
}

// hubCommitTryLive is a runner's side of a commit preview's Commit…: the
// edits rebased onto the default branch's tip as fetched now, as one commit
// kept on a scratch ref until the task's branch has it.
func (s *Server) hubCommitTryLive(w http.ResponseWriter, r *http.Request, p model.Project, sess model.TrySession, tg liveTarget) {
	var req liveCommitReq
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	c, err := s.rebaseLive(context.WithoutCancel(r.Context()), p, tg, req.Title)
	if err != nil {
		slog.Warn("runner: commit live edits", "project", p.Name, "err", err)
		writeErr(w, err)
		return
	}
	c.From = sess.Commit
	slog.Info("runner: live edits committed", "project", p.Name, "commit", gitops.ShortSHA(c.Commit), "onto", gitops.ShortSHA(c.Onto), "conflicts", c.Conflicts)
	writeJSON(w, http.StatusOK, c)
}

// rebaseLive makes tg's live edits one commit on the default branch's tip.
func (s *Server) rebaseLive(ctx context.Context, p model.Project, tg liveTarget, title string) (liveCommitted, error) {
	var c liveCommitted
	base, cur, turns, release, err := s.live().Pending(ctx, tg.key, tg.dir)
	if err != nil {
		return c, err
	}
	defer release()
	ref, _ := s.fetchMain(ctx, p)
	onto, err := s.Git.Head(ctx, p.ID, p.Path, ref)
	if err != nil {
		return c, fmt.Errorf("the tip of %s: %w", p.DefaultBranch, err)
	}
	c.Onto, c.Turns = strings.TrimSpace(onto), turns
	if c.Diff, err = s.Git.DiffBetween(ctx, p.ID, tg.dir, base, cur); err != nil {
		return c, err
	}
	if c.Commit, c.Conflicts, err = s.Git.RebaseSnapshot(ctx, p.ID, p.Path, base, cur, c.Onto, liveCommitMessage(title, turns)); err != nil {
		return c, fmt.Errorf("rebase onto %s: %w", p.DefaultBranch, err)
	}
	if err := s.Git.KeepRef(ctx, p.ID, p.Path, liveCommitRef(c.Commit), c.Commit); err != nil {
		return c, err
	}
	return c, nil
}

// liveCommitRef keeps a live edits' commit until a task's branch has it.
func liveCommitRef(commit string) string { return "refs/dash/live-commit/" + commit + "/c" }

// liveCommitMessage is the message of live edits' commit.
func liveCommitMessage(title string, turns []liveedit.Turn) string {
	title = strings.TrimSpace(title)
	if title == "" && len(turns) > 0 {
		title = textutil.Clip(strings.ReplaceAll(turns[0].Instruction, "\n", " "), 72)
	}
	if title == "" {
		title = "Live edits"
	}
	var b strings.Builder
	b.WriteString(title + "\n\nMade live in a preview, from:\n")
	for _, t := range turns {
		b.WriteString("- " + strings.ReplaceAll(t.Instruction, "\n", " ") + "\n")
	}
	return b.String()
}

// commitTodoLive is a task preview's Commit: the edits become a commit on
// the task's branch, in its worktree, and its review figures follow.
func (s *Server) commitTodoLive(w http.ResponseWriter, r *http.Request, sv *service, t model.Todo, p model.Project, tg liveTarget) {
	var req liveCommitReq
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	ctx := context.WithoutCancel(r.Context())
	m := s.live()
	_, _, turns, release, err := m.Pending(ctx, tg.key, tg.dir)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer release()
	pp := p.For(t)
	if _, err := s.Git.CommitAll(ctx, p.ID, tg.dir, liveCommitMessage(req.Title, turns)); err != nil {
		writeErr(w, err)
		return
	}
	m.Committed(ctx, tg.key)
	files, add, del, derr := s.Git.DiffStat(ctx, p.ID, tg.dir, pp.Base())
	head, mb, rerr := s.Git.ReviewPoint(ctx, p.ID, tg.dir, pp.Base())
	t, err = sv.data.UpdateTodo(t.ID, func(x *model.Todo) error {
		if derr == nil {
			x.DiffFiles, x.DiffAdd, x.DiffDel, x.NoChanges = files, add, del, files == 0
		}
		if rerr == nil {
			x.ReviewHead, x.ReviewBase = head, mb
		}
		return nil
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	slog.Info("live edit: committed to the task", "task", t.ID)
	writeJSON(w, http.StatusOK, t)
}

// forgetTryLive is a commit preview's worktree going: its live edits go too.
func (s *Server) forgetTryLive(hpid string) { s.live().Forget(TryLiveKey(hpid)) }
