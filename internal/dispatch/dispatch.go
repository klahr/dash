package dispatch

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/klahr/dash/internal/agent"
	"github.com/klahr/dash/internal/disk"
	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/perm"
	"github.com/klahr/dash/internal/queue"
	"github.com/klahr/dash/internal/store"
	"github.com/klahr/dash/internal/tunnel"
	"github.com/klahr/dash/internal/usage"
)

// Fleet is the hub's runners (a *tunnel.Hub).
type Fleet interface {
	Get(id string) (tunnel.Runner, bool)
	List() []tunnel.Runner
	Call(ctx context.Context, id, method, path string, in, out any) error
}

// DefaultGrace is how long a runner may be gone before the tasks it was
// running are failed: long enough for a network blip or a hub restart.
const DefaultGrace = 2 * time.Minute

// InterruptedPrefix starts the error of a task whose runner went away
// while it ran.
const InterruptedPrefix = "interrupted: "

// Dispatcher is the hub's side: it implements queue.Remote for the todo
// engine, applies runners' reports, and fails a runner's running tasks when
// it stays offline or is revoked.
type Dispatcher struct {
	Store *store.Store
	Fleet Fleet
	// Grace is how long a runner may be offline before its running tasks
	// fail (DefaultGrace if 0).
	Grace time.Duration
	// Kick tells the todo engine to look for work (optional).
	Kick func()
	// Note adds a line to a task's log (optional).
	Note func(t model.Todo, line string)
	// Pub streams a running task's output, as its runner reports it, to
	// the dashboards (optional).
	Pub interface{ Publish(model.Event) }
	// Undo queues a task for Claude to undo merged task t by hand, as its
	// runner couldn't revert it without conflicts in files (optional).
	Undo func(t model.Todo, files []string)
	// Pacer paces the runners per Claude account (optional: without it,
	// each runner paces itself, as its own setting says).
	Pacer *Pacer
	// OnPreviews takes a runner's report of its live previews of the hub's
	// tasks, all of them (optional; see Report.Previews).
	OnPreviews func(r tunnel.Runner, previews []PreviewState)

	mu      sync.Mutex
	timers  map[string]*time.Timer // runner id → its offline grace
	graces  sync.WaitGroup         // the grace timers armed and not stopped (Stop waits)
	stopped bool                   // Stop was called: no grace timer is armed
	// missing are the tasks the hub has running or merging on a runner
	// that its complete reports left out (runner id → hub task id → since
	// when): see reconcile.
	missing map[string]map[string]time.Time
	// reconciled is when reconcile last looked at each runner's tasks (runner
	// id → when): it looks at most once per reconcileEvery.
	reconciled map[string]time.Time
	now        func() time.Time // the clock of reconcile (tests); nil: time.Now

	originMu  sync.Mutex
	origin    map[[2]string]string                 // {hub project id, branch} → the last sha passed on
	checkouts map[string]map[string]model.Checkout // hub project id → runner id → its checkout behind origin
	fanouts   sync.WaitGroup                       // OriginMoved calls in flight (tests)

	permMu sync.Mutex
	perms  map[string]map[string]perm.Request // runner id → request id → its pending request, with the hub's ids
	// answered are requests the hub answered lately: a report the runner
	// built before the answer reached it doesn't bring them back.
	answered map[string]time.Time
	// extGrants are the remote MCP server calls the hub's users allowed
	// each hub task on a runner (see ExtCallAllowed).
	extGrants map[string]*extGrant

	diskMu  sync.Mutex
	diskLow map[string]bool // runner id → its disk space is low

	links linkCache // the last link sent to each runner for each project

	pickMu  sync.Mutex // a runner is picked and claimed for a task at once
	claimMu sync.Mutex
	claims  map[string]claim // hub task id → the runner picked for it, until it shows as in progress there
}

// claim is a runner picked for a queued task: it counts toward the
// runner's load while the task is sent, so tasks sent side by side don't
// overfill it.
type claim struct {
	runner string
	at     time.Time
}

// claimFor is how long a claim counts at most, should the task never be
// marked in progress.
const claimFor = 2 * time.Minute

// answeredFor is how long the hub ignores a request it answered.
const answeredFor = time.Minute

// WaitError is why no runner can take a task now; the task stays queued.
type WaitError struct{ Reason string }

func (e *WaitError) Error() string { return e.Reason }

// Dispatch sends t, a queued task of p, to one of p's runners and returns
// the runner's id and its id for the task. A *WaitError means none can take
// it now.
func (d *Dispatcher) Dispatch(ctx context.Context, p model.Project, t model.Todo) (runnerID, remoteID string, err error) {
	_, send, err := d.Claim(p, t)
	if err != nil {
		return "", "", err
	}
	return send(ctx)
}

// Claim picks the runner for t, a queued task of p, at once, and returns
// it and send, which hands t to it (Dispatch's work over the tunnel). The
// runner counts t toward its load until send fails or t shows as in
// progress, so tasks claimed one after the other and sent side by side
// don't overfill it. A *WaitError means none can take t now; call send
// exactly once otherwise.
func (d *Dispatcher) Claim(p model.Project, t model.Todo) (runnerID string, send func(context.Context) (string, string, error), err error) {
	t = d.giveDashWork(t)
	var parent *model.Todo // the task t builds on, when it has one
	if t.BuildsOn != "" && d.Store != nil {
		if x, err := d.Store.GetTodo(t.BuildsOn); err == nil {
			parent = &x
		}
	}
	d.pickMu.Lock()
	on, runWith, _ := d.agentFor(p, t.WorkFor(), t.RunOn, p.AgentOrder(), model.TaskNeeds)
	r, reason, full, fellBack := d.pick(on, t, parent)
	if r != nil {
		d.claimMu.Lock()
		if d.claims == nil {
			d.claims = map[string]claim{}
		}
		d.claims[t.ID] = claim{runner: r.ID, at: time.Now()}
		d.claimMu.Unlock()
	}
	d.pickMu.Unlock()
	if r == nil {
		// The task log says why a runner that is too full doesn't start
		// it, once per reason, rather than the task failing halfway.
		if full != "" && d.Note != nil && reason != t.Waiting {
			d.Note(t, "⏸ "+full)
		}
		return "", nil, &WaitError{Reason: reason}
	}
	run := *r
	return run.ID, func(ctx context.Context) (string, string, error) {
		runnerID, remoteID, err := d.send(ctx, p, t, run, parent, runWith, fellBack)
		if runnerID == "" || err != nil {
			d.unclaim(t.ID)
		}
		return runnerID, remoteID, err
	}, nil
}

// giveDashWork gives t, a queued task Dash made by itself that nobody
// started (CreatedBy and RunBy 0: a fix for a failing build, a tracker's
// card, or one queued before Dash gave these to anyone), to the member it
// is for (store.Store.DashWorkFor), so one of their runners takes it rather
// than only a shared one. It returns t as it is then.
func (d *Dispatcher) giveDashWork(t model.Todo) model.Todo {
	if t.CreatedBy != 0 || t.RunBy != 0 || d.Store == nil {
		return t
	}
	nt, err := d.Store.GiveDashWork(t.ID)
	if err != nil || nt.RunBy == 0 {
		return t
	}
	slog.Info("dispatch: Dash's own task is for a member", "todo", t.ID, "for", d.username(nt.RunBy))
	t.RunBy = nt.RunBy
	return t
}

func (d *Dispatcher) unclaim(todoID string) {
	d.claimMu.Lock()
	delete(d.claims, todoID)
	d.claimMu.Unlock()
}

// claimedLoads is loads with, for each runner, the tasks it was picked for
// that aren't marked in progress yet; mine counts those of project
// projectID alone, the same way.
func (d *Dispatcher) claimedLoads(projectID string) (load, mine map[string]int) {
	load = d.Loads()
	mine = map[string]int{}
	for _, t := range d.Store.ListTodos(projectID, model.StatusInProgress) {
		if t.Runner != "" && !t.Checking { // checks hold no place of the project's (load counts them)
			mine[t.Runner]++
		}
	}
	d.claimMu.Lock()
	defer d.claimMu.Unlock()
	for tid, c := range d.claims {
		t, err := d.Store.GetTodo(tid)
		if err != nil || t.Status != model.StatusQueued || time.Since(c.at) > claimFor {
			delete(d.claims, tid) // in progress (loads counts it), or gone
			continue
		}
		load[c.runner]++
		if t.ProjectID == projectID {
			mine[c.runner]++
		}
	}
	return load, mine
}

// sendFiles sends t's attachments to runner r (UploadPath), to go with
// the task (Task.Attachments). A file gone from the hub is left out, as are
// all of them for a runner too old to take them; the task's log says so.
func (d *Dispatcher) sendFiles(ctx context.Context, t model.Todo, r tunnel.Runner) ([]model.Attachment, error) {
	var out []model.Attachment
	for _, a := range t.Attachments {
		f, err := os.Open(a.Path)
		if err != nil {
			d.note(t, "⚠ the attached file "+a.Name+" is gone from the hub: it isn't sent to "+r.Name)
			continue
		}
		err = d.Fleet.Call(ctx, r.ID, http.MethodPut, UploadPathFor(a.ID, a.Name), f, nil)
		f.Close()
		var ce *tunnel.CallError
		if errors.As(err, &ce) && ce.Status == http.StatusForbidden && strings.Contains(ce.Msg, "doesn't offer this") {
			d.note(t, "⚠ "+r.Name+" is too old to take attached files: update it (the task goes without them)")
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("sending %s: %w", a.Name, err)
		}
		out = append(out, a)
	}
	return out, nil
}

func (d *Dispatcher) note(t model.Todo, line string) {
	if d.Note != nil {
		d.Note(t, line)
	}
}

// send hands t to runner r, picked for it, to run with agent runWith: it
// links p there, then sends the task. fellBack, when set, is why r doesn't
// have t's Prefers labels (pick), for its log.
func (d *Dispatcher) send(ctx context.Context, p model.Project, t model.Todo, r tunnel.Runner, parent *model.Todo, runWith, fellBack string) (runnerID, remoteID string, err error) {
	if err := d.link(ctx, r, p); err != nil {
		return "", "", &WaitError{Reason: "waiting for a runner: " + err.Error()}
	}
	files, err := d.sendFiles(ctx, t, r)
	if err != nil {
		return "", "", &WaitError{Reason: "waiting for a runner: " + err.Error()}
	}
	ds := r.Disk
	task := Task{Attachments: files, HubTodoID: t.ID, HubProjectID: p.ID, Title: t.Title, Prompt: t.Prompt, Model: t.Model, Feedback: t.Feedback,
		Fresh: t.Runner != r.ID, Disk: &ds, StartNow: t.StartNow, Rejoin: t.Rejoin && t.Runner == r.ID, TakesDone: true, Retries: true,
		For: t.WorkFor(), CapUSD: model.TaskCap(p, t), SpentUSD: t.CostUSD, LiveCommit: t.LiveCommit, LiveConflicts: t.LiveConflicts}
	if len(p.AgentOrder()) > 1 {
		// The project falls back to other agents: the runner runs this
		// one, not the project's own (an older runner runs that).
		task.Agent = runWith
	}
	if parent != nil {
		task.BuildsOn = parent.ID
		if t.Runner == "" && parent.Runner != r.ID && d.Note != nil {
			why := "ran on another runner, which can't take this one now"
			if parent.Runner == "" {
				why = "has no Claude session on a runner"
			}
			d.Note(t, "⚠ the task this builds on "+why+": this one starts a fresh Claude session with the full task")
		}
	}
	var acc Accepted
	if err := d.Fleet.Call(ctx, r.ID, http.MethodPost, "/api/hub/tasks", task, &acc); err != nil {
		reason := "waiting for a runner: " + err.Error()
		var ce *tunnel.CallError
		if errors.As(err, &ce) && ce.Status == http.StatusForbidden && strings.Contains(ce.Msg, NotLinked) {
			d.links.forget(r.ID, p.ID) // it forgot the project: link it again next time
		}
		if errors.As(err, &ce) && ce.Status == http.StatusBadRequest && strings.HasSuffix(ce.Msg, AlreadyMerged) && !task.Fresh {
			// An older runner: it merged the task while the hub had it
			// queued. It doesn't say the commit; its next report may.
			ts := StateOf(t) // the hub's own news of it, as the runner says nothing more
			ts.HubTodoID, ts.ID, ts.Status, ts.Error = t.ID, t.RemoteID, model.StatusMerged, ""
			return "", "", d.settle(r, t, ts)
		}
		if errors.As(err, &ce) && ce.Status == http.StatusInsufficientStorage && d.Note != nil && reason != t.Waiting {
			d.Note(t, "⏸ "+err.Error()) // it filled up since its last report
		}
		return "", "", &WaitError{Reason: reason}
	}
	if acc.ID == "" {
		return "", "", &WaitError{Reason: "waiting for a runner: " + r.Name + " didn't take the task"}
	}
	if acc.Done != nil && !task.Fresh {
		ts := *acc.Done
		ts.HubTodoID = t.ID
		if ts.ID == "" {
			ts.ID = acc.ID
		}
		return "", "", d.settle(r, t, ts)
	}
	if d.Store != nil {
		if _, err := d.Store.UpdateTodo(t.ID, func(x *model.Todo) error {
			x.RunWith(runWith)
			// Reports of it built before r took it (in review, say, before it
			// was sent back to Claude) are old news. Set, not raised: a fresh
			// copy, or another runner, counts its revisions anew (0 from an
			// older runner, whose reports apply as they come).
			x.RunnerRev = acc.Rev
			return nil
		}); err != nil {
			slog.Warn("dispatch: recording the task's agent", "todo", t.ID, "err", err)
		}
	}
	if fellBack != "" {
		d.note(t, "↪ "+fellBack+r.Name+".")
	}
	if d.Note != nil {
		verb := "sent to runner "
		if acc.Resumed {
			verb = "continuing on runner "
		}
		line := "→ " + verb + r.Name
		if first := p.AgentName(); runWith != first {
			line += " with " + agent.Title(runWith) + ", next in the project's agent order: no runner has " + agent.Title(first) + " ready"
		}
		d.Note(t, line)
	}
	return r.ID, acc.ID, nil
}

// agentFor picks, of order (the agents work of p may run on, in order),
// the one the work for users runs with, and returns p for it
// (model.Project.OnAgent): the first that some runner which may take the
// work (only runOn, if set) has ready with every feature in need
// (tunnel.Runner.AgentReady). When none has, it is the first such a runner
// has with need at all (offline, say), so the work waits for it as it would
// without a fallback; ok is false when there is none of those either. With
// one agent it is that one, whatever it has: work without a fallback waits
// for its agent, as it always did.
func (d *Dispatcher) agentFor(p model.Project, users []int64, runOn string, order, need []string) (on model.Project, name string, ok bool) {
	if len(order) <= 1 {
		name = p.AgentName()
		if len(order) == 1 {
			name = order[0]
		}
		return p.OnAgent(name), name, true
	}
	list := d.Fleet.List()
	has := func(name string, ready bool) bool {
		return slices.ContainsFunc(tunnel.Serving(list, p.OnAgent(name)), func(r tunnel.Runner) bool {
			if may, _ := r.WorksFor(users); !may || runOn != "" && r.ID != runOn {
				return false
			}
			if ready {
				return r.AgentReady(name, need)
			}
			return r.AgentHas(name, need)
		})
	}
	for _, ready := range []bool{true, false} {
		for _, n := range order {
			if has(n, ready) {
				return p.OnAgent(n), n, true
			}
		}
	}
	return p.OnAgent(order[0]), order[0], false
}

// pick chooses the runner for t among p's, or says why there is none (and,
// in full, why runners with too little disk space don't start it). parent
// is the task t builds on (nil: none): a task starting out prefers the
// runner that has its Claude session. fellBack is set when the runner
// lacks t's Prefers labels as t waited for one long enough
// (preferred): the start of its log line, to end with the runner's name.
//
// It is a pipeline: eligible keeps the runners that may take t at all,
// unavailable drops those that can't take it now, preferred keeps those
// with t's Prefers labels while it waits for one, and prefer ranks the
// rest.
func (d *Dispatcher) pick(p model.Project, t model.Todo, parent *model.Todo) (*tunnel.Runner, string, string, string) {
	users := t.WorkFor()
	runners, notFor, reason := d.eligible(tunnel.Serving(d.Fleet.List(), p), t, users)
	if reason != "" {
		return nil, reason, "", ""
	}
	limits := map[string]int{} // runner id → how many tasks it may have at once now
	limit := func(r tunnel.Runner) int {
		if n, ok := limits[r.ID]; ok {
			return n
		}
		return r.Limit()
	}
	// runner id → tasks in progress or being sent to it (of every project,
	// and of p's alone), counted once for this pick
	load, mine := d.claimedLoads(p.ID)
	var cands []tunnel.Runner
	var why, full []string
	for _, r := range runners {
		var pace GroupPace
		if d.Pacer != nil && active(r) {
			pace = d.Pacer.For(r)
			if n := pace.Slots[r.ID]; n > 0 {
				limits[r.ID] = n
			}
		}
		msg, isFull := unavailable(r, pace, load[r.ID], limit(r), t)
		if msg == "" && p.MaxPerRunner > 0 && mine[r.ID] >= p.MaxPerRunner {
			msg = fmt.Sprintf("%s runs %d of this project's tasks (the most for one runner)", r.Name, mine[r.ID])
		}
		switch {
		case msg == "":
			cands = append(cands, r)
		case isFull:
			why, full = append(why, msg), append(full, msg)
		default:
			why = append(why, msg)
		}
	}
	if len(cands) == 0 {
		if len(why) == 0 {
			return nil, d.noRunnerFor(p, users, notFor), "", ""
		}
		return nil, waitReason(append(why, notFor...)), strings.Join(full, "; "), ""
	}
	cands, reason, fellBack := preferred(p, t, runners, cands, time.Now())
	if len(cands) == 0 {
		return nil, reason, "", ""
	}
	return prefer(cands, t, parent, load, limit, usageLevels(d.Fleet.List(), cands, time.Now())), "", "", fellBack
}

// PreferWaitNote starts the waiting reason of a task that waits for a free
// runner with its Prefers labels (the web client looks for it).
const PreferWaitNote = "waiting for a preferred runner with "

// preferred keeps, of cands (the runners free to start t now, of runners,
// those that may take it), the ones with all of t's Prefers labels
// (model.Todo.Prefers). When none has them, t waits for one (reason says
// so), until it has waited model.PreferWaitFor since it was queued; after
// that every one of cands may take it, and fellBack says why for its log.
// A task with Start now, or no Prefers, keeps cands as they are. A waiting
// task holds no runner back: the others go on to take other tasks.
func preferred(p model.Project, t model.Todo, runners, cands []tunnel.Runner, now time.Time) (keep []tunnel.Runner, reason, fellBack string) {
	if len(t.Prefers) == 0 || t.StartNow {
		return cands, "", ""
	}
	has := func(r tunnel.Runner) bool { return model.LabelsMatch(r.AllLabels(), t.Prefers) }
	if keep = slices.DeleteFunc(slices.Clone(cands), func(r tunnel.Runner) bool { return !has(r) }); len(keep) > 0 {
		return keep, "", ""
	}
	labels := model.ShowLabels(t.Prefers)
	wait := model.PreferWaitFor(p, t)
	since := t.CreatedAt
	if t.QueuedAt != nil {
		since = *t.QueuedAt
	}
	if now.Sub(since) < wait {
		reason = PreferWaitNote + labels + " (runs on any runner after " + model.WaitText(wait) + ")"
		if !slices.ContainsFunc(runners, has) {
			reason += "; none of the project's runners has " + labels
		}
		return nil, reason, ""
	}
	return cands, "", "No free runner with " + labels + " for " + model.WaitText(wait) + "; running on "
}

// usageStep is how far apart (as a share of a window) two accounts' usage
// must be for the lower one to win over load: usage counts in steps of 10
// points, so 41% and 43% are the same step and the less busy runner takes
// the task, while 15% beats 45% however busy the runners are.
const usageStep = 10

// noUsage is the usage level of a runner whose account hasn't reported its
// usage (it just started, or runs Claude with an API key): after every
// account that has.
const noUsage = math.MaxInt

// usageLevels is, for each of cands (by id), its Claude account's usage as
// a step of usageStep points (usage.Snapshot.Used), or noUsage. Runners on
// one account share its usage: each gets the freshest report of any of
// them, grouped as the hub paces them (Group; all is every runner).
func usageLevels(all, cands []tunnel.Runner, now time.Time) map[string]int {
	levels := make(map[string]int, len(cands))
	for _, r := range cands {
		var u *usage.Snapshot
		for _, x := range Group(all, r) {
			if s := reportedUsage(x); s != nil && (u == nil || s.UpdatedAt.After(u.UpdatedAt)) {
				u = s
			}
		}
		levels[r.ID] = noUsage
		if u != nil {
			levels[r.ID] = int(u.Used(now)*100) / usageStep
		}
	}
	return levels
}

// eligible keeps those of runners (the ones serving t's project) that may
// do t's work: its creator's and starter's own, or shared ones
// (tunnel.Runner.WorksFor), and only the one t is set to run on, if any.
// notFor says why the others may not. reason is set when t is set to run
// on a runner that can't take it, so no other runner may either.
func (d *Dispatcher) eligible(runners []tunnel.Runner, t model.Todo, users []int64) (cands []tunnel.Runner, notFor []string, reason string) {
	cands = slices.DeleteFunc(slices.Clone(runners), func(r tunnel.Runner) bool {
		ok, why := r.WorksFor(users)
		if !ok {
			notFor = append(notFor, why)
		}
		return !ok
	})
	if t.RunOn == "" {
		return cands, notFor, ""
	}
	// The task was set to run on one runner: only that one may take it.
	if i := slices.IndexFunc(cands, func(r tunnel.Runner) bool { return r.ID == t.RunOn }); i >= 0 {
		return cands[i : i+1], notFor, ""
	}
	r, ok := d.Fleet.Get(t.RunOn)
	switch {
	case !ok:
		return nil, notFor, "no runner: the runner this task is set to run on was revoked; pick another in the task"
	case !slices.ContainsFunc(runners, func(x tunnel.Runner) bool { return x.ID == t.RunOn }):
		return nil, notFor, "no runner: the runner this task is set to run on no longer has the labels this project runs on; pick another in the task"
	}
	_, why := r.WorksFor(users)
	return nil, notFor, "no runner: " + why + "; pick another in the task"
}

// unavailable says why runner r can't start t now ("": it can), given its
// account's pace, the busy tasks it has and how many it may have at once.
// full is set when the reason is that its disk is too full.
func unavailable(r tunnel.Runner, pace GroupPace, busy, limit int, t model.Todo) (why string, full bool) {
	if why, full := runnerDown(r, t.StartNow); why != "" {
		return why, full
	}
	switch {
	case pace.Stop != "":
		// Its account's: every runner on it waits.
		return r.Name + "'s Claude account is paused (" + pace.Stop + ")", false
	case pace.Waiting() && !t.StartNow: // Start now: only the pace holds it back
		return r.Name + " is " + lowerFirst(pace.Pace.Reason()), false
	case busy >= limit:
		return fmt.Sprintf("%s is busy (%d of %d tasks)", r.Name, busy, limit), false
	}
	return "", false
}

// runnerDown says why runner r, by its own state, takes no work now ("":
// it may): offline, updating, paused, starting up, its queue paused or its
// disk too full. startNow is set for work started with Start now, which a
// queue paused only for the pace doesn't hold back. full is set when the
// reason is that its disk is too full. Every kind of work checks this; a
// task also checks its account's pace and the runner's busy limit
// (unavailable).
func runnerDown(r tunnel.Runner, startNow bool) (why string, full bool) {
	switch {
	case !r.Online:
		return r.Name + " is offline", false
	case r.Update != nil:
		return r.Name + " is updating", false
	case r.Paused:
		return r.Name + " is paused", false
	case starting(r):
		// Its account, and so its pace, isn't known yet: it reports them
		// in a moment.
		return r.Name + " is starting up", false
	case r.Reported != nil && r.Reported.Usage != nil && r.Reported.Usage.Paused && !(startNow && r.Reported.Usage.PaceOnly()):
		msg := r.Name + " has paused its queue"
		if r.Reported.Usage.Reason != "" {
			msg += " (" + r.Reported.Usage.Reason + ")"
		}
		return msg, false
	case r.DiskFull:
		return tooFull(r), true
	}
	return "", false
}

// prefer chooses among cands, the runners free to start t: the one that
// has t's worktree and session, else (for a task starting out) the one
// that has parent's, whatever its account's usage; else the one with the
// most free capacity (the smallest share of its limit in use), so tasks
// started together spread across the runners rather than fill one while
// another sits idle; of those, the one on the Claude account with the
// lowest usage level (usageLevels: runners with no report last), then the
// one with the most free slots.
func prefer(cands []tunnel.Runner, t model.Todo, parent *model.Todo, load map[string]int, limit func(tunnel.Runner) int, level map[string]int) *tunnel.Runner {
	// The runner that has the task's worktree and session continues it.
	if i := slices.IndexFunc(cands, func(r tunnel.Runner) bool { return r.ID == t.Runner }); i >= 0 {
		return &cands[i]
	}
	if t.Runner == "" && parent != nil && parent.Runner != "" {
		if i := slices.IndexFunc(cands, func(r tunnel.Runner) bool { return r.ID == parent.Runner }); i >= 0 {
			return &cands[i]
		}
	}
	// A runner whose doctor found a tool of the project's commands missing
	// comes last: its tasks would fail when they run it (tunnel/doctor.go).
	lacks := func(r tunnel.Runner) bool { return len(r.MissingFor(t.ProjectID)) > 0 }
	best := slices.MinFunc(cands, func(a, b tunnel.Runner) int {
		if la, lb := lacks(a), lacks(b); la != lb {
			if la {
				return 1
			}
			return -1
		}
		if c := cmp.Compare(load[a.ID]*limit(b), load[b.ID]*limit(a)); c != 0 {
			return c // the least loaded, relative to its limit
		}
		if c := cmp.Compare(level[a.ID], level[b.ID]); c != 0 {
			return c // the account with spare usage
		}
		return cmp.Compare(limit(b)-load[b.ID], limit(a)-load[a.ID]) // the most free slots
	})
	return &best
}

// PaceWait is why queued task t of p waits for the weekly pace (the
// runners' reasons), or "" when the pace isn't what holds it back: no
// runner takes it now, and one would if the user started it now (see
// model.Todo.StartNow). t's own StartNow doesn't count.
func (d *Dispatcher) PaceWait(p model.Project, t model.Todo) string {
	if t.CreatedBy == 0 && t.RunBy == 0 && d.Store != nil {
		t.RunBy = d.Store.DashWorkFor(t) // as Claim will give it
	}
	t.StartNow = false
	t.Prefers = nil // Start now drops them too, but waiting for them isn't the pace
	p, _, _ = d.agentFor(p, t.WorkFor(), t.RunOn, p.AgentOrder(), model.TaskNeeds)
	r, reason, _, _ := d.pick(p, t, nil)
	if r != nil {
		return ""
	}
	t.StartNow = true
	if r, _, _, _ := d.pick(p, t, nil); r == nil {
		return ""
	}
	return reason
}

// starting reports whether runner r just started and hasn't yet asked
// Claude Code which account it is on, so the hub can't pace it with its
// account (and the hub has no earlier report of it to go by: see
// tunnel.Hub.ServeReport). An older runner, which doesn't report Claude
// Code at all, never is.
func starting(r tunnel.Runner) bool {
	if r.Reported == nil || r.Reported.Claude == nil {
		return false
	}
	c := r.Reported.Claude
	return c.CheckedAt.IsZero() && c.Version == "" && c.Account == nil
}

// tooFull says why runner r, below its minimum free disk space, doesn't
// start a task: "runner X has only 1.2 GB free …".
func tooFull(r tunnel.Runner) string {
	if r.Reported != nil && r.Reported.Disk != nil {
		if v, ok := r.Disk.TooFull(*r.Reported.Disk); ok {
			return disk.FullMessage(r.Name, v, r.Disk.MinFree())
		}
	}
	return "runner " + r.Name + " is low on disk space"
}

// noRunnerFor says why no runner of p's may take work for users
// (model.Todo.WorkFor): none with p's labels is one that may. It checks
// whose runners may first, then the labels, and says every reason at once,
// so following its advice gets the work running. notFor are the reasons of
// the runners with p's labels that may not (tunnel.Runner.WorksFor).
//
// "no runner of alice's has the labels …" (the board's Needs your runner
// matches it); for work that is no one's (Dash's own) "no runner that takes
// other members' tasks has the labels …"; and for a run for two members
// (one started another's task) that it needs a shared runner, as one
// member's own runner only takes their tasks.
func (d *Dispatcher) noRunnerFor(p model.Project, users []int64, notFor []string) string {
	labels := model.ShowLabels(p.RunnerLabels())
	var names []string
	for _, u := range users {
		if u <= 0 {
			names = nil
			break
		}
		names = append(names, d.username(u))
	}
	// Whether any of the org's runners, whatever its labels, may take it.
	may := slices.ContainsFunc(d.Fleet.List(), func(r tunnel.Runner) bool {
		ok, _ := r.WorksFor(users)
		return r.OrgID() != 0 && r.OrgID() == p.OrgID && ok
	})
	var head, fix string
	switch len(names) {
	case 0:
		head = "no runner that takes other members' tasks has the labels " + labels
		if !may {
			fix = "there is no shared runner: ask an admin for one"
		}
	case 1:
		head = "no runner of " + names[0] + "'s has the labels " + labels
		if !may {
			fix = names[0] + " has no runner: Runners → Add a runner, or ask an admin for a shared one"
		}
	default:
		head = "needs a runner with the labels " + labels + " that takes both " + strings.Join(names, "'s and ") + "'s tasks (a shared runner)"
		if !may {
			fix = "there is no shared runner: ask an admin for one"
		}
	}
	if may {
		fix = "give one that takes these tasks those labels in Runners, or change them in Project settings → Agent & runners"
	} else if len(model.MissingLabels(nil, p.RunsOn)) > 0 {
		fix += ", and give it those labels"
	}
	return "waiting: " + strings.Join(append([]string{head, fix}, notFor...), "; ")
}

// username is user uid's username, for messages ("user <id>" when unknown).
func (d *Dispatcher) username(uid int64) string {
	if d.Store != nil {
		if u, err := d.Store.Accounts().User(uid); err == nil && u.Username != "" {
			return u.Username
		}
	}
	return fmt.Sprintf("user %d", uid)
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

// Reply is the hub's answer to runner id's report: how it paces it
// (without a Pacer: it paces itself), and its disk settings.
func (d *Dispatcher) Reply(id string) any {
	r, ok := d.Fleet.Get(id)
	if !ok {
		return nil
	}
	s := r.Disk
	shared := r.Shared
	reply := Reply{Disk: &s, Shared: &shared}
	if d.Pacer != nil {
		p := d.Pacer.For(r).RunnerPace(r)
		reply.Pace = &p
	}
	return reply
}

// Busy is how many tasks runner id is working on for the hub.
func (d *Dispatcher) Busy(id string) int {
	return d.Loads()[id]
}

// Loads is Busy for every runner at once (runner id → tasks in progress):
// one walk of the store, for code that weighs several runners.
func (d *Dispatcher) Loads() map[string]int {
	return d.Store.RunnerLoad(model.StatusInProgress)
}

// Working is how many of the hub's tasks runner id is running or merging
// (Works): it updates itself only at 0 (tunnel.Hub.RunUpdates), or once the
// update has waited long enough to ask the runner anyway.
func (d *Dispatcher) Working(id string) int {
	w := d.WorkOf(id)
	return w.Running + w.Merging
}

// Work is a runner's tasks that Working counts, apart: Running in progress
// and Merging in its merge queue. A merging task whose pull request is open
// on GitHub waits there (on its checks, a review, a person to merge it),
// not on the runner, so it isn't counted: the runner holds up nothing for
// it (see api.Server.busyTasks).
type Work struct{ Running, Merging int }

// Works is Work for every runner at once (runner id → work; runners with
// none are left out): one walk of the store, for a list of runners.
func (d *Dispatcher) Works() map[string]Work {
	load := d.Store.RunnerLoadWhere(func(t *model.Todo) bool { return !onPullRequest(t) },
		model.StatusInProgress, model.StatusMerging)
	out := map[string]Work{}
	for id, n := range load[model.StatusInProgress] {
		w := out[id]
		w.Running = n
		out[id] = w
	}
	for id, n := range load[model.StatusMerging] {
		w := out[id]
		w.Merging = n
		out[id] = w
	}
	return out
}

// onPullRequest reports whether merging task t waits on its open pull
// request rather than on its runner's merge queue.
func onPullRequest(t *model.Todo) bool {
	return t.Status == model.StatusMerging && t.PR != nil && t.WaitsOnGitHub()
}

// WorkOf is Works for runner id alone.
func (d *Dispatcher) WorkOf(id string) Work { return d.Works()[id] }

// Report applies runner id's report (the body of its POST /runner/report).
// It changes only tasks the hub sent to that runner, in the runner's org.
func (d *Dispatcher) Report(id string, body []byte) error {
	r, ok := d.Fleet.Get(id)
	if !ok {
		return errors.New("unknown runner")
	}
	var rep Report
	if err := json.Unmarshal(body, &rep); err != nil {
		return fmt.Errorf("bad report: %w", err)
	}
	for _, ts := range rep.Tasks {
		d.apply(r, ts)
	}
	d.reconcile(r, rep)
	for _, p := range rep.Pushes {
		d.pushed(r, p)
	}
	if rep.Checkouts != nil {
		d.setCheckouts(r, *rep.Checkouts)
	}
	for _, pid := range rep.Procs {
		d.procsChanged(r, pid)
	}
	d.setPermissions(r, rep.Permissions)
	if rep.Previews != nil && d.OnPreviews != nil {
		d.OnPreviews(r, *rep.Previews)
	}
	if fresh, ok := d.Fleet.Get(id); ok {
		if rep.Disk != nil {
			d.checkDisk(fresh)
		}
		// Whose work it takes, as it says now how Claude signs in.
		d.migrateShared(fresh)
		if fresh, ok = d.Fleet.Get(id); ok {
			if takes, _ := fresh.TakesOthers(); !takes {
				d.StopOthersWork(id)
			}
		}
	}
	if d.Kick != nil {
		d.Kick() // a slot may have come free, or the usage limit lifted
	}
	return nil
}

// pushed passes runner r's push on to the project's other online runners,
// so they fetch it at once rather than at their next poll. News about a
// project r isn't linked to (or of another org) is dropped, and so is news
// the hub passed on already: runners resend pushes when a report failed.
func (d *Dispatcher) pushed(r tunnel.Runner, push Push) {
	if push.HubProjectID == "" || push.Branch == "" || !gitops.IsSHA(push.SHA) {
		return
	}
	p, err := d.Store.GetProject(push.HubProjectID)
	if err != nil || !r.Serves(p) {
		return
	}
	key := [2]string{p.ID, push.Branch}
	d.originMu.Lock()
	if d.origin == nil {
		d.origin = map[[2]string]string{}
	}
	if d.origin[key] == push.SHA {
		d.originMu.Unlock()
		return
	}
	d.origin[key] = push.SHA
	d.originMu.Unlock()
	msg := OriginMoved{Branch: push.Branch, SHA: push.SHA}
	path := strings.Replace(OriginMovedPath, "{hpid}", url.PathEscape(p.ID), 1)
	for _, o := range tunnel.Serving(d.Fleet.List(), p) {
		if o.ID == r.ID || !o.Online {
			continue // it knows; an offline runner fetches when it comes back
		}
		id := o.ID
		d.fanouts.Add(1)
		go func() {
			defer d.fanouts.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := d.Fleet.Call(ctx, id, http.MethodPost, path, msg, nil); err != nil {
				slog.Info("tell runner origin moved", "runner", o.Name, "project", p.Name, "err", err)
			}
		}()
	}
}

// setCheckouts replaces what the hub knows of runner r's checkouts behind
// origin, and tells the dashboards of each project whose list changed.
func (d *Dispatcher) setCheckouts(r tunnel.Runner, states []CheckoutState) {
	now := time.Now()
	news := map[string]bool{}
	d.originMu.Lock()
	if d.checkouts == nil {
		d.checkouts = map[string]map[string]model.Checkout{}
	}
	seen := map[string]bool{}
	for _, cs := range states {
		if cs.Behind <= 0 || seen[cs.HubProjectID] {
			continue
		}
		p, err := d.Store.GetProject(cs.HubProjectID)
		if err != nil || !r.Serves(p) {
			continue
		}
		seen[p.ID] = true
		c := model.Checkout{Runner: r.ID, RunnerName: r.Name, Branch: cs.Branch, Behind: cs.Behind, Ahead: cs.Ahead, Stuck: cs.Stuck,
			DashOwned: cs.DashOwned, Since: now}
		byRunner := d.checkouts[p.ID]
		if byRunner == nil {
			byRunner = map[string]model.Checkout{}
			d.checkouts[p.ID] = byRunner
		}
		if old, ok := byRunner[r.ID]; ok {
			c.Since = old.Since
			if old == c {
				continue
			}
		}
		byRunner[r.ID] = c
		news[p.ID] = true
	}
	for pid, byRunner := range d.checkouts {
		if _, ok := byRunner[r.ID]; ok && !seen[pid] {
			delete(byRunner, r.ID)
			news[pid] = true
		}
	}
	d.originMu.Unlock()
	for pid := range news {
		d.publishCheckouts(pid)
	}
}

// forgetCheckouts drops runner id's checkouts (it was revoked).
func (d *Dispatcher) forgetCheckouts(id string) {
	var news []string
	d.originMu.Lock()
	for pid, byRunner := range d.checkouts {
		if _, ok := byRunner[id]; ok {
			delete(byRunner, id)
			news = append(news, pid)
		}
	}
	d.originMu.Unlock()
	for _, pid := range news {
		d.publishCheckouts(pid)
	}
}

// Checkouts lists the runners whose checkout of the hub's project
// projectID is behind origin, as they last reported, by runner name.
func (d *Dispatcher) Checkouts(projectID string) []model.Checkout {
	d.originMu.Lock()
	defer d.originMu.Unlock()
	out := []model.Checkout{}
	for id, c := range d.checkouts[projectID] {
		if r, ok := d.Fleet.Get(id); ok {
			c.RunnerName = r.Name
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b model.Checkout) int { return strings.Compare(a.RunnerName, b.RunnerName) })
	return out
}

func (d *Dispatcher) publishCheckouts(projectID string) {
	if d.Pub == nil {
		return
	}
	d.Pub.Publish(model.Event{Type: model.EvCheckouts, ProjectID: projectID, Data: d.Checkouts(projectID), Time: time.Now()})
}

// procsChanged tells the dashboards that the processes of project pid on
// runner r changed, so they list them again (the hub lists them from its
// runners, see api's listProcessesOnRunners). Only for a project of r's org
// linked to r.
func (d *Dispatcher) procsChanged(r tunnel.Runner, pid string) {
	d.projectEvent(r, pid, model.EvProcUpdated, nil)
}

// projectEvent publishes an event of type t about hub project pid, which
// runner r reported news of, if r is one of its runners.
func (d *Dispatcher) projectEvent(r tunnel.Runner, pid string, t model.EventType, data any) {
	if d.Pub == nil {
		return
	}
	p, err := d.Store.GetProject(pid)
	if err != nil || !r.Serves(p) {
		return
	}
	d.Pub.Publish(model.Event{Type: t, ProjectID: p.ID, Data: data, Time: time.Now()})
}

// hubStatus is the hub's status for a task the runner reports in s: queued
// on the runner still counts as running there.
func hubStatus(s model.TodoStatus) model.TodoStatus {
	switch s {
	case model.StatusQueued, model.StatusInProgress:
		return model.StatusInProgress
	case model.StatusDraft:
		return model.StatusFailed // canceled on the runner
	}
	return s
}

// safeLinks drops the links in ts that aren't pages on GitHub: the runner
// isn't trusted, and the hub's dashboard shows them (see
// model.IsGitHubWebURL).
func safeLinks(ts *TaskState) {
	if ts.PR != nil {
		pr := *ts.PR
		pr.URL = model.GitHubWebURL(pr.URL)
		pr.Checks = slices.Clone(pr.Checks)
		for i := range pr.Checks {
			pr.Checks[i].URL = model.GitHubWebURL(pr.Checks[i].URL)
		}
		ts.PR = &pr
	}
	if ts.Revert != nil {
		rv := *ts.Revert
		rv.PRURL = model.GitHubWebURL(rv.PRURL)
		ts.Revert = &rv
	}
}

// apply applies runner r's report about one of the hub's tasks.
func (d *Dispatcher) apply(r tunnel.Runner, ts TaskState) {
	_ = d.applyTask(r, ts, false)
}

// applyTask applies ts, what runner r says of a hub's task, and returns
// nil if the task changed. answer: ts is r's answer to the hub sending it
// the task again (see settle), not a report that may be stale.
func (d *Dispatcher) applyTask(r tunnel.Runner, ts TaskState, answer bool) error {
	safeLinks(&ts)
	p, err := d.Store.GetProject(projectOf(d.Store, ts.HubTodoID))
	if err != nil || p.OrgID != r.OrgID() {
		return store.ErrSkip
	}
	to := hubStatus(ts.Status)
	if ts.Status == model.StatusQueued && ts.Retry {
		// Its checks failed: it waits on the runner until the hub sends it
		// again, which it does when the project has a place.
		to = model.StatusQueued
	}
	var ours model.Todo // the task, if it is this runner's
	undo := false       // its revert conflicted just now
	adopted := false    // taken by the runner before the hub recorded it
	nt, err := d.Store.UpdateTodo(ts.HubTodoID, func(x *model.Todo) error {
		adopt := adopts(x, p, r, to)
		adopted, undo = false, false
		if adopt {
			now := time.Now()
			x.Runner, x.Waiting, x.Paused = r.ID, "", false
			x.StartedAt, x.FinishedAt = &now, nil
			x.RunnerRev = 0 // another runner's revisions, if any, say nothing of this one's
		}
		if x.Runner != r.ID || (x.RemoteID != "" && x.RemoteID != ts.ID) {
			return store.ErrSkip // sent elsewhere since, or never sent to this runner
		}
		ours = *x
		if ts.Rev > 0 && ts.Rev < x.RunnerRev {
			// Built before a newer report, or before the runner made a change
			// the hub asked for (approve, send back): old news.
			return store.ErrSkip
		}
		switch x.Status {
		case model.StatusQueued, model.StatusDraft:
			switch {
			case adopt:
				adopted = true
			case x.Status == model.StatusQueued && finishedThere(ts.Status, x.Rejoin || answer):
				// Its runner finished it while the hub had it queued to send
				// back (it lost touch with the runner for a moment).
			default:
				return store.ErrSkip // waiting to be sent (again)
			}
		case model.StatusMerged:
			var err error
			undo, err = applyMerged(x, ts)
			return err
		case model.StatusFailed:
			// Back from the dead only if the hub, not the runner, failed it:
			// the runner kept going while it was out of reach.
			if to == model.StatusInProgress && !strings.HasPrefix(x.Error, InterruptedPrefix) {
				return store.ErrSkip
			}
		}
		next, ok := nextStatus(*x, to)
		if x.Status == model.StatusInProgress && x.Paused && to == model.StatusFailed {
			// Paused on the hub, so its runner stopped it (keeping its
			// worktree and Claude session): it waits here, queued and
			// paused; resumed, it is sent again and continues there.
			next, ok = model.StatusQueued, true
		}
		if !ok {
			return store.ErrSkip
		}
		before := *x
		copyReport(x, ts, next, r.Name)
		if next == model.StatusQueued && x.Paused {
			x.Rejoin = false // the runner stopped it: it isn't still running there
		}
		if ts.Rev > x.RunnerRev {
			x.RunnerRev = ts.Rev // reports built before this one are old news now
		}
		if reflect.DeepEqual(before, *x) {
			return store.ErrSkip
		}
		return nil
	})
	if err != nil && !errors.Is(err, store.ErrSkip) && !errors.Is(err, store.ErrNotFound) {
		slog.Warn("apply runner report", "runner", r.Name, "todo", ts.HubTodoID, "err", err)
	}
	if adopted && err == nil && d.Note != nil {
		d.Note(nt, "→ running on runner "+r.Name+" (it reported the task before the hub recorded sending it)")
	}
	if ours.ID != "" {
		d.publishOutput(ours, ts)
	}
	if undo && d.Undo != nil {
		if t, err := d.Store.GetTodo(ts.HubTodoID); err == nil {
			d.Undo(t, ts.RevertConflict)
		}
	}
	return err
}

// adopts reports whether runner r, saying task x is now in status to (the
// hub's), takes it over: a task the runner took but the hub never recorded
// as sent (the hub stopped between the two) is the runner's, as sending it
// again would run it twice, on another runner or from scratch on this one.
func adopts(x *model.Todo, p model.Project, r tunnel.Runner, to model.TodoStatus) bool {
	if x.Status != model.StatusQueued || x.Runner != "" || x.RemoteID != "" || to != model.StatusInProgress || !r.Serves(p) {
		return false
	}
	ok, _ := r.WorksFor(x.WorkFor()) // never another member's work on a runner that doesn't take it
	return ok
}

// applyMerged applies ts to x, a merged task: it is done, and only a revert
// (or its conflict) may follow. undo: the revert conflicted just now. It
// returns store.ErrSkip if x didn't change.
func applyMerged(x *model.Todo, ts TaskState) (undo bool, err error) {
	if ts.Status != model.StatusMerged {
		return false, store.ErrSkip
	}
	before := *x
	if x.MergedCommit == "" {
		x.MergedCommit = ts.MergedCommit
	}
	if ts.Revert != nil {
		x.Revert, x.RevertConflict, x.Error = ts.Revert, nil, ""
	}
	if len(ts.RevertConflict) > 0 && len(x.RevertConflict) == 0 {
		x.RevertConflict, undo = ts.RevertConflict, true
	}
	if ts.Error != "" && ts.Revert == nil && !undo && len(x.RevertConflict) == 0 {
		x.Error = ts.Error // e.g. "Revert failed: …"
	}
	if reflect.DeepEqual(before, *x) {
		return undo, store.ErrSkip
	}
	return undo, nil
}

// nextStatus returns the status task x moves to when its runner reports
// status to (the hub's), and false if it can't move there.
func nextStatus(x model.Todo, to model.TodoStatus) (model.TodoStatus, bool) {
	if x.Status == to || model.CanTransition(x.Status, to) {
		return to, true
	}
	if to == model.StatusInProgress && model.CanTransition(x.Status, model.StatusQueued) {
		// Running again on the runner (back after an interruption, or sent
		// back to Claude there): queued here, the hub sends it to the same
		// runner, which answers that it is on it.
		return model.StatusQueued, true
	}
	return "", false
}

// hubConflicts are a runner's conflicts as the hub shows them: other tasks
// by the hub's ids (a task of the runner's own, not the hub's, by name only).
func hubConflicts(cs []model.Conflict) []model.Conflict {
	if len(cs) == 0 {
		return nil
	}
	out := make([]model.Conflict, len(cs))
	for i, c := range cs {
		c.TodoID, c.HubTodoID = c.HubTodoID, ""
		c.Files = append([]string(nil), c.Files...)
		out[i] = c
	}
	return out
}

// hubLinks are a hub's task's links, have, with what its runner reports,
// runner's: the hub records the task's active_work calls itself (the runner
// sends them to the hub), the runner the rest (conflicts, conflict notes),
// which come with the other tasks by the hub's ids (a task of the runner's
// own, not the hub's, by name only).
func hubLinks(have, runner []model.Link) []model.Link {
	var out []model.Link
	for _, l := range have {
		if l.Kind == model.LinkActiveWork {
			out = append(out, l)
		}
	}
	for _, l := range runner {
		if l.Kind == model.LinkActiveWork {
			continue
		}
		l.TodoID, l.HubTodoID = l.HubTodoID, ""
		out = append(out, l)
	}
	slices.SortStableFunc(out, func(a, b model.Link) int { return a.At.Compare(b.At) })
	if len(out) > model.MaxLinks {
		out = out[len(out)-model.MaxLinks:]
	}
	return model.CloneLinks(out)
}

// hubMergeStep is a runner's merge step for the hub: the task ahead by its
// hub id, and not named at all when it isn't one of the hub's tasks (it may
// be someone else's, such as the runner's owner's own).
func hubMergeStep(s *model.MergeStep) *model.MergeStep {
	if s == nil {
		return nil
	}
	cp := *s
	cp.Ahead = nil
	if s.Ahead != nil && s.Ahead.HubID != "" {
		cp.Ahead = &model.TaskRef{ID: s.Ahead.HubID, Name: s.Ahead.Name}
	}
	return &cp
}

// copyReport moves x to status to and copies onto it what its runner,
// runnerName, reports in ts.
func copyReport(x *model.Todo, ts TaskState, to model.TodoStatus, runnerName string) {
	from := x.Status
	x.Status = to
	x.Summary, x.CostUSD, x.Runs, x.Checks, x.PR = ts.Summary, ts.CostUSD, ts.Runs, ts.Checks, ts.PR
	x.CapHit = ts.CapHit // stopped at its cap there: Retry raises it here
	x.RunStats, x.AutoApproval = ts.RunStats, ts.AutoApproval
	x.Screenshots = ts.Screenshots
	x.DiffFiles, x.DiffAdd, x.DiffDel, x.NoChanges = ts.DiffFiles, ts.DiffAdd, ts.DiffDel, ts.NoChanges
	x.Conflicts = hubConflicts(ts.Conflicts)
	x.Links = hubLinks(x.Links, ts.Links)
	x.MergeStep = hubMergeStep(ts.MergeStep)
	x.RemoteID = ts.ID
	if to == model.StatusMerged {
		x.MergedCommit = ts.MergedCommit
	}
	if ts.Branch != "" {
		name := ts.Branch[strings.LastIndex(ts.Branch, "/")+1:]
		x.Worktree = &model.Worktree{Name: name, Branch: ts.Branch} // no Path: the files are on the runner
	}
	x.Error, x.Resumable = "", false
	x.Checking = to == model.StatusInProgress && ts.Checking
	x.Retry = to == model.StatusQueued && ts.Retry
	if to == model.StatusQueued {
		x.Resumable, x.Rejoin = true, true
	} else {
		x.Waiting = "" // e.g. finished on the runner while queued here
	}
	switch to {
	case model.StatusReview:
		x.Error = ts.Error // e.g. why an approved task wasn't merged after all
	case model.StatusFailed:
		x.Error, x.Resumable = ts.Error, ts.Session
		if ts.Status == model.StatusDraft {
			x.Error = "canceled on " + runnerName
		}
	}
	if from != to {
		switch to {
		case model.StatusReview, model.StatusFailed, model.StatusMerged:
			now := time.Now()
			x.FinishedAt = &now
		}
	}
}

// finishedThere reports whether a runner's news that a task the hub has
// queued is in status s (the runner's) moves it on: merged always (it is
// final, and the runner has it), and review, merging, failed or canceled
// when trusted, i.e. the hub queued it only to send it back to the runner
// that kept running it (model.Todo.Rejoin), or the runner says so in
// answer to the hub sending it. Otherwise it is old news about a task sent
// back to Claude or queued again on the hub.
func finishedThere(s model.TodoStatus, trusted bool) bool {
	switch s {
	case model.StatusMerged:
		return true
	case model.StatusReview, model.StatusMerging, model.StatusFailed, model.StatusDraft:
		return trusted
	}
	return false
}

// settle records ts, runner r's answer to the hub sending it queued task t
// again: it has finished t already (merged it, most often). It returns
// queue.ErrSettled once the task moved on, so it isn't sent again.
func (d *Dispatcher) settle(r tunnel.Runner, t model.Todo, ts TaskState) error {
	if err := d.applyTask(r, ts, true); err != nil {
		slog.Warn("record a task its runner finished", "runner", r.Name, "todo", t.ID, "status", ts.Status, "err", err)
		return &WaitError{Reason: "waiting for a runner: " + r.Name + " has this task " + string(ts.Status) + " already, which the hub couldn't record"}
	}
	if d.Note != nil {
		line := "✔ " + r.Name + " had this task " + string(hubStatus(ts.Status)) + " already"
		if ts.Status == model.StatusMerged && ts.MergedCommit != "" {
			line += " (commit " + gitops.ShortSHA(ts.MergedCommit) + ")"
		}
		if nt, err := d.Store.GetTodo(t.ID); err == nil {
			d.Note(nt, line)
		}
	}
	return queue.ErrSettled
}

// publishOutput streams what task t printed on its runner to the hub's
// dashboards, as todo.event and todo.output events like a task run here.
func (d *Dispatcher) publishOutput(t model.Todo, ts TaskState) {
	if d.Pub == nil {
		return
	}
	for _, ev := range ts.Events {
		d.Pub.Publish(model.Event{Type: model.EvTodoEvent, ProjectID: t.ProjectID, TodoID: t.ID, Data: ev, Time: ev.At})
	}
	if ts.Output != "" {
		d.Pub.Publish(model.Event{Type: model.EvTodoOutput, ProjectID: t.ProjectID, TodoID: t.ID, Data: ts.Output, Time: time.Now()})
	}
}

func projectOf(st *store.Store, todoID string) string {
	t, err := st.GetTodo(todoID)
	if err != nil {
		return ""
	}
	return t.ProjectID
}

// State is told when runner id comes online or goes offline. Gone for
// longer than Grace, its running tasks fail, ready to be queued again.
func (d *Dispatcher) State(id string, online bool) {
	// A runner that comes back may have restarted, or lost a project:
	// its projects are linked again before they are next used.
	d.links.forget(id, "")
	d.forgetMissing(id) // reports from before don't count toward a task missing from it
	d.mu.Lock()
	if d.timers == nil {
		d.timers = map[string]*time.Timer{}
	}
	d.stopTimerLocked(id)
	if !online {
		// Its requests can't be answered while it is gone; it reports
		// those still waiting when it is back.
		d.setPermissions(tunnel.Runner{ID: id}, nil)
	}
	if !online && !d.stopped {
		grace := d.Grace
		if grace <= 0 {
			grace = DefaultGrace
		}
		d.graces.Add(1)
		var tm *time.Timer
		tm = time.AfterFunc(grace, func() {
			defer d.graces.Done()
			d.mu.Lock()
			if d.timers[id] == tm {
				delete(d.timers, id)
			}
			d.mu.Unlock()
			if r, ok := d.Fleet.Get(id); ok && r.Online {
				return
			}
			d.interrupt(id, "went offline mid-task (asleep or disconnected)", true)
		})
		d.timers[id] = tm
	}
	d.mu.Unlock()
	if online && d.Kick != nil {
		d.Kick()
	}
}

// stopTimerLocked stops runner id's offline grace timer, if one is armed.
// The caller holds d.mu.
func (d *Dispatcher) stopTimerLocked(id string) {
	t := d.timers[id]
	if t == nil {
		return
	}
	if t.Stop() {
		d.graces.Done() // it won't run: its callback won't say it is done
	}
	delete(d.timers, id)
}

// Stop stops the offline grace timers, arms none from now on, and waits
// for those already running. Called before the store closes (tests), so no
// timer reads or writes it afterwards.
func (d *Dispatcher) Stop() {
	d.mu.Lock()
	d.stopped = true
	for id := range d.timers {
		d.stopTimerLocked(id)
	}
	d.mu.Unlock()
	d.graces.Wait()
}

// Revoked is told when runner id is revoked: it is gone from the fleet, so
// it works on no project any more, and its running tasks fail.
func (d *Dispatcher) Revoked(id string) {
	d.mu.Lock()
	d.stopTimerLocked(id)
	d.mu.Unlock()
	d.forgetDisk(id)
	d.links.forget(id, "")
	d.forgetMissing(id)
	d.interrupt(id, "its runner was revoked", false)
	d.forgetCheckouts(id)
	d.setPermissions(tunnel.Runner{ID: id}, nil)
	if d.Kick != nil {
		d.Kick()
	}
}

// interrupt fails the tasks runner id is running or merging. A merge the
// runner finishes after all still counts: its report moves the task on
// (see apply), and approving it again once the runner is back retries it.
func (d *Dispatcher) interrupt(id, why string, resumable bool) {
	name := id
	if r, ok := d.Fleet.Get(id); ok {
		name = r.Name
	}
	msg, mergingNote := InterruptedPrefix+why, ""
	if resumable {
		msg = InterruptedPrefix + name + " " + why
		mergingNote = " while merging; approve it again once it is back"
	}
	for _, t := range d.Store.ListTodos("", model.StatusInProgress, model.StatusMerging) {
		if t.Runner == id {
			d.interruptTask(t, id, msg, mergingNote, resumable)
		}
	}
}

// interruptTask fails task t, which runner id is running or merging, with
// msg (mergingNote added for a merge), unless it moved on meanwhile.
// Resumable, it may continue on the runner when queued again; otherwise it
// starts over, anywhere.
func (d *Dispatcher) interruptTask(t model.Todo, id, msg, mergingNote string, resumable bool) {
	nt, err := d.Store.UpdateTodo(t.ID, func(x *model.Todo) error {
		if (x.Status != model.StatusInProgress && x.Status != model.StatusMerging) || x.Runner != id || x.RemoteID != t.RemoteID {
			return store.ErrSkip
		}
		merging := x.Status == model.StatusMerging
		now := time.Now()
		x.Status, x.Error, x.FinishedAt = model.StatusFailed, msg, &now
		// Claude's work is done in a merging task: there is no session
		// to continue, only the merge to approve again.
		x.Resumable = resumable && x.RemoteID != "" && !merging
		if merging {
			x.Error += mergingNote
		}
		if !resumable {
			x.Runner, x.RemoteID = "", "" // nothing to continue: start over elsewhere
		}
		return nil
	})
	if err == nil && d.Note != nil {
		d.Note(nt, "✖ "+msg)
	}
}

// Start arms the offline grace of every runner that has tasks running or
// merging but isn't connected (the hub just started): they fail unless it
// comes back.
func (d *Dispatcher) Start() {
	seen := map[string]bool{}
	for _, t := range d.Store.ListTodos("", model.StatusInProgress, model.StatusMerging) {
		if t.Runner == "" || seen[t.Runner] {
			continue
		}
		seen[t.Runner] = true
		if r, ok := d.Fleet.Get(t.Runner); !ok {
			d.interrupt(t.Runner, "its runner was revoked", false)
		} else if !r.Online {
			d.State(r.ID, false)
		}
	}
}

// ---- permission requests of tasks on runners ----

// permGone is the Decision of a runner's request that the hub stops
// showing without having answered it: it was answered on the runner, its
// task ended, or the runner went away.
const permGone = "gone"

// setPermissions replaces the permission requests runner r reported as
// waiting, keeping those of tasks the hub sent r, in r's org, and tells the
// dashboards of each request that came or went.
func (d *Dispatcher) setPermissions(r tunnel.Runner, ps []Permission) {
	d.permMu.Lock()
	for id, at := range d.answered {
		if time.Since(at) > answeredFor {
			delete(d.answered, id)
		}
	}
	answered := maps.Clone(d.answered)
	d.permMu.Unlock()
	now := map[string]perm.Request{}
	for _, p := range ps {
		if p.ID == "" || len(now) >= 200 {
			continue
		}
		if _, ok := answered[p.ID]; ok {
			continue
		}
		t, err := d.Store.GetTodo(p.HubTodoID)
		if err != nil || t.Runner != r.ID || t.Status != model.StatusInProgress {
			continue
		}
		pr, err := d.Store.GetProject(t.ProjectID)
		if err != nil || pr.OrgID != r.OrgID() {
			continue
		}
		input := p.Input
		if !json.Valid(input) {
			input = json.RawMessage("{}")
		}
		now[p.ID] = perm.Request{ID: p.ID, TodoID: t.ID, ProjectID: t.ProjectID, OrgID: pr.OrgID,
			Tool: p.Tool, Input: input, Created: p.Created}
	}
	d.permMu.Lock()
	if d.perms == nil {
		d.perms = map[string]map[string]perm.Request{}
	}
	was := d.perms[r.ID]
	if len(now) == 0 {
		delete(d.perms, r.ID)
	} else {
		d.perms[r.ID] = now
	}
	d.permMu.Unlock()
	for id, q := range was {
		if _, ok := now[id]; !ok {
			q.Decision = permGone
			d.publishPermission(q)
		}
	}
	for id, q := range now {
		if _, ok := was[id]; !ok {
			d.publishPermission(q)
		}
	}
}

func (d *Dispatcher) publishPermission(q perm.Request) {
	if d.Pub != nil {
		d.Pub.Publish(model.Event{Type: model.EvPermission, ProjectID: q.ProjectID, TodoID: q.TodoID, Data: q, Time: time.Now()})
	}
}

// Permissions lists the permission requests waiting on runners, with the
// hub's task and project ids, optionally for one project, oldest first.
func (d *Dispatcher) Permissions(projectID string) []perm.Request {
	d.permMu.Lock()
	defer d.permMu.Unlock()
	out := []perm.Request{}
	for _, m := range d.perms {
		for _, q := range m {
			if projectID == "" || q.ProjectID == projectID {
				out = append(out, q)
			}
		}
	}
	slices.SortFunc(out, func(a, b perm.Request) int { return a.Created.Compare(b.Created) })
	return out
}

// Permission is the permission request id waiting on a runner.
func (d *Dispatcher) Permission(id string) (perm.Request, bool) {
	q, _, ok := d.permission(id)
	return q, ok
}

func (d *Dispatcher) permission(id string) (perm.Request, string, bool) {
	d.permMu.Lock()
	defer d.permMu.Unlock()
	for rid, m := range d.perms {
		if q, ok := m[id]; ok {
			return q, rid, true
		}
	}
	return perm.Request{}, "", false
}

// PermissionRunner is the permission request id waiting on a runner, and
// that runner.
func (d *Dispatcher) PermissionRunner(id string) (perm.Request, tunnel.Runner, bool) {
	q, rid, ok := d.permission(id)
	if !ok {
		return perm.Request{}, tunnel.Runner{}, false
	}
	r, ok := d.Fleet.Get(rid)
	return q, r, ok
}

// DecidePermission answers the permission request id waiting on a runner
// (allow, always or deny, with answers to a question), on that runner; ext
// says how far the person answering may allow a tool of the task's user's
// remote MCP servers (ErrExtNotYours when not at all). It is
// perm.ErrNotFound when no runner waits on id.
func (d *Dispatcher) DecidePermission(ctx context.Context, id string, ext ExtGrant, decision, message string, answers map[string]string) error {
	q, rid, ok := d.permission(id)
	if !ok {
		return perm.ErrNotFound
	}
	if ExtTool(q.Tool) && (decision == "allow" || decision == "always") {
		if ext == ExtRefused {
			return ErrExtNotYours
		}
		// Before the runner hears: the run calls the tool as soon as it does.
		d.grantExt(q, decision == "always", ext == ExtForProject)
	}
	path := strings.NewReplacer("{htid}", url.PathEscape(q.TodoID), "{id}", url.PathEscape(id)).Replace(PermissionPath)
	err := d.Fleet.Call(ctx, rid, http.MethodPost, path, PermissionAnswer{Decision: decision, Message: message, Answers: answers}, nil)
	var callErr *tunnel.CallError
	if errors.As(err, &callErr) && callErr.Status == http.StatusNotFound {
		err = perm.ErrNotFound // answered or ended meanwhile
	}
	if err != nil && !errors.Is(err, perm.ErrNotFound) {
		return err
	}
	d.permMu.Lock()
	_, still := d.perms[rid][id]
	delete(d.perms[rid], id)
	if d.answered == nil {
		d.answered = map[string]time.Time{}
	}
	d.answered[id] = time.Now()
	d.permMu.Unlock()
	if still {
		q.Decision, q.Message = decision, message
		if decision == "always" {
			q.Decision = "allow"
		}
		if err != nil {
			q.Decision = permGone
		}
		d.publishPermission(q)
	}
	return err
}

// ---- what the API does with a task on a runner ----

func taskPath(t model.Todo, rest string) string {
	return "/api/hub/tasks/" + url.PathEscape(t.ID) + rest
}

// Approve asks t's runner to land it: push it to origin's default branch
// (or open a pull request, in "pr" mode).
func (d *Dispatcher) Approve(ctx context.Context, t model.Todo) error {
	return d.ackedCall(ctx, t, taskPath(t, "/approve"))
}

// ackedCall asks t's runner for a change of t at path, and records the
// revision the runner made it at (Ack), so reports built before it don't
// undo what the hub makes of it (Approve moves t to merging, say).
func (d *Dispatcher) ackedCall(ctx context.Context, t model.Todo, path string) error {
	var ack Ack
	if err := d.Fleet.Call(ctx, t.Runner, http.MethodPost, path, struct{}{}, &ack); err != nil {
		return err
	}
	d.acked(t, ack.Rev)
	return nil
}

// acked records that t's runner made a change the hub asked of it at its
// revision rev (0: an older runner, which doesn't say): reports of t with a
// lower Rev were built before and are ignored (see applyTask).
func (d *Dispatcher) acked(t model.Todo, rev int64) {
	if rev <= 0 || d.Store == nil {
		return
	}
	_, err := d.Store.UpdateTodo(t.ID, func(x *model.Todo) error {
		if x.Runner != t.Runner || rev <= x.RunnerRev {
			return store.ErrSkip
		}
		x.RunnerRev = rev
		return nil
	})
	if err != nil && !errors.Is(err, store.ErrSkip) && !errors.Is(err, store.ErrNotFound) {
		slog.Warn("dispatch: recording a runner's answer", "todo", t.ID, "err", err)
	}
}

// Revert asks the runner that landed t to undo it, the way it landed.
func (d *Dispatcher) Revert(ctx context.Context, t model.Todo) error {
	return d.Fleet.Call(ctx, t.Runner, http.MethodPost, taskPath(t, "/revert"), struct{}{}, nil)
}

// MergePR asks t's runner to merge t's pull request on GitHub with
// method ("" for the runner's default) and its own gh account; out gets
// what it did (queue.Merged).
func (d *Dispatcher) MergePR(ctx context.Context, t model.Todo, method string, out any) error {
	return d.Fleet.Call(ctx, t.Runner, http.MethodPost, taskPath(t, "/merge-pr"), MergePR{Method: method}, out)
}

// Test asks t's runner to run the project's tests again in t's worktree.
func (d *Dispatcher) Test(ctx context.Context, t model.Todo) error {
	return d.Fleet.Call(ctx, t.Runner, http.MethodPost, taskPath(t, "/test"), struct{}{}, nil)
}

// Open asks t's runner to open t's worktree in its editor (-editor there).
func (d *Dispatcher) Open(ctx context.Context, t model.Todo) error {
	return d.Fleet.Call(ctx, t.Runner, http.MethodPost, taskPath(t, "/open"), struct{}{}, nil)
}

// GitHub makes a GitHubCall about the hub's project projectID on runner id.
func (d *Dispatcher) GitHub(ctx context.Context, id, projectID string, call GitHubCall, out *GitHubAnswer) error {
	return d.Fleet.Call(ctx, id, http.MethodPost, "/api/hub/github/"+url.PathEscape(projectID), call, out)
}

// Cancel asks t's runner to stop it.
func (d *Dispatcher) Cancel(ctx context.Context, t model.Todo) error {
	return d.ackedCall(ctx, t, taskPath(t, "/cancel"))
}

// Forget tells t's runner the hub deleted it (best effort).
func (d *Dispatcher) Forget(ctx context.Context, t model.Todo) {
	if t.Runner == "" {
		return
	}
	if err := d.Fleet.Call(ctx, t.Runner, http.MethodDelete, taskPath(t, ""), nil, nil); err != nil {
		slog.Info("tell runner a task was deleted", "todo", t.ID, "err", err)
	}
}

// Fetch gets t's diff, log or events (what) from its runner.
func (d *Dispatcher) Fetch(ctx context.Context, t model.Todo, what string) ([]byte, error) {
	var b []byte
	err := d.Fleet.Call(ctx, t.Runner, http.MethodGet, taskPath(t, "/"+what), nil, &b)
	return b, err
}

// TaskFile reads a file of t's branch on its runner, for editing it in
// review; out gets the runner's JSON answer.
func (d *Dispatcher) TaskFile(ctx context.Context, t model.Todo, path string, out any) error {
	return d.Fleet.Call(ctx, t.Runner, http.MethodGet, taskPath(t, "/file?path="+url.QueryEscape(path)), nil, out)
}

// SaveTaskFile commits an edit (in) to a file on t's branch on its runner;
// out gets the runner's JSON answer.
func (d *Dispatcher) SaveTaskFile(ctx context.Context, t model.Todo, in, out any) error {
	return d.Fleet.Call(ctx, t.Runner, http.MethodPut, taskPath(t, "/file"), in, out)
}

// Unlink tells runners the hub no longer sends them a project's tasks, so
// they refuse any that still come (best effort: the hub stops sending them
// either way; an offline runner keeps its link until told).
func (d *Dispatcher) Unlink(ctx context.Context, projectID string, runners []string) {
	for _, id := range runners {
		d.links.forget(id, projectID)
		if err := d.Fleet.Call(ctx, id, http.MethodDelete, "/api/hub/projects/"+url.PathEscape(projectID), nil, nil); err != nil {
			slog.Info("unlink project on runner", "runner", id, "project", projectID, "err", err)
		}
	}
}

// checkDisk tells (model.EvRunnerDisk, which notifies) when runner r's
// free disk space falls below its threshold, once, and again when it is
// back above it, not on every report.
func (d *Dispatcher) checkDisk(r tunnel.Runner) {
	low := r.DiskLow != ""
	d.diskMu.Lock()
	if d.diskLow == nil {
		d.diskLow = map[string]bool{}
	}
	was := d.diskLow[r.ID]
	d.diskLow[r.ID] = low
	d.diskMu.Unlock()
	if was == low || d.Pub == nil {
		return
	}
	ev := model.RunnerDisk{RunnerID: r.ID, RunnerName: r.Name, OrgID: r.OrgID(), Low: low}
	if low {
		ev.Message = diskMessage(r)
		slog.Warn("runner: disk space low", "runner", r.Name, "message", ev.Message)
	} else {
		slog.Info("runner: disk space ok again", "runner", r.Name)
	}
	for _, p := range d.Store.ListProjects() {
		if r.Serves(p) {
			ev.Projects = append(ev.Projects, p.ID)
		}
	}
	d.Pub.Publish(model.Event{Type: model.EvRunnerDisk, OrgID: r.OrgID(), Data: ev, Time: time.Now()})
}

// diskMessage is the low-space warning of runner r: how much it has left,
// and what in its cache folder takes the most.
func diskMessage(r tunnel.Runner) string {
	msg := r.DiskLow
	if r.DiskFull {
		msg += "; it starts no tasks until it has " + disk.Size(r.Disk.MinFree())
	}
	if r.Reported == nil || r.Reported.Disk == nil {
		return msg
	}
	st := r.Reported.Disk
	if len(st.Largest) > 0 {
		var fs []string
		for _, f := range st.Largest {
			fs = append(fs, f.Path+" ("+disk.Size(f.Size)+")")
		}
		msg += ". Largest cache folders: " + strings.Join(fs, ", ")
	}
	if c := st.GoCache; c != nil && c.Size > 0 && !slices.ContainsFunc(st.Largest, func(f disk.Folder) bool { return f.Path == c.Path }) {
		msg += ". Go build cache: " + disk.Size(c.Size) + " (go clean -cache empties it)"
	}
	return msg
}

// forgetDisk forgets runner id's disk state (it was revoked).
func (d *Dispatcher) forgetDisk(id string) {
	d.diskMu.Lock()
	delete(d.diskLow, id)
	d.diskMu.Unlock()
}
