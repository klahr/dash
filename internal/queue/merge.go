package queue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/perm"
	"github.com/klahr/dash/internal/store"
	"github.com/klahr/dash/internal/textutil"
)

var ErrMergeQueueFull = errors.New("merge queue is full")

// MergeQueue lands approved todos on their projects' default branches. Each
// project has its own merge worker (a lane), so a project's merges happen
// one at a time while a long test run in one project never holds up merges
// in the others. Merges happen in a checkout only Dash uses (see land), so
// work in the project's own folder can't break them.
//
// Per job:
//  0. when the project pushes to or opens PRs on GitHub, sync the default
//     branch with origin first
//  1. merge the default branch into the todo's worktree. A conflict sends
//     the todo back to Claude to resolve (auto-fix), then it returns here
//     without another review.
//  2. run the project's test command on the result, unless it already
//     passed on exactly that commit (the review's run, when the default
//     branch brought in nothing); failures go back to Claude the same way,
//     so a red build never lands
//  3. land it: squash the branch onto the default branch (one commit per
//     todo) and push, or in "pr" mode push the branch and open a pull
//     request, which pollOpenPRs follows until GitHub merges it. In a project
//     shared through origin (a runner's clone of its hub's project) the
//     squash is pushed before the default branch moves, and the todo is
//     merged only once origin has it; when origin moved meanwhile, steps
//     0–3 run again on top of it (see landPushed)
//
// When landing would overwrite uncommitted changes in the project's folder,
// the job waits until those files are committed or stashed (see wait). In
// a runner's checkout of its hub's project, any uncommitted change to a
// tracked file there makes it wait (see checkoutClean).
//
// A project's worker also reverts its merged todos, follows its pull
// requests and runs its cleanups, since those move the default branch or
// remove worktrees too.
type MergeQueue struct {
	Store *store.Store
	Git   *gitops.Git
	Pub   Publisher
	Log   *TodoLog
	Perms *perm.Broker
	Kick  func() // wake the todo engine after sending a todo back or merging one
	// TestTimeout: as TodoEngine.TestTimeout.
	TestTimeout time.Duration
	// Shared: as TodoEngine.Shared, for the checks of other members' work.
	Shared *SharedWork
	// PRPoll is how often open pull requests are checked (0 = never).
	PRPoll time.Duration
	// Cleanup settings; see cleanup.go.
	WorktreeRoot string
	UploadRoot   string
	CleanupAfter time.Duration // remove failed todos' worktrees untouched this long (0 = never)
	CleanupEvery time.Duration // run a cleanup of every project this often (0 = only on request)
	// Remote fetches origin in the background and owns the per-project lock
	// every fetch, push and move of the default branch here takes.
	Remote *RemoteSync
	// OnPushed is told when origin's branch now points at sha because Dash
	// moved it here: a push, or a pull request merged (optional). A runner
	// tells its hub, which tells the project's other runners.
	OnPushed func(p model.Project, branch, sha string)

	// beforePush, when set (tests), runs just before a shared project's
	// merge is pushed, e.g. to push to origin first.
	beforePush func()
	// batchTested, when set (tests), runs after a batch's tests, before it
	// lands, e.g. to move the default branch meanwhile.
	batchTested func()
	// dirtyPoll is how often a job waiting for uncommitted changes checks
	// the files again (default 5 seconds; shortened in tests).
	dirtyPoll time.Duration
	// unavailableRetry is how long a job whose tests couldn't run waits
	// before it is tried again (default unavailableRetryDefault; shortened
	// in tests).
	unavailableRetry time.Duration

	// commentMu keeps a task's comments' posts, edits and deletes on
	// GitHub one at a time: the task's is picked by hashing its id
	// (commentLock in dashcomments.go).
	commentMu [64]sync.Mutex
	// postedNow: comment id → the model.PostedComment it was just posted
	// as, for a delete made in Dash while it was being posted.
	postedNow sync.Map

	capacity int
	pending  atomic.Int64
	running  sync.WaitGroup // Run and the lanes' workers, while they run (see Wait)
	workers  sync.WaitGroup // the lanes' workers only: Run waits for them before it returns

	lanesMu sync.Mutex
	lanes   map[string]*lane // project ID → its merge worker
	ctx     context.Context  // Run's; nil until Run starts
	stopped bool             // Run returned: no new workers start
	filesMu sync.Mutex       // cleanupFiles, which looks at every project
	waiting sync.Map         // todo ID → a goroutine watching for its files to be committed
	// failedPolled is when timed polls last followed a failed task's pull
	// request: todo ID → time.Time (see failedDue).
	failedPolled sync.Map

	queuedMu sync.Mutex
	queued   map[string]int // todo ID → its merge jobs queued or running
}

type mergeItem struct {
	job model.MergeJob
	fn  func(context.Context) // other work that moves the default branch or removes worktrees
	// quiet work (a timer's) isn't counted in Pending.
	quiet bool
}

// lane is one project's merge worker and its queue.
type lane struct {
	jobs     chan mergeItem
	polling  atomic.Bool // a pull request poll is queued or running
	cleaning atomic.Bool // a timed cleanup is queued or running
	// backlog are items taken off jobs to look for a batch (see batch),
	// handled before jobs. Only the lane's worker uses it.
	backlog []mergeItem
	// line is the todos of the merge jobs queued or running here, in queue
	// order (see mergestep.go); numberMu keeps their numbering one at a time.
	lineMu   sync.Mutex
	line     []lineJob
	numberMu sync.Mutex
}

func NewMergeQueue(s *store.Store, g *gitops.Git, pub Publisher, log *TodoLog, capacity int) *MergeQueue {
	return &MergeQueue{Store: s, Git: g, Pub: pub, Log: log, PRPoll: time.Minute,
		Remote: &RemoteSync{Store: s, Git: g, Pub: pub}, capacity: capacity}
}

// Enqueue adds a job to its project's queue without blocking the caller
// (an HTTP handler).
func (m *MergeQueue) Enqueue(job model.MergeJob) error {
	return m.push(job.ProjectID, mergeItem{job: job})
}

// Wait waits, up to timeout, for Run and every project's worker to return
// once their context ended (the merges in hand stopped and left to resume),
// and reports whether they did.
func (m *MergeQueue) Wait(timeout time.Duration) bool {
	return waitGroup(&m.running, timeout)
}

// waitGroup waits for wg up to timeout and reports whether it finished.
func waitGroup(wg *sync.WaitGroup, timeout time.Duration) bool {
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// Resume queues again the merges a previous process was running or had
// queued when it stopped, so an approval survives a restart. A todo whose
// pull request is open is followed by the PR poller instead.
func (m *MergeQueue) Resume() {
	for _, t := range m.Store.ListTodos("", model.StatusMerging) {
		if (t.PR != nil && t.PR.State == "OPEN") || t.OnRunner() {
			continue
		}
		if err := m.Enqueue(model.MergeJob{TodoID: t.ID, ProjectID: t.ProjectID}); err != nil {
			_, _ = m.Store.SetStatus(t.ID, model.StatusReview, "merge queue full")
		}
	}
}

// push queues it on project projectID's worker. Each project's queue holds
// up to capacity jobs.
func (m *MergeQueue) push(projectID string, it mergeItem) error {
	l := m.lane(projectID)
	m.track(it.job.TodoID, 1)
	if !it.quiet {
		m.pending.Add(1) // before the worker can take it and count it done
	}
	if it.fn == nil {
		m.enter(l, it.job) // before the worker can take it and begin it
	}
	select {
	case l.jobs <- it:
		if !it.quiet {
			m.publish("")
		}
		if it.fn == nil {
			m.renumber(l)
		}
		return nil
	default:
		m.track(it.job.TodoID, -1)
		if !it.quiet {
			m.pending.Add(-1)
		}
		if it.fn == nil {
			m.leave(l, it.job)
		}
		return ErrMergeQueueFull
	}
}

// lane is project id's worker, made (and started, once Run runs) on first use.
func (m *MergeQueue) lane(id string) *lane {
	m.lanesMu.Lock()
	defer m.lanesMu.Unlock()
	if l := m.lanes[id]; l != nil {
		return l
	}
	if m.lanes == nil {
		m.lanes = map[string]*lane{}
	}
	l := &lane{jobs: make(chan mergeItem, max(m.capacity, 1))}
	m.lanes[id] = l
	if m.ctx != nil && !m.stopped {
		m.start(l)
	}
	return l
}

// start runs l's worker; lanesMu is held.
func (m *MergeQueue) start(l *lane) {
	m.running.Add(1)
	m.workers.Add(1)
	go func() {
		defer m.running.Done()
		defer m.workers.Done()
		for {
			var it mergeItem
			if len(l.backlog) > 0 {
				if m.ctx.Err() != nil {
					return // left merging: Resume queues them again
				}
				it, l.backlog = l.backlog[0], l.backlog[1:]
			} else {
				select {
				case <-m.ctx.Done():
					return
				case it = <-l.jobs:
				}
			}
			if !m.batch(m.ctx, l, it) {
				m.handle(m.ctx, it)
			}
		}
	}()
}

// later queues fn as quiet work on project id's worker, unless the work
// flag says (and then holds) is already queued there.
func (m *MergeQueue) later(id string, flag func(*lane) *atomic.Bool, fn func(context.Context)) {
	busy := flag(m.lane(id))
	if !busy.CompareAndSwap(false, true) {
		return
	}
	if m.push(id, mergeItem{quiet: true, fn: func(c context.Context) { defer busy.Store(false); fn(c) }}) != nil {
		busy.Store(false)
	}
}

// track counts a todo's merge jobs queued or running (id "" is other work).
func (m *MergeQueue) track(id string, d int) {
	if id == "" {
		return
	}
	m.queuedMu.Lock()
	defer m.queuedMu.Unlock()
	if m.queued == nil {
		m.queued = map[string]int{}
	}
	if m.queued[id] += d; m.queued[id] <= 0 {
		delete(m.queued, id)
	}
}

// inQueue reports a merge job for todo id queued or running: its branch may
// not be pushed yet, so GitHub's view of its pull request is out of date.
func (m *MergeQueue) inQueue(id string) bool {
	m.queuedMu.Lock()
	defer m.queuedMu.Unlock()
	return m.queued[id] > 0
}

// Live is the ids of the todos with a merge job queued or running in this
// process now. A todo whose stored status says merging but that has no job
// here waits on something else (its pull request) or was left by a crash
// (Resume queues those again).
func (m *MergeQueue) Live() []string {
	m.queuedMu.Lock()
	defer m.queuedMu.Unlock()
	ids := make([]string, 0, len(m.queued))
	for id := range m.queued {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// Do runs fn on project projectID's merge worker, after the jobs already
// queued there, and waits.
func (m *MergeQueue) Do(ctx context.Context, projectID string, fn func(context.Context)) error {
	done := make(chan struct{})
	if err := m.push(projectID, mergeItem{fn: func(c context.Context) { defer close(done); fn(c) }}); err != nil {
		return err
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *MergeQueue) Pending() int { return int(m.pending.Load()) }

// Run starts the projects' merge workers and follows pull requests and
// timed cleanups, handing each project's to its worker. Start exactly one;
// it returns once ctx ends and every worker has stopped.
func (m *MergeQueue) Run(ctx context.Context) {
	m.running.Add(1)
	defer m.running.Done()
	m.lanesMu.Lock()
	m.ctx = ctx
	for _, l := range m.lanes {
		m.start(l) // the jobs queued before Run (Resume)
	}
	m.lanesMu.Unlock()
	poll := tickerOrNil(m.PRPoll)
	clean := tickerOrNil(m.CleanupEvery)
	for {
		select {
		case <-ctx.Done():
			m.lanesMu.Lock()
			m.stopped = true
			m.lanesMu.Unlock()
			// The merges in hand stop and are left to resume; wait for
			// them, so that once Run returns no worker is still running
			// git in a checkout (callers may remove it next).
			m.workers.Wait()
			return
		case <-poll:
			m.schedulePRPolls()
		case <-clean:
			for _, p := range m.Store.ListProjects() {
				m.later(p.ID, func(l *lane) *atomic.Bool { return &l.cleaning }, func(c context.Context) {
					p, err := m.Store.GetProject(p.ID)
					if err != nil {
						return // deleted meanwhile
					}
					if r, err := m.cleanup(c, p); err != nil {
						slog.Warn("cleanup", "project", p.Name, "err", err)
					} else if !r.Empty() {
						slog.Info("cleanup", "project", p.Name, "report", r.String())
					}
				})
			}
		}
	}
}

// handle runs one item on its project's worker.
func (m *MergeQueue) handle(ctx context.Context, it mergeItem) {
	if it.fn != nil {
		it.fn(ctx)
		if !it.quiet {
			m.pending.Add(-1)
			m.publish("")
		}
		return
	}
	job := it.job
	m.publish(job.TodoID)
	m.begin(m.lane(job.ProjectID), model.MergeStep{Step: model.MergeStepMerging}, job)
	if job.Revert {
		m.revert(ctx, job)
		m.done(job)
		return
	}
	m.finish(ctx, job, m.process(ctx, job))
}

// finish ends merge job job, which came to err: it waits, fails or is
// handed back, as for a job handled alone.
func (m *MergeQueue) finish(ctx context.Context, job model.MergeJob, err error) {
	if err != nil && ctx.Err() != nil {
		// Dash is stopping, not the merge failing: the todo stays
		// merging and Resume queues it again at the next start.
		// Nothing counts until origin has it (or the default branch
		// moved to it), so the merge starts over cleanly.
		if t, gerr := m.Store.GetTodo(job.TodoID); gerr == nil && t.Status == model.StatusMerging {
			m.Log.Line(t, "■ merge interrupted by shutdown; will resume on restart")
		}
	} else if errors.As(err, new(*gitops.ErrDirtyCheckout)) {
		m.wait(ctx, job, err)
	} else if errors.As(err, new(*testsUnavailable)) {
		m.retryTests(ctx, job, err)
	} else if err != nil {
		slog.Warn("merge failed", "todo", job.TodoID, "err", err)
		if t, gerr := m.Store.GetTodo(job.TodoID); gerr == nil {
			m.Log.Line(t, "✖ merge: "+err.Error())
		}
		var se *syncError
		var pe *prError
		if errors.As(err, &se) {
			// The work is fine; GitHub isn't reachable or main diverged. Approve again once fixed.
			_, _ = m.Store.SetStatus(job.TodoID, model.StatusReview, "Not merged, can't sync with GitHub: "+gitops.Gist(err))
		} else if errors.As(err, &pe) {
			// The work is fine; GitHub (or gh) isn't. Approving tries again.
			_, _ = m.Store.SetStatus(job.TodoID, model.StatusReview, "Couldn't open the pull request: "+gitops.Gist(err)+". Approve to try again")
		} else {
			noteFailure(m.Store, job.TodoID, "merge: "+err.Error(), "")
			m.reviewFailed(ctx, job.TodoID, "merge: "+err.Error())
			_, _ = m.Store.SetStatus(job.TodoID, model.StatusFailed, "merge: "+err.Error())
		}
	}
	m.done(job)
}

// done counts merge job job no longer queued, and numbers the jobs
// still waiting in its lane again.
func (m *MergeQueue) done(job model.MergeJob) {
	m.track(job.TodoID, -1)
	m.pending.Add(-1)
	m.publish("")
	if lined(job) {
		l := m.lane(job.ProjectID)
		m.leave(l, job)
		m.settle(l, job.TodoID)
		m.renumber(l)
	}
}

func (m *MergeQueue) process(ctx context.Context, job model.MergeJob) error {
	t, err := m.Store.GetTodo(job.TodoID)
	if err != nil {
		return err
	}
	if t.Status != model.StatusMerging || t.Worktree == nil || t.OnRunner() {
		return fmt.Errorf("todo %s not mergeable here (status %s)", t.ID, t.Status)
	}
	p, err := m.Store.GetProject(t.ProjectID)
	if err != nil {
		return err
	}
	p = p.For(t)
	wt := *t.Worktree
	log := func(s string) { m.Log.Line(t, s) }
	log("▶ merging into " + p.Base())
	// A merge cut off by a shutdown or crash starts over from the todo's
	// own commits.
	if m.Git.AbortStaleMerge(ctx, p.ID, wt.Path) {
		log("↺ undid a merge of " + p.Base() + " left unfinished; starting it over")
	}
	// A task that changed nothing has nothing to merge or test: it closes.
	if t.NoChanges {
		if files, _, _, err := m.Git.DiffStat(ctx, p.ID, wt.Path, p.Base()); err == nil && files == 0 {
			_, err := m.closeNoChanges(ctx, t, p, nil)
			return err
		}
	}

	// 0. Start from what's on GitHub, so the push (or the PR) can't be
	// rejected. A shared project's merge counts once origin has it; when
	// origin moves between the sync and the push (another runner, someone's
	// push), the whole merge runs again on top of origin's new tip.
	return m.landRetrying(ctx, p, landing{
		syncing: func() { m.step(t.ID, model.MergeStepSyncing) },
		again:   func(moved error) { log("↻ " + moved.Error() + "; merging again on top of it") },
		retry:   "approve again to retry",
	}, func(p model.Project) error {
		// 1–2. Bring the default branch in and test the result.
		var stop bool
		var err error
		if t, stop, err = m.mergeBaseIn(ctx, t, p, wt); stop || err != nil {
			return err
		}

		// 3. Land it; a task that changed nothing is simply closed (there is no
		// commit to squash, and GitHub refuses a pull request without one).
		if files, _, _, err := m.Git.DiffStat(ctx, p.ID, wt.Path, p.Base()); err == nil && files == 0 {
			_, err := m.closeNoChanges(ctx, t, p, nil)
			return err
		}
		// A pull request opened before the project switched to merging
		// locally is followed until it closes, rather than landed twice.
		if p.UsesPR() || (t.PR != nil && t.PR.State == "OPEN") {
			m.step(t.ID, model.MergeStepPR)
			return m.openPR(ctx, t, p)
		}
		if !p.LandsOnOrigin() {
			return m.landLocal(ctx, t, p, wt)
		}
		m.step(t.ID, model.MergeStepPushing)
		sha, err := m.landPushed(ctx, p, func(dir string) (string, error) {
			return m.Git.SquashInto(ctx, p.ID, dir, wt.Branch, commitMessage(t))
		})
		var conflict *gitops.ErrConflict
		if errors.As(err, &conflict) {
			return m.conflictBack(t, p, conflict)
		}
		if err != nil {
			return err // an *originMoved lands it again
		}
		m.landed(ctx, t, p, sha, "✔ merged into "+p.Base()+" and pushed")
		return nil
	})
}

// landing says how landRetrying tells about a landing; each is optional.
type landing struct {
	syncing func()            // before each sync with origin
	again   func(moved error) // before landing again because origin moved
	retry   string            // how to try again once it gave up, e.g. "approve again to retry"
}

// landRetrying lands a change on p's default branch with try. Each attempt
// picks up an origin added or changed since (refreshRemote), syncs the
// branch with origin when the project syncs, then runs try. When try returns
// an *originMoved (origin moved between the sync and the push), it all runs
// again on top of origin's new tip, up to maxLandAttempts times, after which
// it gives up with a *syncError. Any other error from the sync or from try
// is returned as it is.
func (m *MergeQueue) landRetrying(ctx context.Context, p model.Project, how landing, try func(model.Project) error) error {
	for attempt := 1; ; attempt++ {
		// Only the remote is taken from the stored project: p may be the
		// project as a todo sees it (model.Project.For).
		p.RemoteURL = m.refreshRemote(ctx, p).RemoteURL
		if p.SyncsRemote() {
			if how.syncing != nil {
				how.syncing()
			}
			if err := m.syncRemote(ctx, p); err != nil {
				return err
			}
		}
		err := try(p)
		var moved *originMoved
		if !errors.As(err, &moved) {
			return err
		}
		if attempt >= maxLandAttempts {
			err = fmt.Errorf("%w %d times in a row", moved, attempt)
			if how.retry != "" {
				err = fmt.Errorf("%w; %s", err, how.retry)
			}
			return &syncError{err}
		}
		if how.again != nil {
			how.again(moved)
		}
	}
}

// conflictBack sends t back to Claude to resolve conflicts with the
// default branch.
func (m *MergeQueue) conflictBack(t model.Todo, p model.Project, c *gitops.ErrConflict) error {
	m.Log.Line(t, "⚠ "+c.Error())
	return m.sendBack(t, p, "", true, "conflicts with "+p.Base()+" in "+strings.Join(c.Files, ", "))
}

// mergeBaseIn merges the default branch into the todo's branch and tests
// the result, repeating (a few times) when the default branch moves
// meanwhile, e.g. a commit in the project's folder while the tests ran.
// It returns the todo as updated, and stop when process is done: the todo
// was sent back, or err says why it failed.
func (m *MergeQueue) mergeBaseIn(ctx context.Context, t model.Todo, p model.Project, wt model.Worktree) (model.Todo, bool, error) {
	for range 3 {
		base, err := m.Git.Head(ctx, p.ID, p.Path, p.Base())
		if err != nil {
			return t, true, err
		}

		// 1. Bring the default branch into the todo's branch.
		m.step(t.ID, model.MergeStepMerging)
		changed, err := m.Git.MergeIn(ctx, p.ID, wt.Path, p.Base())
		var conflict *gitops.ErrConflict
		if errors.As(err, &conflict) {
			return t, true, m.conflictBack(t, p, conflict)
		}
		if err != nil {
			return t, true, err
		}

		// 2. Test what lands.
		var stop bool
		if t, stop, err = m.testMerged(ctx, t, p, wt, changed); stop || err != nil {
			return t, true, err
		}

		if head, err := m.Git.Head(ctx, p.ID, p.Path, p.Base()); err != nil || head == base {
			break
		}
		m.Log.Line(t, "↻ "+p.Base()+" moved during the merge; merging it in again")
	}
	return t, false, nil
}

// testMerged runs the project's tests on the merged branch, unless they
// already passed on exactly this commit: a red build goes back to the todo,
// not onto the default branch. changed says whether merging the default
// branch in brought anything. It returns the todo as updated, and stop
// when process is done: the todo was sent back, or err says why it failed.
func (m *MergeQueue) testMerged(ctx context.Context, t model.Todo, p model.Project, wt model.Worktree, changed bool) (model.Todo, bool, error) {
	if err := heldErr(p, model.CmdTest); err != nil {
		return t, true, fmt.Errorf("tests not run, so not merged: %w", err)
	}
	if p.TestCommand == "" {
		return t, false, nil
	}
	head, tree, err := testedState(ctx, m.Git, p.ID, wt.Path)
	if err != nil {
		return t, true, err
	}
	if checksPassedOn(t.Checks, p.TestCommand, head, tree) {
		return t, false, nil
	}
	m.step(t.ID, model.MergeStepTesting)
	checks := m.checker().run(ctx, t, p, wt.Path, "merge", nil)
	if ctx.Err() != nil {
		return t, true, ctx.Err() // tests cut off by a shutdown haven't failed
	}
	if t, err = m.Store.UpdateTodo(t.ID, func(x *model.Todo) error { x.Checks = &checks; return nil }); err != nil {
		return t, true, err
	}
	if checks.Passed {
		return t, false, nil
	}
	if checks.Unavailable() {
		return t, true, &testsUnavailable{}
	}
	if changed {
		note := fmt.Sprintf("Your change was merged with the latest `%s`, and now the tests fail. %s", p.Base(), testNote(checks))
		return t, true, m.sendBack(t, p, note, false, "tests fail after merging "+p.Base())
	}
	note := "Your change was approved, but the tests fail, so it wasn't merged. " + testNote(checks)
	return t, true, m.sendBack(t, p, note, false, "tests fail; not merged")
}

// landLocal squashes the todo's branch onto the default branch in the
// project's folder, pushes it when the project auto-pushes, and marks the
// todo merged.
func (m *MergeQueue) landLocal(ctx context.Context, t model.Todo, p model.Project, wt model.Worktree) error {
	var sha string
	m.step(t.ID, model.MergeStepLanding)
	_, err := m.land(ctx, p, func(dir string) (err error) {
		sha, err = m.Git.SquashInto(ctx, p.ID, dir, wt.Branch, commitMessage(t))
		return err
	})
	var conflict *gitops.ErrConflict
	if errors.As(err, &conflict) {
		return m.conflictBack(t, p, conflict)
	}
	if errors.As(err, new(*gitops.ErrDirtyCheckout)) {
		return err
	}
	if err != nil {
		return fmt.Errorf("squash onto %s: %w", p.Base(), err)
	}
	// Push before marking it merged; a sync during the push may rebase the commit.
	if p.AutoPush && p.RemoteURL != "" {
		m.step(t.ID, model.MergeStepPushing)
		m.pushDefault(ctx, p, t)
		if head, err := m.Git.Head(ctx, p.ID, p.Path, p.Base()); err == nil && sha != "" {
			sha = head
		}
	}
	m.landed(ctx, t, p, sha, "✔ merged into "+p.Base())
	return nil
}

// maxLandAttempts is how many times a shared project's merge (or revert) is
// redone on top of origin when origin keeps moving before the push.
const maxLandAttempts = 5

// originMoved is a push rejected because origin's branch moved on since
// the merge started.
type originMoved struct{ branch string }

func (e *originMoved) Error() string { return "origin's " + e.branch + " moved on before the push" }

// landPushed is land for a shared project (model.Project.LandsOnOrigin):
// fn commits in Dash's own checkout of the default branch and returns the
// commit, which is pushed to origin before the default branch moves to it,
// so a merge counts only once origin has it. A push rejected because origin
// moved returns *originMoved (nothing changed; merge again on top of it),
// any other failure a *syncError.
func (m *MergeQueue) landPushed(ctx context.Context, p model.Project, fn func(dir string) (string, error)) (string, error) {
	// A dirty checkout stops it before the push: nothing changes until its
	// changes are committed.
	old, unlock, err := m.lockedLanding(ctx, p)
	if err != nil {
		return "", err
	}
	defer unlock()
	dir := m.landingDir(p)
	if err := m.Git.LandingCheckout(ctx, p.ID, p.Path, dir, old); err != nil {
		return "", err
	}
	sha, err := fn(dir)
	if err != nil || sha == "" {
		return sha, err
	}
	if m.beforePush != nil {
		m.beforePush()
	}
	if err := m.pushAndAdvance(ctx, p, old, sha, func() error { return m.Git.PushHead(ctx, p.ID, dir, p.Base()) }); err != nil {
		return "", err
	}
	return sha, nil
}

// lockedLanding starts landing on p's default branch: it takes the
// project's remote lock, checks that the branch checked out in the
// project's folder may move (checkoutClean) and returns the branch's
// commit, old. The caller calls unlock when done; after an error nothing
// is held.
func (m *MergeQueue) lockedLanding(ctx context.Context, p model.Project) (old string, unlock func(), err error) {
	unlock, err = m.Remote.Lock(ctx, p.ID)
	if err != nil {
		return "", nil, err
	}
	if err = m.checkoutClean(ctx, p); err == nil {
		old, err = m.Git.Head(ctx, p.ID, p.Path, p.Base())
	}
	if err != nil {
		unlock()
		return "", nil, err
	}
	return old, unlock, nil
}

// pushAndAdvance lands sha, a commit on top of old, in a project shared
// through origin: push sends it to origin's default branch, then the branch
// here moves to it. A push rejected because origin moved returns
// *originMoved (nothing changed), any other failure a *syncError.
func (m *MergeQueue) pushAndAdvance(ctx context.Context, p model.Project, old, sha string, push func() error) error {
	if err := push(); err != nil {
		if m.originMovedFrom(ctx, p, old) {
			return &originMoved{branch: p.Base()}
		}
		m.setSyncError(p.ID, err)
		return &syncError{fmt.Errorf("can't push %s to GitHub: %w", p.Base(), err)}
	}
	m.setSyncError(p.ID, nil)
	m.pushed(p, p.Base(), sha)
	// Pushed: the default branch here follows. Should that fail (files in
	// the way in the project's folder), origin has the commit anyway and
	// the next sync brings it in.
	if err := m.Git.Advance(ctx, p.ID, p.Path, p.Base(), old, sha); err != nil {
		slog.Warn("move the default branch after pushing", "project", p.Name, "err", err)
	}
	m.Remote.recount(ctx, p)
	return nil
}

// originMovedFrom fetches origin's branch and reports whether it has
// commits old doesn't: then a push from old was rejected for that.
func (m *MergeQueue) originMovedFrom(ctx context.Context, p model.Project, old string) bool {
	fctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := m.Git.FetchBranch(fctx, p.ID, p.Path, p.Base(), false); err != nil {
		return false
	}
	tip, err := m.Git.Head(ctx, p.ID, p.Path, "refs/remotes/origin/"+p.Base())
	if err != nil || tip == old {
		return false
	}
	mb, err := m.Git.MergeBase(ctx, p.ID, p.Path, tip, old)
	return err == nil && mb != tip
}

// landed marks a todo merged and removes its worktree.
func (m *MergeQueue) landed(ctx context.Context, t model.Todo, p model.Project, sha, msg string) {
	if _, err := m.Store.UpdateTodo(t.ID, func(x *model.Todo) error {
		markLanded(x, sha)
		return nil
	}); err != nil {
		slog.Error("mark merged", "todo", t.ID, "err", err)
		return
	}
	m.afterLanding(ctx, t, p, msg)
}

// markLanded sets x Merged by commit sha ("" when nothing was merged).
func markLanded(x *model.Todo, sha string) {
	now := time.Now()
	x.Status, x.Error, x.MergedCommit, x.FinishedAt = model.StatusMerged, "", sha, &now
	if x.PR != nil {
		x.PR.State = "MERGED"
	}
}

// afterLanding is what follows a todo t becoming Merged: msg in its log,
// the queue kicked for the todos waiting on it, its worktree removed.
func (m *MergeQueue) afterLanding(ctx context.Context, t model.Todo, p model.Project, msg string) {
	m.Log.Line(t, msg)
	if m.Kick != nil {
		m.Kick() // todos waiting on this one may start now
	}
	if t.Worktree != nil {
		if err := m.Git.RemoveWorktree(ctx, p.ID, p.Path, *t.Worktree); err != nil {
			slog.Warn("remove worktree", "todo", t.ID, "err", err)
		}
	}
	if m.Perms != nil {
		m.Perms.Forget(t.ID)
	}
}

// closedNote is the task log's line for a task closed without changes.
const closedNote = "✔ closed; no changes, nothing to merge"

// alreadyLanded words why t's branch, checked out in dir, changes no files
// when the default branch already has its changes (an identical change
// merged first, or a conflict fix that ended with the default branch's
// content): "its changes are already on main (from #id Title)". It is ""
// when the branch's own commits changed nothing on balance, or it has none.
func alreadyLanded(ctx context.Context, g *gitops.Git, s *store.Store, t model.Todo, p model.Project, dir string) string {
	if g == nil || dir == "" {
		return ""
	}
	l, ok, err := g.LandedOn(ctx, p.ID, dir, p.Base())
	if err != nil || !ok {
		return ""
	}
	from := gitops.ShortSHA(l.Commit) + " " + textutil.Clip(l.Subject, 72)
	if l.Todo != "" && l.Todo != t.ID && s != nil {
		if o, err := s.GetTodo(l.Todo); err == nil {
			from = "#" + o.ID + " " + taskName(o)
		}
	}
	return "its changes are already on " + p.Base() + " (from " + from + ")"
}

// closeNoChanges closes t, whose branch changes no files: it is Merged
// with NoChanges and no commit, and its worktree goes. check, when set,
// may refuse the change, seeing the task as it is now.
func (m *MergeQueue) closeNoChanges(ctx context.Context, t model.Todo, p model.Project, check func(*model.Todo) error) (model.Todo, error) {
	note := closedNote
	if t.Worktree != nil {
		if why := alreadyLanded(ctx, m.Git, m.Store, t, p, t.Worktree.Path); why != "" {
			note = "✔ closed; " + why
		}
	}
	nt, err := m.Store.UpdateTodo(t.ID, func(x *model.Todo) error {
		if check != nil {
			if err := check(x); err != nil {
				return err
			}
		}
		markLanded(x, "")
		x.NoChanges, x.DiffFiles, x.DiffAdd, x.DiffDel = true, 0, 0, 0
		return nil
	})
	if err != nil {
		return nt, err
	}
	m.afterLanding(ctx, t, p, note)
	return nt, nil
}

// ErrHasChanges is Close's error for a task whose branch changes files.
var ErrHasChanges = errors.New("this task changes files now; approve it to merge them")

// ErrNotClosable is Close's error for a task that isn't waiting in Review.
var ErrNotClosable = errors.New("only a task in review that changed no files can be closed")

// Close closes todo id, waiting in Review (or Failed) with no changes: it
// becomes Merged with NoChanges and no commit, without going through the
// merge queue (nothing is merged, no tests run). When its branch changes
// files after all (edited since), it returns ErrHasChanges and the task
// is left as it was, NoChanges cleared.
func (m *MergeQueue) Close(ctx context.Context, id string) (model.Todo, error) {
	t, err := m.Store.GetTodo(id)
	if err != nil {
		return t, err
	}
	closable := func(x *model.Todo) error {
		if !x.NoChanges || (x.Status != model.StatusReview && x.Status != model.StatusFailed) || x.Reviewing || x.OnRunner() {
			return ErrNotClosable
		}
		return nil
	}
	if err := closable(&t); err != nil {
		return t, err
	}
	p, err := m.Store.GetProject(t.ProjectID)
	if err != nil {
		return t, err
	}
	p = p.For(t)
	if t.Worktree != nil {
		files, add, del, err := m.Git.DiffStat(ctx, p.ID, t.Worktree.Path, p.Base())
		if err != nil {
			return t, err
		}
		if files > 0 {
			nt, _ := m.Store.UpdateTodo(t.ID, func(x *model.Todo) error {
				x.NoChanges, x.DiffFiles, x.DiffAdd, x.DiffDel = false, files, add, del
				return nil
			})
			return nt, ErrHasChanges
		}
	}
	return m.closeNoChanges(ctx, t, p, closable)
}

// refreshRemote picks up an origin added (or changed) after the project was created.
func (m *MergeQueue) refreshRemote(ctx context.Context, p model.Project) model.Project {
	if url := m.Git.RemoteURL(ctx, p.ID, p.Path); url != p.RemoteURL {
		if np, err := m.Store.UpdateProject(p.ID, func(x *model.Project) error { x.RemoteURL = url; return nil }); err == nil {
			return np
		}
	}
	return p
}

// land runs fn in Dash's own checkout of the default branch, then moves the
// branch to whatever fn committed there. The project's folder follows along
// when it has the branch checked out, unless that would overwrite
// uncommitted changes there (*gitops.ErrDirtyCheckout; nothing moves).
// It holds the project's remote lock, so a background fetch or a new todo's
// fast-forward never runs at the same time.
func (m *MergeQueue) land(ctx context.Context, p model.Project, fn func(dir string) error) (string, error) {
	old, unlock, err := m.lockedLanding(ctx, p)
	if err != nil {
		return "", err
	}
	defer unlock()
	dir := m.landingDir(p)
	if err := m.Git.LandingCheckout(ctx, p.ID, p.Path, dir, old); err != nil {
		return "", err
	}
	if err := fn(dir); err != nil {
		return "", err
	}
	head, err := m.Git.Head(ctx, p.ID, dir, "HEAD")
	if err != nil || head == old {
		return head, err
	}
	if err := m.Git.Advance(ctx, p.ID, p.Path, p.Base(), old, head); err != nil {
		return head, err
	}
	return head, nil
}

// checkoutClean refuses, with an *gitops.ErrDirtyCheckout, to move the
// branch checked out in the folder of a project that guards its checkout
// (model.Project.GuardsCheckout: a runner's checkout of its hub's project,
// maybe one it adopted that its owner also works in) while that folder has
// uncommitted changes to tracked files, even ones the move wouldn't touch.
// The job then waits for them to be committed or stashed (see wait); they
// are never overwritten. A folder with another branch checked out, or
// detached, isn't moved by landing, so it doesn't matter.
func (m *MergeQueue) checkoutClean(ctx context.Context, p model.Project) error {
	if !p.GuardsCheckout() || m.Git.CheckedOut(ctx, p.ID, p.Path) != p.Base() {
		return nil
	}
	files, err := m.Git.CheckoutChanges(ctx, p.ID, p.Path)
	if err != nil || len(files) == 0 {
		return nil // e.g. no commit yet: Advance still refuses to overwrite anything
	}
	return &gitops.ErrDirtyCheckout{Dir: p.Path, Files: files}
}

func (m *MergeQueue) landingDir(p model.Project) string {
	return filepath.Join(m.WorktreeRoot, p.ID, "_land")
}

// wait parks a job whose landing would overwrite uncommitted changes in the
// project's folder, and queues it again once those files are clean.
func (m *MergeQueue) wait(ctx context.Context, job model.MergeJob, err error) {
	var dirty *gitops.ErrDirtyCheckout
	errors.As(err, &dirty)
	what := "your uncommitted changes"
	if len(dirty.Files) > 0 {
		what = "your changes to " + strings.Join(dirty.Files, ", ")
	}
	t, uerr := m.Store.UpdateTodo(job.TodoID, func(x *model.Todo) error {
		x.Error = "Waiting for you to commit or stash " + what + " in " + dirty.Dir
		if x.Status == model.StatusMerging {
			x.MergeStep = &model.MergeStep{Step: model.MergeStepDirty}
		}
		return nil
	})
	if uerr != nil {
		return
	}
	m.Log.Line(t, "⏸ "+dirty.Error()+"; continuing once they're committed or stashed")
	if _, busy := m.waiting.LoadOrStore(job.TodoID, true); busy {
		return
	}
	go func() {
		defer m.waiting.Delete(job.TodoID)
		poll := m.dirtyPoll
		if poll <= 0 {
			poll = 5 * time.Second
		}
		tick := time.NewTicker(poll)
		defer tick.Stop()
		since := time.Now()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			t, err := m.Store.GetTodo(job.TodoID)
			if err != nil || (job.Revert && (t.Status != model.StatusMerged || t.Revert != nil)) ||
				(!job.Revert && t.Status != model.StatusMerging) {
				return // cancelled, or handled some other way
			}
			if len(dirty.Files) > 0 {
				if left, err := m.Git.Dirty(ctx, t.ProjectID, dirty.Dir, dirty.Files); err != nil || len(left) > 0 {
					continue
				}
			} else if time.Since(since) < time.Minute {
				continue
			}
			_, _ = m.Store.UpdateTodo(job.TodoID, func(x *model.Todo) error { x.Error = ""; return nil })
			if m.Enqueue(job) == nil {
				return
			}
		}
	}()
}

// testsUnavailable is a merge stopped because the test command couldn't run
// the tests on this machine just now (model.Checks.Unavailable): the work
// isn't to blame, so the merge is tried again later (retryTests).
type testsUnavailable struct{}

func (*testsUnavailable) Error() string {
	return fmt.Sprintf("the test command couldn't run the tests on this machine just now (exit %d; its output is in the log)", model.TestsUnavailableExit)
}

// unavailableRetryDefault is how long a merge whose tests couldn't run
// waits before it is tried again. macOS's launchd can hold a crashed
// syspolicyd back for up to 20 minutes.
const unavailableRetryDefault = 10 * time.Minute

// retryTests parks a job whose tests couldn't run (testsUnavailable) and
// queues it again after a while, rather than failing the task or sending it
// back to Claude. It keeps trying while the task is merging; cancelling the
// merge stops it.
func (m *MergeQueue) retryTests(ctx context.Context, job model.MergeJob, err error) {
	delay := m.unavailableRetry
	if delay <= 0 {
		delay = unavailableRetryDefault
	}
	at := time.Now().Add(delay)
	t, uerr := m.Store.UpdateTodo(job.TodoID, func(x *model.Todo) error {
		x.Error = "Not merged yet: " + err.Error() + ". Trying again at " + at.Format("15:04")
		if x.Status == model.StatusMerging {
			x.MergeStep = &model.MergeStep{Step: model.MergeStepRetry}
		}
		return nil
	})
	if uerr != nil {
		return
	}
	m.Log.Line(t, fmt.Sprintf("⏸ %s; not blaming the task, trying again in %s", err, delay.Round(time.Second)))
	if _, busy := m.waiting.LoadOrStore(job.TodoID, true); busy {
		return
	}
	go func() {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			m.waiting.Delete(job.TodoID)
			return
		case <-timer.C:
		}
		m.waiting.Delete(job.TodoID)
		t, err := m.Store.GetTodo(job.TodoID)
		if err != nil || t.Status != model.StatusMerging {
			return // cancelled, or handled some other way
		}
		_, _ = m.Store.UpdateTodo(job.TodoID, func(x *model.Todo) error { x.Error = ""; return nil })
		_ = m.Enqueue(job)
	}()
}

// syncRemote fast-forwards (or rebases) the default branch onto origin's and
// records failures on the project, where the UI shows them.
func (m *MergeQueue) syncRemote(ctx context.Context, p model.Project) error {
	_, err := m.land(ctx, p, func(dir string) error { return m.Git.SyncWithRemote(ctx, p.ID, dir, p.Base()) })
	if errors.As(err, new(*gitops.ErrDirtyCheckout)) {
		return err
	}
	m.setSyncError(p.ID, err)
	m.Remote.recount(ctx, p)
	if err != nil {
		return &syncError{fmt.Errorf("can't sync %s with GitHub: %w", p.Base(), err)}
	}
	return nil
}

type syncError struct{ error }

func (e *syncError) Unwrap() error { return e.error }

// pushDefault pushes the default branch after a merge, syncing and retrying
// once if origin moved meanwhile. A failure doesn't undo the local merge.
func (m *MergeQueue) pushDefault(ctx context.Context, p model.Project, t model.Todo) {
	if err := m.pushSynced(ctx, p); err != nil {
		m.Log.Line(t, "⚠ push failed (merged locally; Dash pushes again after the next merge): "+err.Error())
		return
	}
	m.Log.Line(t, "⇡ pushed "+p.Base())
}

// PushDefault pushes the default branch on the project's merge worker
// (after the merges already queued there), first bringing in origin's new commits if origin
// moved on, so a push rejected as non-fast-forward is retried once synced.
func (m *MergeQueue) PushDefault(ctx context.Context, p model.Project) error {
	var err error
	if derr := m.Do(ctx, p.ID, func(c context.Context) { err = m.pushSynced(c, p) }); derr != nil {
		return derr
	}
	return err
}

// pushSynced pushes the default branch, syncing with origin and retrying
// once if the push fails, and records the outcome on the project.
func (m *MergeQueue) pushSynced(ctx context.Context, p model.Project) error {
	push := func() error {
		return m.Remote.With(ctx, p.ID, func() error { return m.Git.Push(ctx, p.ID, p.Path, p.Base()) })
	}
	err := push()
	if err != nil {
		if err = m.syncRemote(ctx, p); err == nil {
			err = push()
		}
	}
	if err == nil {
		if head, herr := m.Git.Head(ctx, p.ID, p.Path, p.Base()); herr == nil {
			m.pushed(p, p.Base(), head)
		}
	}
	m.setSyncError(p.ID, err)
	m.Remote.recount(ctx, p)
	return err
}

func (m *MergeQueue) pushed(p model.Project, branch, sha string) {
	if m.OnPushed != nil && sha != "" {
		m.OnPushed(p, branch, sha)
	}
}

func (m *MergeQueue) setSyncError(projectID string, err error) {
	msg := ""
	if err != nil {
		msg = gitops.Gist(err)
	}
	if p, gerr := m.Store.GetProject(projectID); gerr == nil && p.SyncError == msg {
		return
	}
	_, _ = m.Store.UpdateProject(projectID, func(p *model.Project) error { p.SyncError = msg; return nil })
}

// sendBack returns an approved todo to Claude to fix a conflict or failing
// tests. Once fixed it goes straight back to the merge queue (AutoMerge).
// Without fixes left it fails and waits for a human.
func (m *MergeQueue) sendBack(t model.Todo, p model.Project, note string, mergeMain bool, why string) error {
	if t.AutoFixes >= p.MaxAutoFixes {
		noteFailure(m.Store, t.ID, fmt.Sprintf("%s, and Claude has used its %d automatic fixes — send it back for rework to let Claude fix it", why, p.MaxAutoFixes), "")
		_, err := m.Store.UpdateTodo(t.ID, func(x *model.Todo) error {
			if note != "" {
				x.Feedback = append(x.Feedback, note)
			}
			x.MergeMain = x.MergeMain || mergeMain // a rework will resolve it
			x.HadConflict = x.HadConflict || mergeMain
			x.Status = model.StatusFailed
			x.Error = why + " — send it back for rework to let Claude fix it"
			return nil
		})
		return err
	}
	m.Log.Line(t, fmt.Sprintf("↻ %s; sending back to Claude (fix %d of %d)", why, t.AutoFixes+1, p.MaxAutoFixes))
	_, err := m.Store.UpdateTodo(t.ID, func(x *model.Todo) error {
		if note != "" {
			x.Feedback = append(x.Feedback, note)
		}
		x.MergeMain = x.MergeMain || mergeMain
		x.HadConflict = x.HadConflict || mergeMain
		x.AutoMerge = true
		x.SentBack = why
		x.AutoFixes++
		x.Status = model.StatusQueued
		x.Error = ""
		return nil
	})
	if err == nil && m.Kick != nil {
		m.Kick()
	}
	return err
}

func commitMessage(t model.Todo) string {
	subject := taskName(t)
	body := textutil.Clip(strings.TrimSpace(t.Prompt), 2000)
	return fmt.Sprintf("%s\n\n%s\n\nDash-Todo: %s", subject, body, t.ID)
}

func tickerOrNil(d time.Duration) <-chan time.Time {
	if d <= 0 {
		return nil
	}
	return time.NewTicker(d).C
}

// publish tells every dashboard how many merges are queued, in all
// projects together. The count is shared by all orgs; which task is being merged is not said, as it may be
// another org's (its todo.updated events tell its own org).
func (m *MergeQueue) publish(current string) {
	_ = current
	m.Pub.Publish(model.Event{Type: model.EvMergeQueue, Time: time.Now(), Data: map[string]any{
		"pending": m.pending.Load(),
	}})
}
