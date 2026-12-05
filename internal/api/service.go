package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/klahr/dash/internal/agent"
	"github.com/klahr/dash/internal/auth"
	"github.com/klahr/dash/internal/fsutil"
	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/queue"
	"github.com/klahr/dash/internal/runner"
	"github.com/klahr/dash/internal/store"
	"github.com/klahr/dash/internal/tunnel"
)

// Data is all of the store the API can reach: one org's records at a time
// (ForOrg), plus which org a record is in. Handlers get their org's view from
// the caller (Server.service), so a query across orgs can't be written by
// accident; the background engines (queue, scans, CI, previews) keep the
// whole store.
type Data interface {
	ForOrg(org int64) *store.OrgStore
	ProjectOrg(projectID string) (int64, bool)
	TodoOrg(todoID string) (int64, bool)
	// GoalOrg, ListGoals and GoalTodos serve the goals' coordinators, a
	// background engine (goalcoord.go): every org's goals.
	GoalOrg(goalID string) (int64, bool)
	ListGoals(projectID string) []model.Goal
	GoalTodos(g model.Goal) []model.Todo
	// The deploys serve their queue (deploys.go), a background engine:
	// every org's deploys.
	CreateDeploy(d model.Deploy) (model.Deploy, error)
	GetDeploy(id string) (model.Deploy, error)
	ListDeploys(projectID, env string) []model.Deploy
	LiveDeploy(projectID, env string) (model.Deploy, bool)
	UpdateDeploy(id string, fn func(*model.Deploy) error) (model.Deploy, error)
	SetDeployLog(id, log string) error
	CardsLinkedTo(todoIDs []string) ([]model.DeployShipped, error)
	// LinkedCards serves Planning's observer (planning.go): the cards, by
	// org, linked to a task or goal.
	LinkedCards(kind, workID string) map[int64][]string
	// ListTodos serves the merge trigger (deploytriggers.go): every org's
	// tasks merged before it starts watching.
	ListTodos(projectID string, statuses ...model.TodoStatus) []model.Todo
	// AddEnvChanges records the environments' settings history.
	AddEnvChanges(projectID string, uid int64, name string, at time.Time, changes []model.EnvChange) error
	Accounts() *store.Accounts
	// SetRunOnCheck sets how a task's runner is checked again when its
	// owners change (runOnRefuses).
	SetRunOnCheck(fn store.RunOnCheck)
}

// Caller is who a request or tool call is made for.
type Caller struct {
	User int64 // 0: another Dash (Machine), or Dash itself (a task's tools)
	Org  int64 // the org whose records they work with
	// OrgFolder is its folder: new projects go in <projects root>/<folder>/.
	// It was the org's slug when the org was made, and stays when the slug
	// is renamed.
	OrgFolder string
	// PlatformAdmin runs the Dash instance: other computers, the queue
	// pause, projects anywhere on disk.
	PlatformAdmin bool
	// Planner: their role in the org is planner (Planning only; see
	// planner.go). Planning hides the work's ids from them.
	Planner bool
	// Machine: the hub calling over this runner's tunnel. It acts for this Dash's default org (a runner keeps all its
	// projects there) and checked its own user's rights.
	Machine bool
	// HubUser is the hub's user a Machine request is made for (the hub's
	// tunnel.UserHeader; 0 when it doesn't say). It is only recorded as who
	// did something (author); it grants nothing: rights stay the Machine's.
	HubUser int64
	// Agent: Claude, with the board's MCP tools, acting for User. It may
	// deploy only where members may, and never approve a deploy
	// (mayDeploy, decide).
	Agent bool
}

// author is who to record as having done what c asks (a task's creator, a
// chat message's sender): the signed-in user, or the hub's user a request
// from the hub is made for. 0 is Dash itself.
func (c Caller) author() int64 {
	if c.User != 0 {
		return c.User
	}
	return c.HubUser
}

var (
	errLogin     = errors.New("login required")
	errNoOrg     = errors.New("you aren't a member of any organization")
	errAdminOnly = errors.New("only platform admins can do that")
)

// caller is who r was made by: its session's user in their active org, or
// another Dash.
func (s *Server) caller(r *http.Request) (Caller, error) {
	if id, ok := auth.From(r.Context()); ok {
		if id.Org == nil {
			return Caller{}, errNoOrg
		}
		return Caller{User: id.User.ID, Org: id.Org.ID, OrgFolder: id.Org.ProjectFolder(), PlatformAdmin: id.User.PlatformAdmin,
			Planner: id.Org.Role.Planner()}, nil
	}
	if auth.FromMachine(r.Context()) && s.Store != nil {
		org, err := s.Store.Accounts().DefaultOrg()
		if err != nil {
			return Caller{}, fmt.Errorf("this Dash has no default organization: %w", err)
		}
		return Caller{Org: org.ID, OrgFolder: org.ProjectFolder(), PlatformAdmin: true, Machine: true, HubUser: hubUser(r)}, nil
	}
	return Caller{}, errLogin
}

// service is the API as one caller may use it: their org's records, and
// the engines' actions on those records.
type service struct {
	s    *Server
	c    Caller
	data *store.OrgStore
}

// as returns the service for c.
func (s *Server) as(c Caller) *service {
	return &service{s: s, c: c, data: s.Store.ForOrg(c.Org).AsUser(c.User)}
}

// callerOr returns r's caller, or answers r and returns false: 401 when
// nobody is signed in, 403 when they are but have no org (a 401 would sign
// the browser out).
func (s *Server) callerOr(w http.ResponseWriter, r *http.Request) (Caller, bool) {
	c, err := s.caller(r)
	if err != nil {
		code := http.StatusUnauthorized
		if errors.Is(err, errNoOrg) {
			code = http.StatusForbidden
		}
		writeError(w, code, err.Error())
		return c, false
	}
	return c, true
}

// service returns the service for r's caller, or answers r and returns false.
func (s *Server) service(w http.ResponseWriter, r *http.Request) (*service, bool) {
	c, ok := s.callerOr(w, r)
	if !ok {
		return nil, false
	}
	return s.as(c), true
}

// project is the caller's service and the project {pid} of r. When either
// can't be had it answers r with the error and returns false.
func (s *Server) project(w http.ResponseWriter, r *http.Request) (*service, model.Project, bool) {
	sv, ok := s.service(w, r)
	if !ok {
		return nil, model.Project{}, false
	}
	p, err := sv.data.GetProject(r.PathValue("pid"))
	if err != nil {
		writeErr(w, err)
		return nil, model.Project{}, false
	}
	return sv, p, true
}

// todo is the caller's service and the task {tid} of r. When either can't be
// had it answers r with the error and returns false.
func (s *Server) todo(w http.ResponseWriter, r *http.Request) (*service, model.Todo, bool) {
	sv, ok := s.service(w, r)
	if !ok {
		return nil, model.Todo{}, false
	}
	t, err := sv.data.GetTodo(r.PathValue("tid"))
	if err != nil {
		writeErr(w, err)
		return nil, model.Todo{}, false
	}
	return sv, t, true
}

// deploy is the caller's service, the deploy {id} of r and its project.
// When any can't be had it answers r with the error and returns false.
func (s *Server) deploy(w http.ResponseWriter, r *http.Request) (*service, model.Deploy, model.Project, bool) {
	sv, ok := s.service(w, r)
	if !ok {
		return nil, model.Deploy{}, model.Project{}, false
	}
	d, err := sv.data.GetDeploy(r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return nil, model.Deploy{}, model.Project{}, false
	}
	p, err := sv.data.GetProject(d.ProjectID)
	if err != nil {
		writeErr(w, err)
		return nil, model.Deploy{}, model.Project{}, false
	}
	return sv, d, p, true
}

// adminOnly answers r with 403 and returns false unless its caller is a
// platform admin.
func (s *Server) adminOnly(w http.ResponseWriter, r *http.Request) bool {
	c, err := s.caller(r)
	if err == nil && c.PlatformAdmin {
		return true
	}
	if err == nil {
		err = errAdminOnly
	}
	writeError(w, http.StatusForbidden, err.Error())
	return false
}

// ---- tasks: what the REST API and the MCP tools share ----

// addTodo creates a draft, or queues it when enqueue is set, and names it if untitled.
func (sv *service) addTodo(t model.Todo, enqueue bool) (model.Todo, error) {
	t.CreatedBy = sv.c.author()
	if t.IsParent() {
		// A parent never runs: only its title and description count.
		if enqueue {
			return t, fmt.Errorf("%w: a parent never runs, so it can't be queued", store.ErrBadParent)
		}
		t.Model, t.RunOn, t.DependsOn, t.BuildsOn, t.Attachments, t.Edits, t.ParentID = "", "", nil, "", nil, nil, ""
		t.Prefers, t.PreferWait = nil, 0
		if strings.TrimSpace(t.Title) == "" {
			t.Title = model.ParentTitle(t)
		}
	}
	m, err := model.CleanModel(t.Model)
	if err != nil {
		return t, fmt.Errorf("%w: %v", errBadRequest, err)
	}
	t.Model = m
	if t.Tags, err = model.CleanTags(t.Tags); err != nil {
		return t, fmt.Errorf("%w: %v", errBadRequest, err)
	}
	if t.Prefers, t.PreferWait, err = cleanPrefers(t.Prefers, t.PreferWait); err != nil {
		return t, err
	}
	var adopt int64
	if t.RunOn, adopt, err = sv.runOn(t, t.RunOn); err != nil {
		return t, err
	}
	if adopt != 0 {
		t.RunBy, t.RunByPicked = adopt, true // created by no one (Dash itself): the picker's now
	}
	if err := sv.sendable(t.ProjectID, len(t.Edits) > 0); err != nil {
		return t, err
	}
	t, err = sv.data.CreateTodo(t)
	if err == nil && enqueue {
		t, err = sv.data.SetStatus(t.ID, model.StatusQueued, "")
		sv.s.Todos.Kick()
	}
	if err != nil {
		return t, err
	}
	if strings.TrimSpace(t.Title) == "" {
		sv.autoTitle(t.ID, t.Prompt)
	}
	return t, nil
}

// runOn checks id, the runner task t is set to run on: "" (any of its
// project's runners) or one of the project's runners. It returns it trimmed.
// It must do the work of t's users (model.Todo.WorkFor): one of theirs, or a
// shared runner.
//
// A task nobody owns yet (ownerless: Dash made it and nobody queued it)
// becomes the caller's when they pick a runner for it and may queue it
// (mayOwn), as queueing it would make it: adopt is then the caller, to
// record as its RunBy with the runner, so the check here, the queue and the
// run agree on whose it is. Otherwise adopt is 0.
func (sv *service) runOn(t model.Todo, id string) (runOn string, adopt int64, err error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", 0, nil
	}
	p, err := sv.data.GetProject(t.ProjectID)
	if err != nil {
		return "", 0, err
	}
	if !sv.s.servesProject(p, id) {
		return "", 0, fmt.Errorf("%w: runner %q is not one of this project's runners (it lacks the labels the project runs on)", errBadRequest, id)
	}
	users := sv.runOnUsers(&t)
	if ownerless(t) && sv.mayOwn() {
		adopt = sv.c.User
	}
	if r, ok := sv.s.fleet().Get(id); ok {
		if why := runnerRefuses(r, users); why != "" {
			return "", 0, fmt.Errorf("%w: %s; %s", errBadRequest, why, sv.whoseTask(users))
		}
	}
	return id, adopt, nil
}

// ownerless reports whether nobody owns task t yet: Dash made it (a scan's
// finding, report_issue, a tracker's card, a fix for a failed build) and
// nobody has queued or run it, so its work is for no one
// (model.Todo.WorkFor is [0]).
func ownerless(t model.Todo) bool { return t.CreatedBy == 0 && t.RunBy == 0 }

// mayOwn reports whether the caller may make an ownerless task theirs: a
// member who may queue it (not a planner, another Dash or Dash itself, and
// not while the org's board is read-only). Reaching the task at all
// (sv.data) already means it is in their org.
func (sv *service) mayOwn() bool {
	return sv.c.User > 0 && !sv.c.Planner && !sv.c.Machine && sv.writable() == nil
}

// whoseTask says whose a task whose work is for users is, and which
// runners take it, after a runner refused it: "this task is anna's. Pick
// one of anna's runners or a shared one." It never names user 0 or an
// empty name.
func (sv *service) whoseTask(users []int64) string {
	var names []string
	mine := false
	for _, u := range users {
		switch {
		case u == sv.c.User && u > 0:
			mine = true
		case u == 0:
			return "Dash made this task and nobody has queued it yet, so it is no one's: queue it first, or pick a shared runner."
		case u == model.DeletedUser:
			return "this task's creator's account was deleted, so only a shared runner takes it."
		default:
			name := sv.s.username(u)
			if name == "" {
				name = "a former member"
			}
			names = append(names, name)
		}
	}
	switch {
	case mine && len(names) == 0:
		return "this task is yours. Pick one of your runners or a shared one."
	case mine:
		return "this task is " + names[0] + "'s and yours, so only a shared runner takes it."
	case len(names) == 1:
		return "this task is " + names[0] + "'s. Pick one of " + names[0] + "'s runners or a shared one."
	case len(names) > 1:
		return "this task is " + strings.Join(names, "'s and ") + "'s, so only a shared runner takes it."
	}
	return "pick one of the task's owner's runners, or a shared one."
}

// autoTitle names a todo in the background; a title typed meanwhile wins.
func (sv *service) autoTitle(id, prompt string) {
	if sv.s.Titler == nil {
		return
	}
	go func() {
		title := sv.title(context.Background(), prompt)
		if title == "" {
			return
		}
		_, _ = sv.data.UpdateTodo(id, func(t *model.Todo) error {
			if strings.TrimSpace(t.Title) == "" {
				t.Title = title
			}
			return nil
		})
	}()
}

func (sv *service) enqueue(id string) (model.Todo, error) {
	sv.raiseTaskCap(id)
	t, err := sv.data.SetStatus(id, model.StatusQueued, "")
	if err == nil {
		sv.s.Todos.Kick()
	}
	return t, err
}

// startNow lets queued task id start while the queue waits for the weekly
// pace (see queue.TodoEngine.StartNow).
func (sv *service) startNow(id string) (model.Todo, error) {
	t, err := sv.data.UpdateTodo(id, queue.MarkStartNow)
	if err == nil {
		sv.s.Todos.Kick()
	}
	return t, err
}

// paceWait is why queued task t waits for the weekly pace, or "" when the
// pace isn't what holds it back: here, the queue's pace; on the hub, its
// project's runners' (see dispatch.Dispatcher.PaceWait).
func (sv *service) paceWait(t model.Todo) string {
	s := sv.s
	if t.Status != model.StatusQueued || t.Paused || t.StartNow {
		return ""
	}
	if s.hub() {
		p, err := sv.data.GetProject(t.ProjectID)
		if err != nil || s.Dispatch == nil || !p.OnRunners() {
			return ""
		}
		return s.Dispatch.PaceWait(p, t)
	}
	if s.Usage == nil {
		return ""
	}
	if u := s.Usage.Snapshot(); u.PaceOnly() {
		return u.Reason
	}
	return ""
}

// cancel stops a running task (accepted=true: the worker marks it failed)
// or moves a queued one (or one in review) back to draft. A pull request a
// task in review has open is closed: moving it back rejects it.
func (sv *service) cancel(id string) (t model.Todo, accepted bool, err error) {
	cur, err := sv.data.GetTodo(id)
	if err != nil {
		return t, false, err
	}
	if cur.OnRunner() && cur.Status == model.StatusInProgress {
		// The runner stops it and reports it failed ("canceled").
		if err := sv.onRunner(context.Background(), cur, func(ctx context.Context) error { return sv.s.Dispatch.Cancel(ctx, cur) }); err != nil {
			if errors.Is(err, errBadRequest) {
				return t, false, err
			}
			return t, false, fmt.Errorf("%w (if it stays away, the task fails by itself and can be queued again)", err)
		}
		return t, true, nil
	}
	if cur.OnRunner() && cur.WaitsOnGitHub() {
		// Its runner moves it back to drafts too, closing its pull request.
		if err := sv.onRunner(context.Background(), cur, func(ctx context.Context) error { return sv.s.Dispatch.Cancel(ctx, cur) }); err != nil {
			return t, false, err
		}
	}
	if sv.s.Todos.Cancel(id) {
		return t, true, nil
	}
	t, err = sv.data.SetStatus(id, model.StatusDraft, "")
	if err == nil && !cur.OnRunner() {
		sv.s.rejectPR(cur) // back to drafts from review: rejected
	}
	return t, false, err
}

// rejectPR closes, in the background, the pull request a task rejected in
// Dash has open on GitHub, and deletes its branch there.
func (s *Server) rejectPR(t model.Todo) {
	if !t.WaitsOnGitHub() || s.Merges == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := s.Merges.RejectPR(ctx, t); err != nil {
			slog.Warn("close the pull request of a rejected task", "todo", t.ID, "err", err)
		}
	}()
}

// stopWait is how long stop waits for a canceled task to stop.
const stopWait = 90 * time.Second

// stop cancels a queued or running task and waits until it has stopped:
// a running one is failed ("canceled") by its worker, or its runner's
// report; a queued one goes back to draft.
func (sv *service) stop(id string) (model.Todo, error) {
	t, accepted, err := sv.cancel(id)
	if err != nil || !accepted {
		return t, err
	}
	for deadline := time.Now().Add(stopWait); ; time.Sleep(100 * time.Millisecond) {
		t, err := sv.data.GetTodo(id)
		if err != nil || t.Status != model.StatusInProgress {
			return t, err
		}
		if time.Now().After(deadline) {
			return t, fmt.Errorf("task %s was asked to stop but is still running after %s; check it with get_todo", id, stopWait)
		}
	}
}

// startOver drops a draft or failed task's worktree (on its runner, for a
// hub's task), Claude session and notes for Claude, so its next run starts
// from the default branch with the prompt alone.
func (sv *service) startOver(ctx context.Context, id string) (model.Todo, error) {
	t, err := sv.data.GetTodo(id)
	if err != nil {
		return t, err
	}
	if t.Status != model.StatusDraft && t.Status != model.StatusFailed {
		return t, fmt.Errorf("%w: only a draft or failed task can start over", errBadRequest)
	}
	if t.Reviewing {
		return t, store.ErrReviewing
	}
	if t.PR != nil && t.PR.State == "OPEN" {
		return t, fmt.Errorf("%w: its pull request is still open; close it first, or queue it without starting over", errBadRequest)
	}
	if t.OnRunner() && sv.s.Dispatch != nil {
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		sv.s.Dispatch.Forget(cctx, t)
		cancel()
	} else if t.Worktree != nil && !sv.s.hub() {
		p, err := sv.data.GetProject(t.ProjectID)
		if err != nil {
			return t, err
		}
		if err := sv.s.Git.RemoveWorktree(ctx, p.ID, p.Path, *t.Worktree); err != nil {
			return t, err
		}
	}
	return sv.data.UpdateTodo(id, func(x *model.Todo) error {
		x.Runner, x.RemoteID, x.Resumable = "", "", false
		x.Worktree, x.SessionID, x.Feedback, x.FeedbackSent = nil, "", nil, 0
		x.MergeMain, x.EditsApplied, x.HadConflict, x.AutoApproval = false, false, false, nil // a new branch
		x.Checks, x.DiffFiles, x.DiffAdd, x.DiffDel, x.NoChanges = nil, 0, 0, 0, false
		x.AutoFixes, x.AutoMerge, x.SentBack = 0, false, ""
		x.Conflicts, x.ConflictNoted = nil, nil
		return nil
	})
}

// editTodo applies u (and atts, when not nil) to a task, for PATCH
// /api/todos/{tid} and the board chat's update_todo. The prompt and
// attachments can only change while it is a draft, queued or failed.
func (sv *service) editTodo(id string, u mcptools.TodoUpdate, atts *[]model.Attachment) (model.Todo, error) {
	if u.Model != nil {
		m, err := model.CleanModel(*u.Model)
		if err != nil {
			return model.Todo{}, fmt.Errorf("%w: %v", errBadRequest, err)
		}
		u.Model = &m
	}
	if u.Tags != nil {
		tags, err := model.CleanTags(*u.Tags)
		if err != nil {
			return model.Todo{}, fmt.Errorf("%w: %v", errBadRequest, err)
		}
		u.Tags = &tags
	}
	if u.Prefers != nil || u.PreferWait != nil {
		var prefers []string
		if u.Prefers != nil {
			prefers = *u.Prefers
		}
		wait := 0
		if u.PreferWait != nil {
			wait = *u.PreferWait
		}
		prefers, wait, err := cleanPrefers(prefers, wait)
		if err != nil {
			return model.Todo{}, err
		}
		if u.Prefers != nil {
			u.Prefers = &prefers
		}
		if u.PreferWait != nil {
			u.PreferWait = &wait
		}
	}
	var adopt int64 // who an ownerless task becomes for, with its runner (see runOn)
	if u.RunOn != nil {
		cur, err := sv.data.GetTodo(id)
		if err != nil {
			return cur, err
		}
		r, a, err := sv.runOn(cur, *u.RunOn)
		if err != nil {
			return cur, err
		}
		u.RunOn, adopt = &r, a
	}
	t, err := sv.data.UpdateTodo(id, func(t *model.Todo) error {
		editable := t.Status == model.StatusDraft || t.Status == model.StatusQueued || t.Status == model.StatusFailed
		if (u.Prompt != nil || atts != nil) && !editable {
			return fmt.Errorf("%w: instructions can only be edited while draft, queued or failed", errBadRequest)
		}
		if u.BuildsOn != nil && *u.BuildsOn != t.BuildsOn && !editable {
			return fmt.Errorf("%w: the task to build on can only be changed while draft, queued or failed", errBadRequest)
		}
		if u.Prefers != nil && !slices.Equal(*u.Prefers, t.Prefers) && !editable {
			return fmt.Errorf("%w: the runner labels it prefers can only be changed while draft, queued or failed", errBadRequest)
		}
		if u.RunOn != nil && *u.RunOn != t.RunOn && !editable {
			return fmt.Errorf("%w: the runner can only be changed while draft, queued or failed", errBadRequest)
		}
		switch {
		case u.RunOn == nil:
		case adopt == 0 && *u.RunOn == "" && t.RunByPicked && t.RunBy == sv.c.User && t.CreatedBy == 0 && t.Status == model.StatusDraft:
			// They owned it only by picking its runner, and nothing has
			// happened since: Any gives it back to no one.
			t.RunBy, t.RunByPicked = 0, false
		case adopt == 0:
		case ownerless(*t):
			t.RunBy, t.RunByPicked = adopt, true
		case *u.RunOn != t.RunOn:
			// Someone queued it meanwhile: it is theirs now, so the runner
			// was checked for the wrong person.
			return fmt.Errorf("%w: someone else queued this task meanwhile; pick its runner again", errBadRequest)
		}
		if u.RunOn != nil {
			t.RunOnNote = "" // seen to: its runner was picked again
		}
		set(&t.RunOn, u.RunOn)
		set(&t.Prefers, u.Prefers)
		set(&t.PreferWait, u.PreferWait)
		set(&t.BuildsOn, u.BuildsOn) // validated by the store
		set(&t.Attachments, atts)
		set(&t.Title, u.Title)
		set(&t.Prompt, u.Prompt)
		if u.ClearPriority {
			t.Priority = nil
		} else if u.Priority != nil {
			p := *u.Priority
			t.Priority = &p
		}
		set(&t.DependsOn, u.DependsOn) // validated by the store
		set(&t.Model, u.Model)         // used from its next run
		set(&t.Tags, u.Tags)
		return nil
	})
	if err != nil {
		return t, err
	}
	if u.ParentID != nil && strings.TrimSpace(*u.ParentID) != t.ParentID {
		if t, err = sv.data.SetParent(id, strings.TrimSpace(*u.ParentID)); err != nil {
			return t, err
		}
	}
	sv.s.Todos.Kick() // priority or dependencies may have changed
	return t, nil
}

// removeTodo deletes a task and its worktree, unless it is running, merging
// or being reviewed. A pull request it has open is closed: deleting the task
// rejects it. For DELETE /api/todos/{tid} and the delete_todo tools.
func (sv *service) removeTodo(ctx context.Context, id string) error {
	t, err := sv.data.GetTodo(id)
	if err != nil {
		return err
	}
	switch t.Status {
	case model.StatusInProgress, model.StatusMerging:
		return model.ErrInvalidTransition{From: t.Status, To: "deleted"}
	}
	if t.Reviewing {
		return store.ErrReviewing
	}
	if t.OnRunner() && sv.s.Dispatch != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			sv.s.Dispatch.Forget(ctx, t) // the runner closes its pull request
		}()
	} else if t.Worktree != nil && t.Status != model.StatusMerged && !sv.s.hub() {
		sv.s.rejectPR(t)
		if p, err := sv.data.GetProject(t.ProjectID); err == nil {
			_ = sv.s.Git.RemoveWorktree(ctx, p.ID, p.Path, *t.Worktree)
		}
	}
	if _, err := sv.data.DeleteTodo(t.ID); err != nil {
		return err
	}
	if sv.s.Perms != nil {
		sv.s.Perms.Forget(t.ID)
	}
	sv.s.Todos.Log.Remove(t.ID)
	return nil
}

// reviewedOnGitHub refuses to approve, in Dash, a task in review whose pull
// request is open on GitHub: it is reviewed and merged there, by a person. One whose pull request couldn't be pushed (it says why) may be
// approved to try again.
func reviewedOnGitHub(t model.Todo) error {
	if t.Status == model.StatusReview && t.WaitsOnGitHub() && t.Error == "" {
		return fmt.Errorf("%w: pull request #%d is open on GitHub: review it there. A review asking for changes goes back to Claude; "+
			"merge it there, or with Merge pull request in Dash, once it is approved and its checks pass", errBadRequest, t.PR.Number)
	}
	return nil
}

// approve sends a task in review (or a failed merge) to the merge queue. In
// pull request mode a task's pull request opens when Claude finishes it, so
// approving only opens one for a task that has none (it went to review
// before Dash opened pull requests on finishing, or its tests failed).
func (sv *service) approve(id string) (model.Todo, error) {
	cur, err := sv.data.GetTodo(id)
	if err != nil {
		return cur, err
	}
	if cur.OnRunner() {
		return sv.approveOnRunner(context.Background(), cur)
	}
	if sv.s.hub() {
		return cur, fmt.Errorf("%w, so it has no work to merge; queue it instead", errNotRunYet)
	}
	// A task that changed nothing is closed: nothing to merge or test.
	// Edited since, it has changes after all and is merged as usual.
	if cur.NoChanges && sv.s.Merges != nil {
		t, err := sv.s.Merges.Close(context.Background(), id)
		if !errors.Is(err, queue.ErrHasChanges) {
			if errors.Is(err, queue.ErrNotClosable) {
				err = fmt.Errorf("%w: only tasks in review (or a failed merge) can be approved", errBadRequest)
			}
			return t, err
		}
	}
	t, err := sv.data.UpdateTodo(id, func(t *model.Todo) error {
		if t.Status != model.StatusReview && t.Status != model.StatusFailed {
			return fmt.Errorf("%w: only tasks in review (or a failed merge) can be approved", errBadRequest)
		}
		if err := reviewedOnGitHub(*t); err != nil {
			return err
		}
		if t.Worktree == nil {
			return fmt.Errorf("%w: this task has no work left to merge; retry it instead", errBadRequest)
		}
		t.Status, t.Error, t.AutoFixes = model.StatusMerging, "", 0
		return nil
	})
	if err != nil {
		return t, err
	}
	if err := sv.s.Merges.Enqueue(model.MergeJob{TodoID: t.ID, ProjectID: t.ProjectID}); err != nil {
		_, _ = sv.data.SetStatus(t.ID, model.StatusReview, "")
		return t, err
	}
	return t, nil
}

// closeTodo closes task id, in Review without changes (model.Todo.NoChanges):
// it is Merged with no commit. A task with changes is refused; approve it.
// It is approve for such a task, which an older client's Approve does too.
func (sv *service) closeTodo(id string) (model.Todo, error) {
	cur, err := sv.data.GetTodo(id)
	if err != nil {
		return cur, err
	}
	if !cur.NoChanges {
		return cur, fmt.Errorf("%w: this task changes files; approve it to merge them", errBadRequest)
	}
	t, err := sv.approve(id)
	if errors.Is(err, queue.ErrHasChanges) {
		err = fmt.Errorf("%w: %v", errBadRequest, err)
	}
	return t, err
}

// mergePR merges task t's open pull request on GitHub, with method
// ("" for the project's merge method, else the repository's default). Whoever
// may approve the task may merge it; GitHub decides whether the pull request
// may be merged (branch protection is never bypassed). It runs with the gh
// account of the computer that follows the pull request: this one, or for a
// hub's task the runner that ran it.
func (sv *service) mergePR(ctx context.Context, t model.Todo, method string) (queue.Merged, error) {
	if method != "" && !gitops.ValidMergeMethod(method) {
		return queue.Merged{}, fmt.Errorf("%w: method must be \"squash\", \"merge\" or \"rebase\"", errBadRequest)
	}
	if !t.WaitsOnGitHub() {
		return queue.Merged{}, fmt.Errorf("%w: this task has no open pull request to merge", errBadRequest)
	}
	switch t.Status {
	case model.StatusReview, model.StatusMerging, model.StatusFailed:
	default:
		return queue.Merged{}, fmt.Errorf("%w: only a task in review (or failed) with its pull request open can be merged", errBadRequest)
	}
	if t.OnRunner() {
		if method == "" {
			if p, err := sv.data.GetProject(t.ProjectID); err == nil {
				method = p.MergeMethod
			}
		}
		var res queue.Merged
		err := sv.onRunner(ctx, t, func(ctx context.Context) error { return sv.s.Dispatch.MergePR(ctx, t, method, &res) })
		return res, err
	}
	if sv.s.hub() {
		return queue.Merged{}, errNotRunYet
	}
	if sv.s.Merges == nil {
		return queue.Merged{}, fmt.Errorf("%w: this Dash doesn't follow pull requests", errBadRequest)
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return sv.s.Merges.MergePR(cctx, t, method)
}

// revert undoes a merged task on its project's merge worker (or its runner's);
// the task updates when it's done.
func (sv *service) revert(ctx context.Context, t model.Todo) error {
	switch {
	case t.Status != model.StatusMerged:
		return fmt.Errorf("%w: only merged tasks can be reverted", errBadRequest)
	case t.Revert != nil:
		return fmt.Errorf("%w: this task was already reverted", errBadRequest)
	case t.NoChanges && t.MergedCommit == "":
		return fmt.Errorf("%w: this task was closed without changes, so there is nothing to revert", errBadRequest)
	case t.OnRunner():
		return sv.revertOnRunner(ctx, t)
	case sv.s.hub():
		return fmt.Errorf("%w, so there is nothing to revert", errNotRunYet)
	}
	return sv.s.Merges.Enqueue(model.MergeJob{TodoID: t.ID, ProjectID: t.ProjectID, Revert: true})
}

// runTests reruns a task's tests in its worktree (on its runner, if it has
// one, which runs them only for its owner unless it is a shared runner).
// shared: for another member than this runner's owner (see hubshared.go).
func (sv *service) runTests(ctx context.Context, t model.Todo, shared bool) error {
	if t.OnRunner() {
		if err := sv.s.actionOnRunner(sv.c, t, "run its tests"); err != nil {
			return err
		}
		ctx = tunnel.WithUser(ctx, sv.c.User)
		return sv.onRunner(ctx, t, func(ctx context.Context) error { return sv.s.Dispatch.Test(ctx, t) })
	}
	if sv.s.hub() {
		return fmt.Errorf("%w, so it has nothing to test", errNotRunYet)
	}
	if err := sv.s.Todos.RunTestsFor(t.ID, shared); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return err
		}
		return fmt.Errorf("%w: %v", errBadRequest, err)
	}
	return nil
}

// rework sends a reviewed (or failed) todo back to the queue with feedback;
// the next run reuses its worktree so Claude builds on its changes.
func (sv *service) rework(id, feedback string, atts []model.Attachment) (model.Todo, error) {
	return sv.reworkWith(id, feedback, atts, false)
}

// reworkWith is rework that, with comments, also sends the reviewer's draft
// comments on the diff (Todo.Comments) in the one note, with feedback
// after them (agent.ReviewNote), and clears them.
func (sv *service) reworkWith(id, feedback string, atts []model.Attachment, comments bool) (model.Todo, error) {
	t, err := sv.data.UpdateTodo(id, func(t *model.Todo) error {
		fb := strings.TrimSpace(feedback)
		if comments {
			if len(t.Comments) == 0 && fb == "" && len(atts) == 0 {
				return fmt.Errorf("%w: there are no comments to send (sent already?)", errBadRequest)
			}
			note := agent.ReviewNote(t.Comments, fb)
			// Those posted on the pull request are answered there once the
			// fix is pushed: Claude is asked to answer each one.
			if ask := queue.OweDashReply(t, t.Comments); ask != "" {
				note += "\n\n" + ask
			}
			fb, t.Comments = note, nil
		}
		if len(atts) > 0 {
			if fb == "" {
				fb = "See the attached files."
			}
			fb += "\n\n" + agent.AttachmentList(atts)
			t.Attachments = append(t.Attachments, atts...)
		}
		if fb != "" {
			t.Feedback = append(t.Feedback, fb)
		}
		t.Status, t.Error = model.StatusQueued, ""
		t.AutoFixes, t.AutoMerge, t.SentBack = 0, false, "" // a human is involved again: fresh budget, review afterwards
		return nil
	})
	if err != nil {
		return t, err
	}
	sv.s.Todos.Kick()
	return t, nil
}

// diff is the patch a task has made.
func (sv *service) diff(ctx context.Context, id string) (string, error) {
	t, err := sv.data.GetTodo(id)
	if err != nil {
		return "", err
	}
	if t.OnRunner() {
		b, err := sv.fetchFromRunner(ctx, t, "diff")
		return string(b), err
	}
	if t.Worktree == nil {
		return "", fmt.Errorf("%w: task has no worktree yet", errBadRequest)
	}
	p, err := sv.data.GetProject(t.ProjectID)
	if err != nil {
		return "", err
	}
	return sv.s.todoChanges(ctx, p, t)
}

// workFilesTimeout bounds finding one task's files for active_work. A var so
// a serial test can raise it.
var workFilesTimeout = 15 * time.Second

// workFiles lists the files task t changes compared with the branch it
// lands on (mcptools.WorkFiler): in its worktree here, uncommitted changes
// included, or as its runner tells.
func (sv *service) workFiles(ctx context.Context, t model.Todo) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, workFilesTimeout)
	defer cancel()
	if t.OnRunner() {
		b, err := sv.fetchFromRunner(ctx, t, "files")
		if err == nil {
			var files []string
			for _, f := range strings.Split(string(b), "\n") {
				if f = strings.TrimSpace(f); f != "" {
					files = append(files, f)
				}
			}
			return files, nil
		}
		// A runner from before /files: read them off its patch (committed
		// changes only).
		patch, perr := sv.fetchFromRunner(ctx, t, "diff")
		if perr != nil {
			return nil, err
		}
		return gitops.PatchFiles(string(patch)), nil
	}
	if t.Worktree == nil {
		return nil, nil
	}
	p, err := sv.data.GetProject(t.ProjectID)
	if err != nil {
		return nil, err
	}
	return sv.s.Git.WorkFiles(ctx, p.ID, p.Path, t.Worktree.Path, p.For(t).Base(), t.Worktree.Branch)
}

// log is the task's Claude run log.
func (sv *service) log(id string) (string, error) {
	t, err := sv.data.GetTodo(id)
	if err != nil {
		return "", err
	}
	if t.OnRunner() {
		b, err := sv.fetchFromRunner(context.Background(), t, "log")
		if err != nil {
			// What the hub logged itself (sent, interrupted), and why the rest is missing.
			local, _ := sv.s.Todos.Log.Read(id)
			return local + "\n(" + err.Error() + ")\n", nil
		}
		return string(b), nil
	}
	return sv.s.Todos.Log.Read(id)
}

// ---- projects on disk, processes ----

// projectsRoot is the folder the caller's projects go in: the projects root
// for another Dash, else the org's own folder inside it.
func (sv *service) projectsRoot() (string, error) {
	if sv.c.Machine {
		return sv.s.ProjectRoot, nil
	}
	org := store.FolderSlug(sv.c.OrgFolder)
	if org == "" {
		return "", fmt.Errorf("%w: your organization has no folder for projects", errBadRequest)
	}
	return filepath.Join(sv.s.ProjectRoot, org), nil
}

// projectPath is where a new project named name goes. Platform admins may
// give any path; everyone else gets, or must give, a folder inside their
// org's own folder, <projects root>/<org folder>/, so one org can't adopt
// another's checkout (or any other directory on the server). Another Dash
// (a hub adding a project on its runner) keeps to the projects root, which
// the runner guard checks.
func (sv *service) projectPath(name, path string) (string, error) {
	slug := store.FolderSlug(name)
	root, err := sv.projectsRoot()
	if err != nil {
		return "", err
	}
	if path == "" {
		if slug == "" {
			return "", fmt.Errorf("%w: the name needs a letter or digit to make a folder from", errBadRequest)
		}
		return filepath.Join(root, slug), nil
	}
	path = store.CleanPath(path)
	if sv.c.PlatformAdmin {
		return path, nil
	}
	if sv.s.ProjectRoot == "" || !fsutil.Within(root, path) || filepath.Clean(path) == filepath.Clean(root) {
		return "", fmt.Errorf("%w: projects in your organization go in a folder inside %s", errBadRequest, root)
	}
	return path, nil
}

// process is one of the processes of the caller's org's projects.
func (sv *service) process(id string) (model.Process, error) {
	if sv.s.Procs == nil {
		return model.Process{}, runner.ErrNotFound
	}
	p, err := sv.s.Procs.Get(id)
	if err != nil {
		return p, err
	}
	if !sv.data.OwnsProject(p.ProjectID) {
		return model.Process{}, runner.ErrNotFound
	}
	return p, nil
}

// cleanPrefers checks the runner labels a task prefers (model.Todo.Prefers)
// and the minutes it waits for them: labels as a runner's (model.CleanLabels),
// and a wait from 0 (its project's) up to model.MaxPreferWaitMinutes.
func cleanPrefers(labels []string, wait int) ([]string, int, error) {
	out, err := model.CleanLabels(labels)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: prefers: %v", errBadRequest, err)
	}
	if len(out) == 0 {
		out = nil
	}
	if wait < 0 || wait > model.MaxPreferWaitMinutes {
		return nil, 0, fmt.Errorf("%w: prefer_wait is minutes, from 0 (the project's) to %d", errBadRequest, model.MaxPreferWaitMinutes)
	}
	return out, wait, nil
}
